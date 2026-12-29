package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	maxGuestUploadBytes = 20 << 20 // 20 MB cap for shared guest chat rooms
	guestCookiePrefix   = "portal_rshare_"
)

type ChatShare struct {
	ID          int64  `json:"id"`
	RoomID      int64  `json:"room_id"`
	RoomName    string `json:"room_name,omitempty"`
	Label       string `json:"label"`
	HasPass     bool   `json:"has_pass"`
	AllowMedia  bool   `json:"allow_media"`
	PersonID    *int64 `json:"person_id,omitempty"`
	PersonName  string `json:"person_name,omitempty"`
	BoundName   string `json:"bound_name,omitempty"`
	LockedName  string `json:"locked_name,omitempty"`
	RequireName bool   `json:"require_name"`
	ExpiresAt   string `json:"expires_at"`
	Expired     bool   `json:"expired"`
	Revoked     bool   `json:"revoked"`
	CreatedAt   string `json:"created_at"`
}

func cleanGuestName(raw string) string {
	s := strings.TrimSpace(raw)
	var b strings.Builder
	for _, r := range s {
		if r < 32 || r == 127 {
			continue
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	runes := []rune(s)
	if len(runes) > 40 {
		s = strings.TrimSpace(string(runes[:40]))
	}
	return s
}

func resolveLockedName(personName, boundName string) string {
	if p := cleanGuestName(personName); p != "" {
		return p
	}
	return cleanGuestName(boundName)
}

func resolveGuestSender(sh chatShareRecord, clientSender string) (string, error) {
	if locked := sh.LockedName; locked != "" {
		return locked, nil
	}
	s := cleanGuestName(clientSender)
	if sh.RequireName {
		if len([]rune(s)) < 2 || strings.EqualFold(s, "guest") || strings.EqualFold(s, "anon") || strings.EqualFold(s, "anonymous") {
			return "", errors.New("please enter your name (min 2 chars) before sending")
		}
		return s, nil
	}
	if s == "" {
		return "Guest", nil
	}
	return s, nil
}

func (s *Store) lookupPersonDisplayName(personID int64) (string, error) {
	var name, nick string
	if err := s.db.QueryRow(`SELECT name, nickname FROM people WHERE id = ?`, personID).Scan(&name, &nick); err != nil {
		return "", err
	}
	if n := cleanGuestName(nick); n != "" {
		return n, nil
	}
	return cleanGuestName(name), nil
}

type chatShareRecord struct {
	ChatShare
	TokenHash string
	PassHash  string
}

type guestSession struct {
	ShareID   int64
	ExpiresAt time.Time
}

var (
	guestSessMu sync.Mutex
	guestSess   = map[string]guestSession{}
)

func hashShareToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func newGuestCookieToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func revokeGuestSessionsForShare(shareID int64) {
	guestSessMu.Lock()
	for k, v := range guestSess {
		if v.ShareID == shareID {
			delete(guestSess, k)
		}
	}
	guestSessMu.Unlock()
}

func isGuestUnlocked(r *http.Request, sh chatShareRecord) bool {
	if sh.PassHash == "" {
		return true
	}
	c, err := r.Cookie(guestCookiePrefix + strconv.FormatInt(sh.ID, 10))
	if err != nil || c.Value == "" {
		return false
	}
	guestSessMu.Lock()
	gs, ok := guestSess[c.Value]
	if ok && time.Now().After(gs.ExpiresAt) {
		delete(guestSess, c.Value)
		ok = false
	}
	guestSessMu.Unlock()
	return ok && gs.ShareID == sh.ID
}

func shareExpired(expiresAt string) bool {
	if expiresAt == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		return false
	}
	return time.Now().After(t)
}

func (s *Store) listChatShares(roomID int64) ([]ChatShare, error) {
	rows, err := s.db.Query(`
		SELECT sh.id, sh.room_id, r.name, sh.label, sh.pass_hash, sh.allow_media,
		       sh.person_id, COALESCE(CASE WHEN TRIM(p.nickname) != '' THEN p.nickname ELSE p.name END, ''),
		       sh.bound_name, sh.require_name, sh.expires_at, sh.revoked, sh.created_at
		FROM chat_shares sh
		JOIN chat_rooms r ON r.id = sh.room_id
		LEFT JOIN people p ON p.id = sh.person_id
		WHERE sh.room_id = ?
		ORDER BY sh.id DESC`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ChatShare{}
	for rows.Next() {
		var sh ChatShare
		var passHash string
		var allowMedia, reqName, revoked int
		var pid sql.NullInt64
		if err := rows.Scan(&sh.ID, &sh.RoomID, &sh.RoomName, &sh.Label, &passHash, &allowMedia, &pid, &sh.PersonName, &sh.BoundName, &reqName, &sh.ExpiresAt, &revoked, &sh.CreatedAt); err != nil {
			return nil, err
		}
		if pid.Valid {
			v := pid.Int64
			sh.PersonID = &v
		}
		sh.LockedName = resolveLockedName(sh.PersonName, sh.BoundName)
		sh.RequireName = reqName == 1
		sh.HasPass = passHash != ""
		sh.AllowMedia = allowMedia == 1
		sh.Revoked = revoked == 1
		sh.Expired = shareExpired(sh.ExpiresAt)
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) createChatShare(roomID int64, label, password string, expiresHours int, allowMedia bool, personID *int64, boundName string, requireName bool) (ChatShare, string, error) {
	var roomName string
	if err := s.db.QueryRow(`SELECT name FROM chat_rooms WHERE id = ?`, roomID).Scan(&roomName); err != nil {
		return ChatShare{}, "", errors.New("room not found")
	}
	var resolvedPID any
	var personName string
	bName := cleanGuestName(boundName)
	if personID != nil && *personID > 0 {
		pn, err := s.lookupPersonDisplayName(*personID)
		if err != nil {
			return ChatShare{}, "", errors.New("person not found")
		}
		resolvedPID = *personID
		personName = pn
		bName = pn
	}
	rawBuf := make([]byte, 24)
	if _, err := rand.Read(rawBuf); err != nil {
		return ChatShare{}, "", err
	}
	rawToken := hex.EncodeToString(rawBuf)
	tokHash := hashShareToken(rawToken)

	label = strings.TrimSpace(label)
	if label == "" && bName != "" {
		label = bName
	}
	if len(label) > 64 {
		label = label[:64]
	}
	var passHash string
	if pw := strings.TrimSpace(password); pw != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return ChatShare{}, "", err
		}
		passHash = string(h)
	}
	expiresAt := ""
	if expiresHours > 0 {
		expiresAt = time.Now().Add(time.Duration(expiresHours) * time.Hour).Format(time.RFC3339)
	}
	am := 0
	if allowMedia {
		am = 1
	}
	rn := 0
	if requireName {
		rn = 1
	}
	ts := nowISO()
	res, err := s.db.Exec(
		`INSERT INTO chat_shares (room_id, token_hash, label, pass_hash, allow_media, person_id, bound_name, require_name, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		roomID, tokHash, label, passHash, am, resolvedPID, bName, rn, expiresAt, ts,
	)
	if err != nil {
		return ChatShare{}, "", err
	}
	id, _ := res.LastInsertId()
	var outPID *int64
	if personID != nil && *personID > 0 {
		v := *personID
		outPID = &v
	}
	return ChatShare{
		ID:          id,
		RoomID:      roomID,
		RoomName:    roomName,
		Label:       label,
		HasPass:     passHash != "",
		AllowMedia:  allowMedia,
		PersonID:    outPID,
		PersonName:  personName,
		BoundName:   bName,
		LockedName:  resolveLockedName(personName, bName),
		RequireName: requireName,
		ExpiresAt:   expiresAt,
		CreatedAt:   ts,
	}, rawToken, nil
}

func (s *Store) updateChatShare(id int64, label *string, password *string, clearPass bool, expiresHours *int, allowMedia *bool, personID *int64, clearPerson bool, boundName *string, requireName *bool) (ChatShare, error) {
	var sh ChatShare
	var passHash string
	var allowInt, reqInt, revoked int
	var curPID sql.NullInt64
	err := s.db.QueryRow(`
		SELECT sh.id, sh.room_id, r.name, sh.label, sh.pass_hash, sh.allow_media,
		       sh.person_id, COALESCE(CASE WHEN TRIM(p.nickname) != '' THEN p.nickname ELSE p.name END, ''),
		       sh.bound_name, sh.require_name, sh.expires_at, sh.revoked, sh.created_at
		FROM chat_shares sh
		JOIN chat_rooms r ON r.id = sh.room_id
		LEFT JOIN people p ON p.id = sh.person_id
		WHERE sh.id = ?`, id).
		Scan(&sh.ID, &sh.RoomID, &sh.RoomName, &sh.Label, &passHash, &allowInt, &curPID, &sh.PersonName, &sh.BoundName, &reqInt, &sh.ExpiresAt, &revoked, &sh.CreatedAt)
	if err != nil {
		return sh, err
	}
	if revoked == 1 {
		return sh, errors.New("cannot edit a revoked share link")
	}

	if label != nil {
		l := strings.TrimSpace(*label)
		if len(l) > 64 {
			l = l[:64]
		}
		sh.Label = l
	}
	passChanged := false
	if clearPass {
		if passHash != "" {
			passHash = ""
			passChanged = true
		}
	} else if password != nil {
		pw := strings.TrimSpace(*password)
		if pw != "" {
			h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
			if err != nil {
				return sh, err
			}
			passHash = string(h)
			passChanged = true
		}
	}
	if clearPerson {
		curPID = sql.NullInt64{}
		sh.PersonName = ""
		sh.BoundName = ""
	}
	if personID != nil && *personID > 0 {
		pn, err := s.lookupPersonDisplayName(*personID)
		if err != nil {
			return sh, errors.New("person not found")
		}
		curPID = sql.NullInt64{Int64: *personID, Valid: true}
		sh.PersonName = pn
		sh.BoundName = pn
	} else if boundName != nil {
		b := cleanGuestName(*boundName)
		if b != "" {
			curPID = sql.NullInt64{}
			sh.PersonName = ""
			sh.BoundName = b
		} else if !curPID.Valid {
			sh.BoundName = ""
		}
	}
	if requireName != nil {
		if *requireName {
			reqInt = 1
		} else {
			reqInt = 0
		}
	}
	if expiresHours != nil {
		if *expiresHours <= 0 {
			sh.ExpiresAt = ""
		} else {
			sh.ExpiresAt = time.Now().Add(time.Duration(*expiresHours) * time.Hour).Format(time.RFC3339)
		}
	}
	if allowMedia != nil {
		if *allowMedia {
			allowInt = 1
		} else {
			allowInt = 0
		}
	}
	var dbPID any
	if curPID.Valid {
		dbPID = curPID.Int64
		v := curPID.Int64
		sh.PersonID = &v
	}
	_, err = s.db.Exec(
		`UPDATE chat_shares SET label = ?, pass_hash = ?, allow_media = ?, person_id = ?, bound_name = ?, require_name = ?, expires_at = ? WHERE id = ?`,
		sh.Label, passHash, allowInt, dbPID, sh.BoundName, reqInt, sh.ExpiresAt, id,
	)
	if err != nil {
		return sh, err
	}
	if passChanged {
		revokeGuestSessionsForShare(id)
	}
	sh.LockedName = resolveLockedName(sh.PersonName, sh.BoundName)
	sh.RequireName = reqInt == 1
	sh.HasPass = passHash != ""
	sh.AllowMedia = allowInt == 1
	sh.Revoked = false
	sh.Expired = shareExpired(sh.ExpiresAt)
	return sh, nil
}

func (s *Store) revokeChatShare(id int64) error {
	res, err := s.db.Exec(`UPDATE chat_shares SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	revokeGuestSessionsForShare(id)
	return nil
}

func (s *Store) lookupActiveChatShare(rawToken string) (chatShareRecord, error) {
	var rec chatShareRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	h := hashShareToken(rawToken)
	var allowMedia, reqName, revoked int
	var pid sql.NullInt64
	err := s.db.QueryRow(`
		SELECT sh.id, sh.room_id, r.name, sh.label, sh.token_hash, sh.pass_hash, sh.allow_media,
		       sh.person_id, COALESCE(CASE WHEN TRIM(p.nickname) != '' THEN p.nickname ELSE p.name END, ''),
		       sh.bound_name, sh.require_name, sh.expires_at, sh.revoked, sh.created_at
		FROM chat_shares sh
		JOIN chat_rooms r ON r.id = sh.room_id
		LEFT JOIN people p ON p.id = sh.person_id
		WHERE sh.token_hash = ?`, h).
		Scan(&rec.ID, &rec.RoomID, &rec.RoomName, &rec.Label, &rec.TokenHash, &rec.PassHash, &allowMedia, &pid, &rec.PersonName, &rec.BoundName, &reqName, &rec.ExpiresAt, &revoked, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	if pid.Valid {
		v := pid.Int64
		rec.PersonID = &v
	}
	rec.LockedName = resolveLockedName(rec.PersonName, rec.BoundName)
	rec.RequireName = reqName == 1
	rec.HasPass = rec.PassHash != ""
	rec.AllowMedia = allowMedia == 1
	rec.Revoked = revoked == 1
	rec.Expired = shareExpired(rec.ExpiresAt)
	if rec.Revoked || rec.Expired {
		return rec, sql.ErrNoRows
	}
	return rec, nil
}

func (s *Store) roomOwnsFile(roomID, fileID int64) (FileItem, error) {
	var f FileItem
	err := s.db.QueryRow(`
		SELECT f.id, f.orig_name, f.stored_name, f.mime_type, f.size_bytes, f.entity_type, f.entity_id, f.notes, f.created_at
		FROM files f
		JOIN chat_messages m ON m.file_id = f.id
		WHERE m.room_id = ? AND f.id = ?
		LIMIT 1`, roomID, fileID).
		Scan(&f.ID, &f.OrigName, &f.StoredName, &f.MimeType, &f.SizeBytes, &f.EntityType, &f.EntityID, &f.Notes, &f.CreatedAt)
	return f, err
}

// Owner handlers

func (srv *Server) handleChatRoomShares(w http.ResponseWriter, r *http.Request) {
	// Path: /api/chat/rooms/{id}/shares
	rest := strings.TrimPrefix(r.URL.Path, "/api/chat/rooms/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) != 2 || parts[1] != "shares" {
		srv.handleChatRoomByID(w, r)
		return
	}
	roomID, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid room id")
		return
	}
	if tok := authTokenFromCtx(r); tok != nil {
		need := "chat:write"
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			need = "chat:read"
		}
		if !tok.hasScope(need) {
			writeErr(w, http.StatusForbidden, "token missing required scope: "+need)
			return
		}
		if !tok.allowsRoom(roomID) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
	}
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listChatShares(roomID)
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
			AllowMedia   *bool  `json:"allow_media"`
			PersonID     *int64 `json:"person_id"`
			BoundName    string `json:"bound_name"`
			RequireName  *bool  `json:"require_name"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		allowMedia := true
		if body.AllowMedia != nil {
			allowMedia = *body.AllowMedia
		}
		requireName := true
		if body.RequireName != nil {
			requireName = *body.RequireName
		}
		sh, rawToken, err := srv.store.createChatShare(roomID, body.Label, body.Password, body.ExpiresHours, allowMedia, body.PersonID, body.BoundName, requireName)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		urlPath := "/r/" + rawToken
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

func (srv *Server) handleChatShareRevoke(w http.ResponseWriter, r *http.Request) {
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/chat/shares/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid share id")
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var body struct {
			Label         *string `json:"label"`
			Password      *string `json:"password"`
			ClearPassword bool    `json:"clear_password"`
			ExpiresHours  *int    `json:"expires_hours"`
			AllowMedia    *bool   `json:"allow_media"`
			PersonID      *int64  `json:"person_id"`
			ClearPerson   bool    `json:"clear_person"`
			BoundName     *string `json:"bound_name"`
			RequireName   *bool   `json:"require_name"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		sh, err := srv.store.updateChatShare(id, body.Label, body.Password, body.ClearPassword, body.ExpiresHours, body.AllowMedia, body.PersonID, body.ClearPerson, body.BoundName, body.RequireName)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, sh)
	case http.MethodDelete:
		if err := srv.store.revokeChatShare(id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Guest standalone chat-only page: GET /r/{token}
func (srv *Server) handlePublicChatPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if r.URL.Path == "/r/webrtc.js" {
		data, err := webFS.ReadFile("web/webrtc.js")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/join/") {
		srv.handleFriendInviteJoinPage(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/f/") {
		srv.handlePublicFilePage(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/card/") {
		srv.handlePublicCardPage(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/drop/") {
		srv.handlePublicDropPage(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/t/") {
		srv.handlePublicTaskPage(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/r/s/") {
		srv.handlePublicItemPage(w, r)
		return
	}
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveChatShare(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<!doctype html><html><body style='background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:grid;place-items:center;height:100vh;margin:0'><div style='text-align:center'><h2>Link unavailable</h2><p>This private chat link has expired or been revoked.</p></div></body></html>")
		return
	}
	data, err := webFS.ReadFile("web/share_chat.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// Public room-scoped API: /api/public/chat/{token}/{action}[/{fileID}]
func (srv *Server) handlePublicChatAPI(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/join/") {
		srv.handleFriendInviteJoinAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/f/") {
		srv.handlePublicFileAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/card/") {
		srv.handlePublicCardAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/drop/") {
		srv.handlePublicDropAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/t/") {
		srv.handlePublicTaskAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/s/") {
		srv.handlePublicItemAPI(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/public/chat/peer/") {
		srv.handlePublicPeerAPI(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	sh, err := srv.store.lookupActiveChatShare(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "share link expired or revoked")
		return
	}

	if action == "icon.svg" && r.Method == http.MethodGet {
		icon, err := webFS.ReadFile("web/icon.svg")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		_, _ = w.Write(icon)
		return
	}

	if action == "manifest.json" && r.Method == http.MethodGet {
		name := "Private Chat"
		if !sh.HasPass || isGuestUnlocked(r, sh) {
			if sh.LockedName != "" {
				name = sh.RoomName
			} else if sh.RoomName != "" {
				name = "#" + sh.RoomName
			}
		}
		shortName := name
		if len([]rune(shortName)) > 16 {
			shortName = string([]rune(shortName)[:16])
		}
		startURL := "/r/" + rawToken
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"name":             name,
			"short_name":       shortName,
			"start_url":        startURL,
			"scope":            startURL,
			"display":          "standalone",
			"background_color": "#0d1117",
			"theme_color":      "#0d1117",
			"icons": []map[string]string{
				{
					"src":   "/api/public/chat/" + rawToken + "/icon.svg",
					"sizes": "any",
					"type":  "image/svg+xml",
				},
			},
		})
		return
	}

	if action == "info" && r.Method == http.MethodGet {
		resp := map[string]any{
			"room_name":    sh.RoomName,
			"label":        sh.Label,
			"needs_pass":   sh.HasPass,
			"unlocked":     isGuestUnlocked(r, sh),
			"allow_media":  sh.AllowMedia,
			"max_media_mb": maxGuestUploadBytes / (1 << 20),
			"locked_name":  sh.LockedName,
			"verified":     sh.LockedName != "",
			"require_name": sh.RequireName,
			"expires_at":   sh.ExpiresAt,
		}
		if srv.signupURL != "" {
			resp["signup_url"] = srv.signupURL
		}
		if pub, _ := srv.store.getSetting("chat_bg_public"); pub != "0" {
			var bgFID string
			var rDim string
			var rBG sql.NullInt64
			_ = srv.store.db.QueryRow(`SELECT bg_file_id, bg_dim FROM chat_rooms WHERE id = ?`, sh.RoomID).Scan(&rBG, &rDim)
			if rBG.Valid && rBG.Int64 > 0 {
				bgFID = strconv.FormatInt(rBG.Int64, 10)
			} else {
				bgFID, _ = srv.store.getSetting("chat_bg_file_id")
				rDim, _ = srv.store.getSetting("chat_bg_dim")
			}
			if bgFID != "" {
				resp["bg_url"] = "/api/public/chat/" + rawToken + "/bg?v=" + bgFID
				if rDim == "" {
					rDim = "0.65"
				}
				resp["bg_dim"] = rDim
			}
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	if action == "unlock" && r.Method == http.MethodPost {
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
		guestSessMu.Lock()
		guestSess[tok] = guestSession{ShareID: sh.ID, ExpiresAt: exp}
		guestSessMu.Unlock()
		http.SetCookie(w, &http.Cookie{
			Name:     guestCookiePrefix + strconv.FormatInt(sh.ID, 10),
			Value:    tok,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Expires:  exp,
		})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}

	if !isGuestUnlocked(r, sh) {
		writeErr(w, http.StatusUnauthorized, "passcode required")
		return
	}

	switch action {
	case "typing":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var body struct {
			Sender string `json:"sender"`
		}
		_ = decodeBody(w, r, &body)
		actor := sh.LockedName
		if actor == "" {
			actor = cleanGuestName(body.Sender)
		}
		if actor == "" {
			actor = "Guest"
		}
		liveChat.publish(ChatEvent{Type: "typing", RoomID: sh.RoomID, Actor: actor})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return

	case "read":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var body struct {
			Sender     string `json:"sender"`
			LastReadID int64  `json:"last_read_id"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		actor := sh.LockedName
		if actor == "" {
			actor = cleanGuestName(body.Sender)
		}
		if srv.store.setRoomReadDB(sh.RoomID, actor, body.LastReadID) {
			liveChat.publish(ChatEvent{Type: "read", RoomID: sh.RoomID, Actor: actor, LastReadID: body.LastReadID})
			var readUUID string
			_ = srv.store.db.QueryRow(`SELECT COALESCE(peer_uuid, '') FROM chat_messages WHERE id = ? AND room_id = ?`, body.LastReadID, sh.RoomID).Scan(&readUUID)
			go srv.relayPeerRead(sh.RoomID, actor, readUUID)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return

	case "read-state":
		writeJSON(w, http.StatusOK, srv.store.getRoomReadStateDB(sh.RoomID))
		return

	case "media":
		items, err := srv.store.listChatRoomMedia(sh.RoomID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
		return

	case "ice":
		srv.handleChatICE(w, r)
		return

	case "signal":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		actor := sh.LockedName
		if actor == "" {
			actor = "Guest"
		}
		srv.publishCallSignal(sh.RoomID, sh.RoomName, actor, true, r, w)
		return

	case "bg":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if pub, _ := srv.store.getSetting("chat_bg_public"); pub == "0" {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		var fidStr string
		var rBG sql.NullInt64
		_ = srv.store.db.QueryRow(`SELECT bg_file_id FROM chat_rooms WHERE id = ?`, sh.RoomID).Scan(&rBG)
		if rBG.Valid && rBG.Int64 > 0 {
			fidStr = strconv.FormatInt(rBG.Int64, 10)
		} else {
			fidStr, _ = srv.store.getSetting("chat_bg_file_id")
		}
		fid, err := strconv.ParseInt(strings.TrimSpace(fidStr), 10, 64)
		if err != nil || fid <= 0 {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		f, err := srv.store.getFile(fid)
		if err != nil || !strings.HasPrefix(strings.ToLower(f.MimeType), "image/") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		diskPath := filepath.Join(srv.store.uploadsDir, filepath.Base(f.StoredName))
		w.Header().Set("Content-Type", f.MimeType)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFile(w, r, diskPath)
		return

	case "messages":
		if len(parts) == 4 && parts[3] == "burn" && r.Method == http.MethodPost {
			mid, ok := parseID(parts[2])
			if !ok {
				writeErr(w, http.StatusBadRequest, "invalid message id")
				return
			}
			m, err := srv.store.getChatMessage(mid)
			if err != nil || m.RoomID != sh.RoomID || !m.BurnAfterRead {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			_, _ = srv.store.deleteChatMessage(mid)
			liveChat.publish(ChatEvent{Type: "message_deleted", RoomID: sh.RoomID, ID: mid})
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
		if len(parts) == 4 && parts[3] == "react" && r.Method == http.MethodPost {
			mid, ok := parseID(parts[2])
			if !ok {
				writeErr(w, http.StatusBadRequest, "invalid message id")
				return
			}
			var body struct {
				Emoji  string `json:"emoji"`
				Sender string `json:"sender"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON")
				return
			}
			actor, err := resolveGuestSender(sh, body.Sender)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			msg, err := srv.store.toggleChatReaction(mid, sh.RoomID, body.Emoji, actor)
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			liveChat.publish(ChatEvent{Type: "message_updated", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
			writeJSON(w, http.StatusOK, msg)
			return
		}
		if r.Method == http.MethodGet {
			msgs, err := srv.store.listChatMessages(sh.RoomID, "", false, 0, 100)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, msgs)
			return
		}
		if r.Method == http.MethodPost {
			ct := strings.ToLower(r.Header.Get("Content-Type"))
			if strings.HasPrefix(ct, "multipart/form-data") {
				if !sh.AllowMedia {
					writeErr(w, http.StatusForbidden, "media uploads are disabled for this room")
					return
				}
				srv.handleGuestMultipartMessage(w, r, sh)
				return
			}
			var body struct {
				Sender        string `json:"sender"`
				Body          string `json:"body"`
				ReplyToID     *int64 `json:"reply_to_id"`
				BurnAfterRead bool   `json:"burn_after_read"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid JSON")
				return
			}
			sender, err := resolveGuestSender(sh, body.Sender)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			msg, err := srv.store.createChatMessageFull(sh.RoomID, sender, body.Body, nil, body.ReplyToID, body.BurnAfterRead)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
			pushBody := msg.Body
			if msg.BurnAfterRead {
				pushBody = "🔥 Burn message"
			}
			srv.sendPushAsync(sender+" (#"+sh.RoomName+")", pushBody, "/?tab=chat&room="+strconv.FormatInt(sh.RoomID, 10))
			writeJSON(w, http.StatusCreated, msg)
			return
		}
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")

	case "files":
		if r.Method != http.MethodGet || len(parts) != 3 {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		fid, ok := parseID(parts[2])
		if !ok {
			writeErr(w, http.StatusBadRequest, "invalid file id")
			return
		}
		f, err := srv.store.roomOwnsFile(sh.RoomID, fid)
		if err != nil {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		diskPath := filepath.Join(srv.store.uploadsDir, filepath.Base(f.StoredName))
		w.Header().Set("Content-Type", f.MimeType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		safeDisp := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "").Replace(f.OrigName)
		if (strings.HasPrefix(f.MimeType, "image/") || strings.HasPrefix(f.MimeType, "video/") || strings.HasPrefix(f.MimeType, "audio/")) && r.URL.Query().Get("dl") != "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeDisp))
		} else {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeDisp))
		}
		http.ServeFile(w, r, diskPath)

	case "stream":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeErr(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		ch := liveChat.subscribe()
		defer liveChat.unsubscribe(ch)

		_, _ = io.WriteString(w, ": connected\n\n")
		flusher.Flush()

		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case payload, ok := <-ch:
				if !ok {
					return
				}
				var ev ChatEvent
				if json.Unmarshal(payload, &ev) != nil {
					continue
				}
				// Strict room isolation: never leak events from any other room!
				if ev.Type == "bg_updated" && (ev.RoomID == 0 || ev.RoomID == sh.RoomID) {
					_, _ = io.WriteString(w, "data: {\"type\":\"bg_updated\"}\n\n")
					flusher.Flush()
					continue
				}
				if ev.RoomID != sh.RoomID || (ev.Type != "message_created" && ev.Type != "message_updated" && ev.Type != "message_deleted" && ev.Type != "typing" && ev.Type != "read" && ev.Type != "call_signal") {
					continue
				}
				_, _ = io.WriteString(w, "data: ")
				_, _ = w.Write(payload)
				_, _ = io.WriteString(w, "\n\n")
				flusher.Flush()
			case <-ticker.C:
				if _, err := srv.store.lookupActiveChatShare(rawToken); err != nil {
					return
				}
				_, _ = io.WriteString(w, ": ping\n\n")
				flusher.Flush()
			}
		}

	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}

func (srv *Server) handleGuestMultipartMessage(w http.ResponseWriter, r *http.Request, sh chatShareRecord) {
	r.Body = http.MaxBytesReader(w, r.Body, maxGuestUploadBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart/form-data")
		return
	}
	var (
		sender        = "Guest"
		body          string
		replyToID     *int64
		burnAfterRead bool
		fileRec       *FileItem
		dstPath       string
		gotFile       bool
	)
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
		case "sender":
			b, _ := io.ReadAll(io.LimitReader(part, 128))
			if s := strings.TrimSpace(string(b)); s != "" {
				sender = s
			}
		case "body":
			b, _ := io.ReadAll(io.LimitReader(part, 8192))
			body = string(b)
		case "reply_to_id":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			if v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && v > 0 {
				replyToID = &v
			}
		case "burn_after_read":
			b, _ := io.ReadAll(io.LimitReader(part, 16))
			burnAfterRead = strings.TrimSpace(string(b)) == "1" || strings.EqualFold(strings.TrimSpace(string(b)), "true")
		case "file":
			if gotFile {
				_ = part.Close()
				continue
			}
			gotFile = true
			origName := filepath.Base(part.FileName())
			if origName == "." || origName == "/" || origName == "" {
				origName = "media.bin"
			}
			ext := strings.ToLower(filepath.Ext(origName))
			if len(ext) > 10 {
				ext = ""
			}
			randBuf := make([]byte, 16)
			if _, err := rand.Read(randBuf); err != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, "rng failed")
				return
			}
			stored := hex.EncodeToString(randBuf) + ext
			dstPath = filepath.Join(srv.store.uploadsDir, stored)
			dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
			if err != nil {
				_ = part.Close()
				writeErr(w, http.StatusInternalServerError, "could not save file")
				return
			}
			n, copyErr := io.Copy(dst, io.LimitReader(part, maxGuestUploadBytes+1))
			_ = dst.Close()
			_ = part.Close()
			if copyErr != nil || n > maxGuestUploadBytes {
				_ = os.Remove(dstPath)
				writeErr(w, http.StatusBadRequest, "file exceeds 20 MB guest limit")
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
			if partCT := strings.TrimSpace(part.Header.Get("Content-Type")); partCT != "" && partCT != "application/octet-stream" && (mimeType == "application/octet-stream" || mimeType == "text/plain; charset=utf-8") {
				if strings.HasPrefix(partCT, "video/") || strings.HasPrefix(partCT, "audio/") || strings.HasPrefix(partCT, "image/") {
					mimeType = partCT
				}
			}
			rec, err := srv.store.addFileRecord(FileItem{
				OrigName:   origName,
				StoredName: stored,
				MimeType:   mimeType,
				SizeBytes:  n,
				EntityType: "chat",
				EntityID:   sh.RoomID,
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
	resolvedSender, err := resolveGuestSender(sh, sender)
	if err != nil {
		if fileRec != nil {
			_ = srv.store.deleteFile(fileRec.ID)
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var fid *int64
	if fileRec != nil {
		id := fileRec.ID
		fid = &id
	}
	msg, err := srv.store.createChatMessageFull(sh.RoomID, resolvedSender, body, fid, replyToID, burnAfterRead)
	if err != nil {
		if fileRec != nil {
			_ = srv.store.deleteFile(fileRec.ID)
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
	pushBody := msg.Body
	if msg.BurnAfterRead {
		pushBody = "🔥 Burn media"
	} else if pushBody == "" && msg.File != nil {
		pushBody = "📎 " + msg.File.OrigName
	}
	srv.sendPushAsync(resolvedSender+" (#"+sh.RoomName+")", pushBody, "/?tab=chat&room="+strconv.FormatInt(sh.RoomID, 10))
	writeJSON(w, http.StatusCreated, msg)
}
