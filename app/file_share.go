package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	maxPublicFileShareBytes = 20 << 20 // 20 MB cap for public file share links
	fileGuestCookiePrefix   = "portal_fshare_"
)

type FileShare struct {
	ID            int64  `json:"id"`
	FileID        int64  `json:"file_id"`
	OrigName      string `json:"orig_name,omitempty"`
	MimeType      string `json:"mime_type,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	Label         string `json:"label"`
	HasPass       bool   `json:"has_pass"`
	MaxDownloads  int    `json:"max_downloads"`
	DownloadCount int    `json:"download_count"`
	ExpiresAt     string `json:"expires_at"`
	Expired       bool   `json:"expired"`
	Exhausted     bool   `json:"exhausted"`
	Revoked       bool   `json:"revoked"`
	CreatedAt     string `json:"created_at"`
}

type fileShareRecord struct {
	FileShare
	StoredName string
	TokenHash  string
	PassHash   string
}

var (
	fileSessMu sync.Mutex
	fileSess   = map[string]guestSession{}
)

func revokeFileSessionsForShare(shareID int64) {
	fileSessMu.Lock()
	for k, v := range fileSess {
		if v.ShareID == shareID {
			delete(fileSess, k)
		}
	}
	fileSessMu.Unlock()
}

func isFileShareUnlocked(r *http.Request, sh fileShareRecord) bool {
	if sh.PassHash == "" {
		return true
	}
	c, err := r.Cookie(fileGuestCookiePrefix + strconv.FormatInt(sh.ID, 10))
	if err != nil || c.Value == "" {
		return false
	}
	fileSessMu.Lock()
	gs, ok := fileSess[c.Value]
	if ok && time.Now().After(gs.ExpiresAt) {
		delete(fileSess, c.Value)
		ok = false
	}
	fileSessMu.Unlock()
	return ok && gs.ShareID == sh.ID
}

func filePreviewKind(mime string) string {
	m := strings.ToLower(mime)
	switch {
	case strings.HasPrefix(m, "image/"):
		return "image"
	case strings.HasPrefix(m, "video/"):
		return "video"
	case strings.HasPrefix(m, "audio/"):
		return "audio"
	case m == "application/pdf":
		return "pdf"
	case strings.HasPrefix(m, "text/") || m == "application/json" || m == "application/xml":
		return "text"
	default:
		return "download"
	}
}

func (s *Store) listFileShares(fileID int64) ([]FileShare, error) {
	rows, err := s.db.Query(`
		SELECT fs.id, fs.file_id, f.orig_name, f.mime_type, f.size_bytes, fs.label, fs.pass_hash,
		       fs.max_downloads, fs.download_count, fs.expires_at, fs.revoked, fs.created_at
		FROM file_shares fs
		JOIN files f ON f.id = fs.file_id
		WHERE fs.file_id = ?
		ORDER BY fs.id DESC`, fileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileShare{}
	for rows.Next() {
		var sh FileShare
		var passHash string
		var revoked int
		if err := rows.Scan(&sh.ID, &sh.FileID, &sh.OrigName, &sh.MimeType, &sh.SizeBytes, &sh.Label, &passHash, &sh.MaxDownloads, &sh.DownloadCount, &sh.ExpiresAt, &revoked, &sh.CreatedAt); err != nil {
			return nil, err
		}
		sh.HasPass = passHash != ""
		sh.Revoked = revoked == 1
		sh.Expired = shareExpired(sh.ExpiresAt)
		sh.Exhausted = sh.MaxDownloads > 0 && sh.DownloadCount >= sh.MaxDownloads
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) createFileShare(fileID int64, label, password string, expiresHours, maxDownloads int) (FileShare, string, error) {
	f, err := s.getFile(fileID)
	if err != nil {
		return FileShare{}, "", errors.New("file not found")
	}
	if f.SizeBytes > maxPublicFileShareBytes {
		return FileShare{}, "", fmt.Errorf("file is %.1f MB; public share links are capped at 20 MB to save RAM", float64(f.SizeBytes)/(1<<20))
	}
	rawBuf := make([]byte, 24)
	if _, err := rand.Read(rawBuf); err != nil {
		return FileShare{}, "", err
	}
	rawToken := hex.EncodeToString(rawBuf)
	tokHash := hashShareToken(rawToken)

	label = strings.TrimSpace(label)
	if len(label) > 64 {
		label = label[:64]
	}
	if maxDownloads < 0 {
		maxDownloads = 0
	}
	var passHash string
	if pw := strings.TrimSpace(password); pw != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return FileShare{}, "", err
		}
		passHash = string(h)
	}
	expiresAt := ""
	if expiresHours > 0 {
		expiresAt = time.Now().Add(time.Duration(expiresHours) * time.Hour).Format(time.RFC3339)
	}
	ts := nowISO()
	res, err := s.db.Exec(
		`INSERT INTO file_shares (file_id, token_hash, label, pass_hash, max_downloads, download_count, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, 0, ?, 0, ?)`,
		fileID, tokHash, label, passHash, maxDownloads, expiresAt, ts,
	)
	if err != nil {
		return FileShare{}, "", err
	}
	id, _ := res.LastInsertId()
	return FileShare{
		ID:            id,
		FileID:        fileID,
		OrigName:      f.OrigName,
		MimeType:      f.MimeType,
		SizeBytes:     f.SizeBytes,
		Label:         label,
		HasPass:       passHash != "",
		MaxDownloads:  maxDownloads,
		DownloadCount: 0,
		ExpiresAt:     expiresAt,
		CreatedAt:     ts,
	}, rawToken, nil
}

func (s *Store) revokeFileShare(id int64) error {
	res, err := s.db.Exec(`UPDATE file_shares SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	revokeFileSessionsForShare(id)
	return nil
}

func (s *Store) lookupActiveFileShare(rawToken string) (fileShareRecord, error) {
	var rec fileShareRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	h := hashShareToken(rawToken)
	var revoked int
	err := s.db.QueryRow(`
		SELECT fs.id, fs.file_id, f.orig_name, f.stored_name, f.mime_type, f.size_bytes,
		       fs.label, fs.token_hash, fs.pass_hash, fs.max_downloads, fs.download_count,
		       fs.expires_at, fs.revoked, fs.created_at
		FROM file_shares fs
		JOIN files f ON f.id = fs.file_id
		WHERE fs.token_hash = ?`, h).
		Scan(&rec.ID, &rec.FileID, &rec.OrigName, &rec.StoredName, &rec.MimeType, &rec.SizeBytes,
			&rec.Label, &rec.TokenHash, &rec.PassHash, &rec.MaxDownloads, &rec.DownloadCount,
			&rec.ExpiresAt, &revoked, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	rec.HasPass = rec.PassHash != ""
	rec.Revoked = revoked == 1
	rec.Expired = shareExpired(rec.ExpiresAt)
	rec.Exhausted = rec.MaxDownloads > 0 && rec.DownloadCount >= rec.MaxDownloads
	if rec.Revoked || rec.Expired || rec.Exhausted {
		return rec, sql.ErrNoRows
	}
	return rec, nil
}

// Owner handlers

func (srv *Server) handleFileShares(w http.ResponseWriter, r *http.Request, fileID int64) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listFileShares(fileID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			Label        string `json:"label"`
			Password     string `json:"password"`
			ExpiresHours int    `json:"expires_hours"`
			MaxDownloads int    `json:"max_downloads"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		sh, rawToken, err := srv.store.createFileShare(fileID, body.Label, body.Password, body.ExpiresHours, body.MaxDownloads)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		urlPath := "/r/f/" + rawToken
		fullURL := ""
		if srv.publicURL != "" {
			fullURL = srv.publicURL + urlPath
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"share":      sh,
			"token":      rawToken,
			"url_path":   urlPath,
			"url":        fullURL,
			"public_url": srv.publicURL,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleFileShareRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/file-shares/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid share id")
		return
	}
	if err := srv.store.revokeFileShare(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Public embed viewer: GET /r/f/{token}
func (srv *Server) handlePublicFilePage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/f/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveFileShare(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<!doctype html><html><body style='background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:grid;place-items:center;height:100vh;margin:0'><div style='text-align:center'><h2>File unavailable</h2><p>This shared file link has expired, reached its download limit, or been revoked.</p></div></body></html>")
		return
	}
	data, err := webFS.ReadFile("web/share_file.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// Public file API: /api/public/chat/f/{token}/{info|unlock|raw}
func (srv *Server) handlePublicFileAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/f/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	sh, err := srv.store.lookupActiveFileShare(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "file link expired, limit reached, or revoked")
		return
	}

	switch action {
	case "info":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"orig_name":      sh.OrigName,
			"mime_type":      sh.MimeType,
			"size_bytes":     sh.SizeBytes,
			"preview_kind":   filePreviewKind(sh.MimeType),
			"label":          sh.Label,
			"needs_pass":     sh.HasPass,
			"unlocked":       isFileShareUnlocked(r, sh),
			"max_downloads":  sh.MaxDownloads,
			"download_count": sh.DownloadCount,
			"expires_at":     sh.ExpiresAt,
		})
	case "unlock":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ip := srv.clientIP(r)
		if srv.rateLimited(ip) {
			writeErr(w, http.StatusTooManyRequests, "too many attempts, wait 5 minutes")
			return
		}
		if sh.PassHash == "" {
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(sh.PassHash), []byte(body.Password)) != nil {
			srv.recordFailure(ip)
			writeErr(w, http.StatusUnauthorized, "wrong passcode")
			return
		}
		tok, err := newGuestCookieToken()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "rng failed")
			return
		}
		exp := time.Now().Add(7 * 24 * time.Hour)
		if sh.ExpiresAt != "" {
			if t, err := time.Parse(time.RFC3339, sh.ExpiresAt); err == nil && t.Before(exp) {
				exp = t
			}
		}
		fileSessMu.Lock()
		fileSess[tok] = guestSession{ShareID: sh.ID, ExpiresAt: exp}
		fileSessMu.Unlock()
		http.SetCookie(w, &http.Cookie{
			Name:     fileGuestCookiePrefix + strconv.FormatInt(sh.ID, 10),
			Value:    tok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Expires:  exp,
		})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case "raw":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !isFileShareUnlocked(r, sh) {
			writeErr(w, http.StatusUnauthorized, "passcode required")
			return
		}
		dl := r.URL.Query().Get("dl") == "1"
		if dl {
			res, err := srv.store.db.Exec(
				`UPDATE file_shares SET download_count = download_count + 1 WHERE id = ? AND revoked = 0 AND (max_downloads = 0 OR download_count < max_downloads)`,
				sh.ID,
			)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				writeErr(w, http.StatusNotFound, "download limit reached")
				return
			}
		}
		diskPath := filepath.Join(srv.store.uploadsDir, filepath.Base(sh.StoredName))
		w.Header().Set("Content-Type", sh.MimeType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		safeDisp := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "").Replace(sh.OrigName)
		kind := filePreviewKind(sh.MimeType)
		if !dl && (kind == "image" || kind == "video" || kind == "audio" || kind == "pdf" || kind == "text") {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeDisp))
		} else {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeDisp))
		}
		serveMediaFile(w, r, diskPath)
	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}
