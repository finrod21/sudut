package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type FriendInvite struct {
	ID         int64  `json:"id"`
	Label      string `json:"label"`
	HasPass    bool   `json:"has_pass"`
	AllowMedia bool   `json:"allow_media"`
	MaxUses    int    `json:"max_uses"`
	UsedCount  int    `json:"used_count"`
	ExpiresAt  string `json:"expires_at"`
	Expired    bool   `json:"expired"`
	Exhausted  bool   `json:"exhausted"`
	Revoked    bool   `json:"revoked"`
	CreatedAt  string `json:"created_at"`
}

type friendInviteRecord struct {
	FriendInvite
	TokenHash string
	PassHash  string
}

func (s *Store) listFriendInvites() ([]FriendInvite, error) {
	rows, err := s.db.Query(`
		SELECT id, label, pass_hash, allow_media, max_uses, used_count, expires_at, revoked, created_at
		FROM friend_invites
		ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FriendInvite{}
	for rows.Next() {
		var inv FriendInvite
		var passHash string
		var allowMedia, revoked int
		if err := rows.Scan(&inv.ID, &inv.Label, &passHash, &allowMedia, &inv.MaxUses, &inv.UsedCount, &inv.ExpiresAt, &revoked, &inv.CreatedAt); err != nil {
			return nil, err
		}
		inv.HasPass = passHash != ""
		inv.AllowMedia = allowMedia == 1
		inv.Revoked = revoked == 1
		inv.Expired = shareExpired(inv.ExpiresAt)
		inv.Exhausted = inv.MaxUses > 0 && inv.UsedCount >= inv.MaxUses
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *Store) createFriendInvite(label, password string, expiresHours, maxUses int, allowMedia bool) (FriendInvite, string, error) {
	rawBuf := make([]byte, 24)
	if _, err := rand.Read(rawBuf); err != nil {
		return FriendInvite{}, "", err
	}
	rawToken := hex.EncodeToString(rawBuf)
	tokHash := hashShareToken(rawToken)

	label = strings.TrimSpace(label)
	if len(label) > 64 {
		label = label[:64]
	}
	if maxUses < 0 {
		maxUses = 0
	}
	var passHash string
	if pw := strings.TrimSpace(password); pw != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return FriendInvite{}, "", err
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
	ts := nowISO()
	res, err := s.db.Exec(
		`INSERT INTO friend_invites (token_hash, label, pass_hash, allow_media, max_uses, used_count, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, 0, ?, 0, ?)`,
		tokHash, label, passHash, am, maxUses, expiresAt, ts,
	)
	if err != nil {
		return FriendInvite{}, "", err
	}
	id, _ := res.LastInsertId()
	return FriendInvite{
		ID:         id,
		Label:      label,
		HasPass:    passHash != "",
		AllowMedia: allowMedia,
		MaxUses:    maxUses,
		UsedCount:  0,
		ExpiresAt:  expiresAt,
		CreatedAt:  ts,
	}, rawToken, nil
}

func (s *Store) revokeFriendInvite(id int64) error {
	res, err := s.db.Exec(`UPDATE friend_invites SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) lookupActiveFriendInvite(rawToken string) (friendInviteRecord, error) {
	var rec friendInviteRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	h := hashShareToken(rawToken)
	var allowMedia, revoked int
	err := s.db.QueryRow(`
		SELECT id, label, token_hash, pass_hash, allow_media, max_uses, used_count, expires_at, revoked, created_at
		FROM friend_invites
		WHERE token_hash = ?`, h).
		Scan(&rec.ID, &rec.Label, &rec.TokenHash, &rec.PassHash, &allowMedia, &rec.MaxUses, &rec.UsedCount, &rec.ExpiresAt, &revoked, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	rec.HasPass = rec.PassHash != ""
	rec.AllowMedia = allowMedia == 1
	rec.Revoked = revoked == 1
	rec.Expired = shareExpired(rec.ExpiresAt)
	rec.Exhausted = rec.MaxUses > 0 && rec.UsedCount >= rec.MaxUses
	if rec.Revoked || rec.Expired || rec.Exhausted {
		return rec, sql.ErrNoRows
	}
	return rec, nil
}

type registerFriendResult struct {
	PersonID    int64
	DisplayName string
	RoomID      int64
	RoomName    string
	ShareToken  string
	WelcomeMsg  ChatMessage
}

func cleanField(raw string, maxRunes int) string {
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
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return s
}

func (s *Store) registerFriendViaInvite(inv friendInviteRecord, name, nickname, contact, howMet, birthday string) (registerFriendResult, error) {
	var out registerFriendResult
	name = cleanField(name, 60)
	nickname = cleanField(nickname, 40)
	contact = cleanField(contact, 120)
	howMet = cleanField(howMet, 120)
	birthday = cleanField(birthday, 10)
	if birthday != "" {
		if _, err := time.Parse("2006-01-02", birthday); err != nil {
			birthday = ""
		}
	}

	displayName := name
	if nickname != "" {
		displayName = nickname
	}
	displayName = cleanGuestName(displayName)
	if len([]rune(name)) < 2 || strings.EqualFold(name, "guest") || strings.EqualFold(name, "anon") || strings.EqualFold(name, "anonymous") {
		return out, errors.New("please enter your real name (min 2 characters)")
	}
	if len([]rune(displayName)) < 2 {
		displayName = cleanGuestName(name)
	}

	// Pre-generate personal share token before entering transaction
	rawBuf := make([]byte, 24)
	if _, err := rand.Read(rawBuf); err != nil {
		return out, err
	}
	shareToken := hex.EncodeToString(rawBuf)
	shareHash := hashShareToken(shareToken)

	tx, err := s.db.Begin()
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()

	// Atomic usage increment prevents racing past max_uses
	res, err := tx.Exec(
		`UPDATE friend_invites SET used_count = used_count + 1 WHERE id = ? AND revoked = 0 AND (max_uses = 0 OR used_count < max_uses)`,
		inv.ID,
	)
	if err != nil {
		return out, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return out, sql.ErrNoRows
	}

	ts := nowISO()
	pRes, err := tx.Exec(`
		INSERT INTO people (name, nickname, relation, contact, how_met, birthday, tags, notes, last_talked, created_at, updated_at)
		VALUES (?, ?, 'friend', ?, ?, ?, 'qr-invite', ?, ?, ?, ?)`,
		name, nickname, contact, howMet, birthday,
		func() string {
			if inv.Label != "" {
				return "Added via QR invite: " + inv.Label
			}
			return "Added via QR invite"
		}(),
		ts[:10], ts, ts,
	)
	if err != nil {
		return out, err
	}
	personID, _ := pRes.LastInsertId()

	// Create unique 1:1 DM room: "DM: Budi" (or "DM: Budi #2" if taken)
	roomBase := "DM: " + displayName
	if len([]rune(roomBase)) > 36 {
		roomBase = string([]rune(roomBase)[:36])
	}
	roomName := roomBase
	var exists int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_rooms WHERE LOWER(name) = LOWER(?)`, roomName).Scan(&exists); err == nil && exists > 0 {
		roomName = fmt.Sprintf("%s #%d", roomBase, personID)
	}
	rRes, err := tx.Exec(`INSERT INTO chat_rooms (name, created_at) VALUES (?, ?)`, roomName, ts)
	if err != nil {
		return out, err
	}
	roomID, _ := rRes.LastInsertId()

	am := 0
	if inv.AllowMedia {
		am = 1
	}
	// Permanent personal DM link locked to this person's ID (revocable anytime)
	if _, err := tx.Exec(`
		INSERT INTO chat_shares (room_id, token_hash, label, pass_hash, allow_media, person_id, bound_name, require_name, expires_at, revoked, created_at)
		VALUES (?, ?, ?, '', ?, ?, ?, 1, '', 0, ?)`,
		roomID, shareHash, displayName, am, personID, displayName, ts,
	); err != nil {
		return out, err
	}

	welcomeParts := []string{fmt.Sprintf("👋 %s joined via Friend QR", name)}
	if contact != "" {
		welcomeParts = append(welcomeParts, "contact: "+contact)
	}
	if howMet != "" {
		welcomeParts = append(welcomeParts, "met: "+howMet)
	}
	if birthday != "" {
		welcomeParts = append(welcomeParts, "bday: "+birthday)
	}
	welcomeBody := strings.Join(welcomeParts, " · ")
	mRes, err := tx.Exec(
		`INSERT INTO chat_messages (room_id, sender, body, file_id, pinned, created_at) VALUES (?, ?, ?, NULL, 0, ?)`,
		roomID, displayName, welcomeBody, ts,
	)
	if err != nil {
		return out, err
	}
	msgID, _ := mRes.LastInsertId()

	if err := tx.Commit(); err != nil {
		return out, err
	}

	out = registerFriendResult{
		PersonID:    personID,
		DisplayName: displayName,
		RoomID:      roomID,
		RoomName:    roomName,
		ShareToken:  shareToken,
		WelcomeMsg: ChatMessage{
			ID:        msgID,
			RoomID:    roomID,
			Sender:    displayName,
			Body:      welcomeBody,
			CreatedAt: ts,
		},
	}
	return out, nil
}

// Owner handlers

func (srv *Server) handleFriendInvites(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listFriendInvites()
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
			MaxUses      *int   `json:"max_uses"`
			AllowMedia   *bool  `json:"allow_media"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		maxUses := 1
		if body.MaxUses != nil {
			maxUses = *body.MaxUses
		}
		allowMedia := true
		if body.AllowMedia != nil {
			allowMedia = *body.AllowMedia
		}
		inv, rawToken, err := srv.store.createFriendInvite(body.Label, body.Password, body.ExpiresHours, maxUses, allowMedia)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		urlPath := "/r/join/" + rawToken
		fullURL := ""
		if srv.publicURL != "" {
			fullURL = srv.publicURL + urlPath
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"invite":     inv,
			"token":      rawToken,
			"url_path":   urlPath,
			"url":        fullURL,
			"public_url": srv.publicURL,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleFriendInviteByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/friend-invites/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid invite id")
		return
	}
	if err := srv.store.revokeFriendInvite(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Public pages & API under /r/join/{token} and /api/public/chat/join/{token}/{action}

func (srv *Server) handleFriendInviteJoinPage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/join/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveFriendInvite(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<!doctype html><html><body style='background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:grid;place-items:center;height:100vh;margin:0'><div style='text-align:center'><h2>Invite unavailable</h2><p>This friend QR invite has been used up, expired, or revoked.</p></div></body></html>")
		return
	}
	data, err := webFS.ReadFile("web/join_friend.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (srv *Server) handleFriendInviteJoinAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/join/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	inv, err := srv.store.lookupActiveFriendInvite(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "invite expired, used up, or revoked")
		return
	}

	switch action {
	case "info":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		resp := map[string]any{
			"label":       inv.Label,
			"needs_pass":  inv.HasPass,
			"allow_media": inv.AllowMedia,
			"max_uses":    inv.MaxUses,
			"used_count":  inv.UsedCount,
			"expires_at":  inv.ExpiresAt,
		}
		if srv.signupURL != "" {
			resp["signup_url"] = srv.signupURL
		}
		writeJSON(w, http.StatusOK, resp)
	case "register":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ip := srv.clientIP(r)
		if srv.rateLimited(ip) {
			writeErr(w, http.StatusTooManyRequests, "too many attempts, wait 5 minutes")
			return
		}
		var body struct {
			Password string `json:"password"`
			Name     string `json:"name"`
			Nickname string `json:"nickname"`
			Contact  string `json:"contact"`
			HowMet   string `json:"how_met"`
			Birthday string `json:"birthday"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if inv.PassHash != "" {
			if bcrypt.CompareHashAndPassword([]byte(inv.PassHash), []byte(body.Password)) != nil {
				srv.recordFailure(ip)
				writeErr(w, http.StatusUnauthorized, "wrong passcode")
				return
			}
		}
		res, err := srv.store.registerFriendViaInvite(inv, body.Name, body.Nickname, body.Contact, body.HowMet, body.Birthday)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "invite already used up or revoked")
				return
			}
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		liveChat.publish(ChatEvent{Type: "room_created", RoomID: res.RoomID})
		liveChat.publish(ChatEvent{Type: "message_created", RoomID: res.RoomID, ID: res.WelcomeMsg.ID, Message: &res.WelcomeMsg})
		srv.sendPushAsync("New Friend Connected", res.DisplayName+" joined via QR!", "/?tab=chat&room="+strconv.FormatInt(res.RoomID, 10))
		writeJSON(w, http.StatusCreated, map[string]any{
			"ok":           true,
			"redirect":     "/r/" + res.ShareToken,
			"token":        res.ShareToken,
			"room_name":    res.RoomName,
			"display_name": res.DisplayName,
			"person_id":    res.PersonID,
		})
	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}
