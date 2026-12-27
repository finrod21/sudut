package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type DropBox struct {
	ID         int64  `json:"id"`
	Label      string `json:"label"`
	HasPass    bool   `json:"has_pass"`
	AllowFiles bool   `json:"allow_files"`
	MaxItems   int    `json:"max_items"`
	UsedCount  int    `json:"used_count"`
	ExpiresAt  string `json:"expires_at"`
	Expired    bool   `json:"expired"`
	Exhausted  bool   `json:"exhausted"`
	Revoked    bool   `json:"revoked"`
	CreatedAt  string `json:"created_at"`
}

type dropBoxRecord struct {
	DropBox
	TokenHash string
	PassHash  string
}

func (s *Store) listDropBoxes() ([]DropBox, error) {
	rows, err := s.db.Query(`SELECT id, label, pass_hash, allow_files, max_items, used_count, expires_at, revoked, created_at FROM drop_boxes ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DropBox{}
	for rows.Next() {
		var d DropBox
		var ph string
		var af, rev int
		if err := rows.Scan(&d.ID, &d.Label, &ph, &af, &d.MaxItems, &d.UsedCount, &d.ExpiresAt, &rev, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.HasPass = ph != ""
		d.AllowFiles = af == 1
		d.Revoked = rev == 1
		d.Expired = shareExpired(d.ExpiresAt)
		d.Exhausted = d.MaxItems > 0 && d.UsedCount >= d.MaxItems
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) lookupActiveDropBox(rawToken string) (dropBoxRecord, error) {
	var rec dropBoxRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	h := hashShareToken(rawToken)
	var af, rev int
	err := s.db.QueryRow(`SELECT id, token_hash, label, pass_hash, allow_files, max_items, used_count, expires_at, revoked, created_at FROM drop_boxes WHERE token_hash = ?`, h).
		Scan(&rec.ID, &rec.TokenHash, &rec.Label, &rec.PassHash, &af, &rec.MaxItems, &rec.UsedCount, &rec.ExpiresAt, &rev, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	rec.HasPass = rec.PassHash != ""
	rec.AllowFiles = af == 1
	rec.Revoked = rev == 1
	rec.Expired = shareExpired(rec.ExpiresAt)
	rec.Exhausted = rec.MaxItems > 0 && rec.UsedCount >= rec.MaxItems
	if rec.Revoked || rec.Expired || rec.Exhausted {
		return rec, sql.ErrNoRows
	}
	return rec, nil
}

func (srv *Server) handleDropBoxes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listDropBoxes()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			Label        string `json:"label"`
			Password     string `json:"password"`
			AllowFiles   *bool  `json:"allow_files"`
			MaxItems     *int   `json:"max_items"`
			ExpiresHours int    `json:"expires_hours"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		af := 1
		if body.AllowFiles != nil && !*body.AllowFiles {
			af = 0
		}
		maxItems := 10
		if body.MaxItems != nil && *body.MaxItems >= 0 {
			maxItems = *body.MaxItems
		}
		var passHash string
		if pw := strings.TrimSpace(body.Password); pw != "" {
			h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			passHash = string(h)
		}
		expAt := ""
		if body.ExpiresHours > 0 {
			expAt = time.Now().Add(time.Duration(body.ExpiresHours) * time.Hour).Format(time.RFC3339)
		}
		rawBuf := make([]byte, 24)
		if _, err := rand.Read(rawBuf); err != nil {
			writeErr(w, http.StatusInternalServerError, "rng failed")
			return
		}
		rawToken := hex.EncodeToString(rawBuf)
		label := cleanField(body.Label, 64)
		ts := nowISO()
		res, err := srv.store.db.Exec(
			`INSERT INTO drop_boxes (token_hash, label, pass_hash, allow_files, max_items, used_count, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, 0, ?, 0, ?)`,
			hashShareToken(rawToken), label, passHash, af, maxItems, expAt, ts,
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		id, _ := res.LastInsertId()
		urlPath := "/r/drop/" + rawToken
		fullURL := ""
		if srv.publicURL != "" {
			fullURL = srv.publicURL + urlPath
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"drop_box": DropBox{
				ID: id, Label: label, HasPass: passHash != "", AllowFiles: af == 1,
				MaxItems: maxItems, UsedCount: 0, ExpiresAt: expAt, CreatedAt: ts,
			},
			"token": rawToken, "url_path": urlPath, "url": fullURL, "public_url": srv.publicURL,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleDropBoxByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/drop-boxes/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	res, err := srv.store.db.Exec(`UPDATE drop_boxes SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handlePublicDropPage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/drop/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveDropBox(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<!doctype html><html><body style='background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:grid;place-items:center;height:100vh;margin:0'><div style='text-align:center'><h2>Drop box unavailable</h2><p>This drop link is full, expired, or revoked.</p></div></body></html>")
		return
	}
	data, err := webFS.ReadFile("web/drop_box.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (srv *Server) handlePublicDropAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/drop/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	dbx, err := srv.store.lookupActiveDropBox(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "drop box full, expired, or revoked")
		return
	}
	switch action {
	case "info":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"label":       dbx.Label,
			"needs_pass":  dbx.HasPass,
			"allow_files": dbx.AllowFiles,
			"max_file_mb": maxPublicFileShareBytes / (1 << 20),
			"max_items":   dbx.MaxItems,
			"used_count":  dbx.UsedCount,
			"expires_at":  dbx.ExpiresAt,
		})
	case "submit":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ip := srv.clientIP(r)
		if srv.rateLimited(ip) {
			writeErr(w, http.StatusTooManyRequests, "too many attempts, wait 5 minutes")
			return
		}
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		var (
			pass    string
			sender  string
			text    string
			fileRec *FileItem
			dstPath string
			gotFile bool
		)
		if strings.HasPrefix(ct, "multipart/form-data") {
			if !dbx.AllowFiles {
				writeErr(w, http.StatusForbidden, "file drops are disabled")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxPublicFileShareBytes+(1<<20))
			mr, err := r.MultipartReader()
			if err != nil {
				writeErr(w, http.StatusBadRequest, "expected multipart/form-data")
				return
			}
			for {
				part, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					if dstPath != "" {
						_ = os.Remove(dstPath)
					}
					writeErr(w, http.StatusBadRequest, "upload interrupted or exceeds 20 MB limit")
					return
				}
				switch part.FormName() {
				case "password":
					b, _ := io.ReadAll(io.LimitReader(part, 256))
					pass = string(b)
				case "sender":
					b, _ := io.ReadAll(io.LimitReader(part, 128))
					sender = string(b)
				case "text":
					b, _ := io.ReadAll(io.LimitReader(part, 8192))
					text = string(b)
				case "file":
					if gotFile {
						_ = part.Close()
						continue
					}
					if dbx.PassHash != "" && bcrypt.CompareHashAndPassword([]byte(dbx.PassHash), []byte(pass)) != nil {
						_ = part.Close()
						srv.recordFailure(ip)
						writeErr(w, http.StatusUnauthorized, "wrong passcode")
						return
					}
					gotFile = true
					origName := filepath.Base(part.FileName())
					if origName == "." || origName == "/" || origName == "" {
						origName = "drop.bin"
					}
					ext := strings.ToLower(filepath.Ext(origName))
					if len(ext) > 10 {
						ext = ""
					}
					randBuf := make([]byte, 16)
					_, _ = rand.Read(randBuf)
					stored := hex.EncodeToString(randBuf) + ext
					dstPath = filepath.Join(srv.store.uploadsDir, stored)
					dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
					if err != nil {
						_ = part.Close()
						writeErr(w, http.StatusInternalServerError, "could not save file")
						return
					}
					n, copyErr := io.Copy(dst, io.LimitReader(part, maxPublicFileShareBytes+1))
					_ = dst.Close()
					_ = part.Close()
					if copyErr != nil || n > maxPublicFileShareBytes {
						_ = os.Remove(dstPath)
						writeErr(w, http.StatusBadRequest, "file exceeds 20 MB limit")
						return
					}
					mimeType := "application/octet-stream"
					if rf, err := os.Open(dstPath); err == nil {
						sniff := make([]byte, 512)
						sn, _ := rf.Read(sniff)
						_ = rf.Close()
						if sn > 0 {
							mimeType = http.DetectContentType(sniff[:sn])
						}
					}
					rec, err := srv.store.addFileRecord(FileItem{
						OrigName: origName, StoredName: stored, MimeType: mimeType,
						SizeBytes: n, EntityType: "inbox", EntityID: 0,
						Notes: "Dropped via " + func() string {
							s := cleanField(sender, 40)
							if s != "" {
								return s
							}
							if dbx.Label != "" {
								return dbx.Label
							}
							return "drop box"
						}(),
					})
					if err != nil {
						_ = os.Remove(dstPath)
						writeErr(w, http.StatusInternalServerError, err.Error())
						return
					}
					fileRec = &rec
					continue
				}
				_ = part.Close()
			}
		} else {
			var body struct {
				Password string `json:"password"`
				Sender   string `json:"sender"`
				Text     string `json:"text"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON")
				return
			}
			pass, sender, text = body.Password, body.Sender, body.Text
		}

		if dbx.PassHash != "" && fileRec == nil {
			if bcrypt.CompareHashAndPassword([]byte(dbx.PassHash), []byte(pass)) != nil {
				srv.recordFailure(ip)
				writeErr(w, http.StatusUnauthorized, "wrong passcode")
				return
			}
		}
		text = strings.TrimSpace(text)
		if text == "" && fileRec == nil {
			writeErr(w, http.StatusBadRequest, "provide text or a file")
			return
		}
		res, err := srv.store.db.Exec(
			`UPDATE drop_boxes SET used_count = used_count + 1 WHERE id = ? AND revoked = 0 AND (max_items = 0 OR used_count < max_items)`,
			dbx.ID,
		)
		if err != nil {
			if fileRec != nil {
				_ = srv.store.deleteFile(fileRec.ID)
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			if fileRec != nil {
				_ = srv.store.deleteFile(fileRec.ID)
			}
			writeErr(w, http.StatusNotFound, "drop box full or revoked")
			return
		}
		if text != "" {
			title := "Drop"
			if s := cleanField(sender, 40); s != "" {
				title = "Drop from " + s
			} else if dbx.Label != "" {
				title = "Drop: " + dbx.Label
			}
			_, _ = srv.store.db.Exec(
				`INSERT INTO clips (title, content, kind, tags, pinned, is_secret, copy_count, last_copied, created_at, updated_at) VALUES (?, ?, 'text', 'drop-box', 0, 0, 0, '', ?, ?)`,
				title, text, nowISO(), nowISO(),
			)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "has_file": fileRec != nil, "has_text": text != ""})
	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}
