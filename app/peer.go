package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	peerPairPrefix    = "sudut-pair://"
	peerMaxClockSkew  = 5 * time.Minute
	maxPeerMediaBytes = 20 << 20 // 20 MB direct peer-to-peer media cap
)

type PeerNode struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	RemoteURL    string `json:"remote_url"`
	PersonID     *int64 `json:"person_id,omitempty"`
	RoomID       *int64 `json:"room_id,omitempty"`
	Birthday     string `json:"birthday"`
	Bio          string `json:"bio"`
	Likes        string `json:"likes"`
	Dislikes     string `json:"dislikes"`
	LastSeenAt   string `json:"last_seen_at"`
	Status       string `json:"status"` // pending, active, revoked
	PendingQueue int    `json:"pending_queue"`
	CreatedAt    string `json:"created_at"`
}

type peerNodeRecord struct {
	PeerNode
	RemoteToken    string
	LocalTokenHash string
	SharedSecret   string
}

type peerPairBundle struct {
	URL      string `json:"url"`
	Token    string `json:"token"`
	Secret   string `json:"secret"`
	Name     string `json:"name"`
	Birthday string `json:"birthday,omitempty"`
	Bio      string `json:"bio,omitempty"`
	Likes    string `json:"likes,omitempty"`
	Dislikes string `json:"dislikes,omitempty"`
}

type peerProfilePayload struct {
	Name     string `json:"name"`
	Birthday string `json:"birthday,omitempty"`
	Bio      string `json:"bio,omitempty"`
	Likes    string `json:"likes,omitempty"`
	Dislikes string `json:"dislikes,omitempty"`
}

type peerInboxEvent struct {
	EventUUID string              `json:"event_uuid"`
	Kind      string              `json:"kind"` // message, card_sync, call_signal, read
	Sender    string              `json:"sender,omitempty"`
	Body      string              `json:"body,omitempty"`
	IsBot     bool                `json:"is_bot,omitempty"`
	Card      *peerProfilePayload `json:"card,omitempty"`
	Signal    json.RawMessage     `json:"signal,omitempty"`
	ReadUUID  string              `json:"read_uuid,omitempty"`
	SentAt    string              `json:"sent_at,omitempty"`
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func signPeerBody(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func verifyPeerSignature(secret, ts, sigHeader string, body []byte) bool {
	unixSec, err := strconv.ParseInt(strings.TrimSpace(ts), 10, 64)
	if err != nil {
		return false
	}
	diff := time.Since(time.Unix(unixSec, 0))
	if diff < 0 {
		diff = -diff
	}
	if diff > peerMaxClockSkew {
		return false
	}
	expected := signPeerBody(secret, ts, body)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(sigHeader)))
}

func normalizePeerBaseURL(raw string) (string, error) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return "", errors.New("peer URL must start with http:// or https://")
	}
	return u, nil
}

func (s *Store) peerSelfProfile() peerProfilePayload {
	owner, _ := s.getSetting("owner")
	if strings.TrimSpace(owner) == "" {
		owner = "Friend"
	}
	var bday, bio, likes, dislikes string
	_ = s.db.QueryRow(`SELECT birthday, bio, likes, dislikes FROM card_shares WHERE revoked = 0 ORDER BY id DESC LIMIT 1`).
		Scan(&bday, &bio, &likes, &dislikes)
	return peerProfilePayload{
		Name:     cleanField(owner, 60),
		Birthday: cleanField(bday, 10),
		Bio:      cleanField(bio, 280),
		Likes:    cleanField(likes, 240),
		Dislikes: cleanField(dislikes, 240),
	}
}

func (s *Store) ensurePeerCRMAndRoom(name string, card peerProfilePayload) (personID, roomID int64, err error) {
	disp := cleanGuestName(name)
	if disp == "" {
		disp = "Peer"
	}
	ts := nowISO()
	pRes, err := s.db.Exec(`
		INSERT INTO people (name, nickname, relation, birthday, likes, dislikes, tags, notes, last_talked, created_at, updated_at)
		VALUES (?, '', 'friend', ?, ?, ?, 'sudut-peer', ?, ?, ?, ?)`,
		disp, card.Birthday, card.Likes, card.Dislikes, card.Bio, ts[:10], ts, ts,
	)
	if err != nil {
		return 0, 0, err
	}
	personID, _ = pRes.LastInsertId()

	roomBase := "Peer: " + disp
	if len([]rune(roomBase)) > 36 {
		roomBase = string([]rune(roomBase)[:36])
	}
	roomName := roomBase
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM chat_rooms WHERE LOWER(name) = LOWER(?)`, roomName).Scan(&exists); err == nil && exists > 0 {
		roomName = fmt.Sprintf("%s #%d", roomBase, personID)
	}
	rRes, err := s.db.Exec(`INSERT INTO chat_rooms (name, created_at) VALUES (?, ?)`, roomName, ts)
	if err != nil {
		return personID, 0, err
	}
	roomID, _ = rRes.LastInsertId()
	return personID, roomID, nil
}

func (s *Store) listPeers() ([]PeerNode, error) {
	rows, err := s.db.Query(`
		SELECT p.id, p.name, p.remote_url, p.person_id, p.room_id, p.birthday, p.bio, p.likes, p.dislikes, p.last_seen_at, p.status, p.created_at,
		       (SELECT COUNT(*) FROM peer_outbox o WHERE o.peer_id = p.id AND o.sent_at = '')
		FROM peer_nodes p
		ORDER BY p.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerNode{}
	for rows.Next() {
		var pn PeerNode
		var pid, rid sql.NullInt64
		if err := rows.Scan(&pn.ID, &pn.Name, &pn.RemoteURL, &pid, &rid, &pn.Birthday, &pn.Bio, &pn.Likes, &pn.Dislikes, &pn.LastSeenAt, &pn.Status, &pn.CreatedAt, &pn.PendingQueue); err != nil {
			return nil, err
		}
		if pid.Valid {
			v := pid.Int64
			pn.PersonID = &v
		}
		if rid.Valid {
			v := rid.Int64
			pn.RoomID = &v
		}
		out = append(out, pn)
	}
	return out, rows.Err()
}

func (s *Store) lookupPeerByLocalToken(rawToken string) (peerNodeRecord, error) {
	var rec peerNodeRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	var pid, rid sql.NullInt64
	err := s.db.QueryRow(`
		SELECT id, name, remote_url, remote_token, local_token_hash, shared_secret, person_id, room_id, birthday, bio, likes, dislikes, last_seen_at, status, created_at
		FROM peer_nodes WHERE local_token_hash = ? AND status != 'revoked'`, hashShareToken(rawToken)).
		Scan(&rec.ID, &rec.Name, &rec.RemoteURL, &rec.RemoteToken, &rec.LocalTokenHash, &rec.SharedSecret, &pid, &rid, &rec.Birthday, &rec.Bio, &rec.Likes, &rec.Dislikes, &rec.LastSeenAt, &rec.Status, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	if pid.Valid {
		v := pid.Int64
		rec.PersonID = &v
	}
	if rid.Valid {
		v := rid.Int64
		rec.RoomID = &v
	}
	return rec, nil
}

func (s *Store) lookupPeerByID(id int64) (peerNodeRecord, error) {
	var rec peerNodeRecord
	var pid, rid sql.NullInt64
	err := s.db.QueryRow(`
		SELECT id, name, remote_url, remote_token, local_token_hash, shared_secret, person_id, room_id, birthday, bio, likes, dislikes, last_seen_at, status, created_at
		FROM peer_nodes WHERE id = ?`, id).
		Scan(&rec.ID, &rec.Name, &rec.RemoteURL, &rec.RemoteToken, &rec.LocalTokenHash, &rec.SharedSecret, &pid, &rid, &rec.Birthday, &rec.Bio, &rec.Likes, &rec.Dislikes, &rec.LastSeenAt, &rec.Status, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	if pid.Valid {
		v := pid.Int64
		rec.PersonID = &v
	}
	if rid.Valid {
		v := rid.Int64
		rec.RoomID = &v
	}
	return rec, nil
}

func (s *Store) applyPeerCard(rec peerNodeRecord, card peerProfilePayload) {
	ts := nowISO()
	_, _ = s.db.Exec(
		`UPDATE peer_nodes SET name = ?, birthday = ?, bio = ?, likes = ?, dislikes = ?, last_seen_at = ? WHERE id = ?`,
		cleanField(card.Name, 60), cleanField(card.Birthday, 10), cleanField(card.Bio, 280), cleanField(card.Likes, 240), cleanField(card.Dislikes, 240), ts, rec.ID,
	)
	if rec.PersonID != nil && *rec.PersonID > 0 {
		_, _ = s.db.Exec(
			`UPDATE people SET birthday = COALESCE(NULLIF(?, ''), birthday), likes = COALESCE(NULLIF(?, ''), likes), dislikes = COALESCE(NULLIF(?, ''), dislikes), updated_at = ? WHERE id = ?`,
			cleanField(card.Birthday, 10), cleanField(card.Likes, 240), cleanField(card.Dislikes, 240), ts, *rec.PersonID,
		)
	}
}

func (srv *Server) postSignedPeer(remoteURL, path, secret string, body []byte) (int, []byte, error) {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := signPeerBody(secret, ts, body)
	req, err := http.NewRequest(http.MethodPost, remoteURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Sudut-Time", ts)
	req.Header.Set("X-Sudut-Sig", sig)
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, respBytes, nil
}

func (srv *Server) relayPeerCallSignal(roomID int64, actor string, sigBytes []byte) {
	var peerID int64
	if err := srv.store.db.QueryRow(`SELECT id FROM peer_nodes WHERE room_id = ? AND status = 'active' LIMIT 1`, roomID).Scan(&peerID); err != nil {
		return
	}
	rec, err := srv.store.lookupPeerByID(peerID)
	if err != nil || rec.Status != "active" || rec.RemoteURL == "" || rec.RemoteToken == "" {
		return
	}
	sender := strings.TrimSpace(actor)
	if sender == "" || strings.EqualFold(sender, "Me") {
		sender = srv.store.peerSelfProfile().Name
	}
	evUUID, _ := randomHex(12)
	payload, _ := json.Marshal(peerInboxEvent{
		EventUUID: evUUID,
		Kind:      "call_signal",
		Sender:    sender,
		Signal:    sigBytes,
		SentAt:    nowISO(),
	})
	_, _, _ = srv.postSignedPeer(rec.RemoteURL, "/api/public/chat/peer/"+rec.RemoteToken+"/inbox", rec.SharedSecret, payload)
}

func (srv *Server) relayPeerRead(roomID int64, actor, readUUID string) {
	var peerID int64
	if err := srv.store.db.QueryRow(`SELECT id FROM peer_nodes WHERE room_id = ? AND status = 'active' LIMIT 1`, roomID).Scan(&peerID); err != nil {
		return
	}
	rec, err := srv.store.lookupPeerByID(peerID)
	if err != nil || rec.Status != "active" || rec.RemoteURL == "" || rec.RemoteToken == "" {
		return
	}
	sender := strings.TrimSpace(actor)
	if sender == "" || strings.EqualFold(sender, "Me") {
		sender = srv.store.peerSelfProfile().Name
	}
	evUUID, _ := randomHex(12)
	payload, _ := json.Marshal(peerInboxEvent{
		EventUUID: evUUID,
		Kind:      "read",
		Sender:    sender,
		ReadUUID:  strings.TrimSpace(readUUID),
		SentAt:    nowISO(),
	})
	_, _, _ = srv.postSignedPeer(rec.RemoteURL, "/api/public/chat/peer/"+rec.RemoteToken+"/inbox", rec.SharedSecret, payload)
}

func peerMediaSigPayload(evUUID, sha256Hex, encFilename, encSender, encBody string) []byte {
	return []byte(evUUID + "\n" + sha256Hex + "\n" + encFilename + "\n" + encSender + "\n" + encBody)
}

func (srv *Server) enqueuePeerTextFallback(peerID int64, evUUID, sender, bodyText, sentAt string, isBot ...bool) {
	bot := len(isBot) > 0 && isBot[0]
	ev := peerInboxEvent{
		EventUUID: evUUID,
		Kind:      "message",
		Sender:    sender,
		Body:      bodyText,
		IsBot:     bot,
		SentAt:    sentAt,
	}
	payload, _ := json.Marshal(ev)
	_, err := srv.store.db.Exec(
		`INSERT INTO peer_outbox (peer_id, event_uuid, kind, payload_json, attempts, next_retry_at, sent_at, last_error, created_at) VALUES (?, ?, 'message', ?, 0, '', '', '', ?)`,
		peerID, evUUID, string(payload), nowISO(),
	)
	if err == nil {
		go srv.store.retryPeerOutbox(srv)
	}
}

func (srv *Server) sendPeerMediaMessage(rec peerNodeRecord, evUUID, sender string, msg ChatMessage) {
	file := msg.File
	fallback := func(reason string) {
		txt := msg.Body
		note := "📎 " + file.OrigName + " (" + reason + ")"
		if txt == "" {
			txt = note
		} else {
			txt = txt + "\n" + note
		}
		srv.enqueuePeerTextFallback(rec.ID, evUUID, sender, txt, msg.CreatedAt)
	}
	if file.SizeBytes <= 0 || file.SizeBytes > maxPeerMediaBytes {
		fallback("media exceeds 20 MB peer transfer limit")
		return
	}
	srcPath := filepath.Join(srv.store.uploadsDir, filepath.Base(file.StoredName))
	f, err := os.Open(srcPath)
	if err != nil {
		fallback("media unavailable on sender's Sudut")
		return
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		fallback("could not read media")
		return
	}
	shaHex := hex.EncodeToString(h.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		fallback("could not rewind media")
		return
	}

	encName := url.QueryEscape(file.OrigName)
	encSender := url.QueryEscape(sender)
	encBody := url.QueryEscape(msg.Body)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	sig := signPeerBody(rec.SharedSecret, ts, peerMediaSigPayload(evUUID, shaHex, encName, encSender, encBody))

	req, err := http.NewRequest(http.MethodPost, rec.RemoteURL+"/api/public/chat/peer/"+rec.RemoteToken+"/media", f)
	if err != nil {
		fallback("media stays local on sender's Sudut")
		return
	}
	req.ContentLength = file.SizeBytes
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Sudut-Time", ts)
	req.Header.Set("X-Sudut-Sig", sig)
	req.Header.Set("X-Sudut-UUID", evUUID)
	req.Header.Set("X-Sudut-SHA256", shaHex)
	req.Header.Set("X-Sudut-Filename", encName)
	req.Header.Set("X-Sudut-Sender", encSender)
	req.Header.Set("X-Sudut-Body", encBody)

	client := &http.Client{Timeout: 45 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fallback("media transfer failed — stays local on sender's Sudut")
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		_, _ = srv.store.db.Exec(`UPDATE peer_nodes SET last_seen_at = ? WHERE id = ?`, nowISO(), rec.ID)
		return
	}
	if resp.StatusCode == http.StatusRequestEntityTooLarge {
		fallback("receiver storage quota full or >20 MB")
		return
	}
	fallback("media stays local on sender's Sudut")
}

func (srv *Server) handlePeerMedia(w http.ResponseWriter, r *http.Request, rec peerNodeRecord) {
	if rec.Status != "active" || rec.RoomID == nil {
		writeErr(w, http.StatusConflict, "peer not active")
		return
	}
	evUUID := strings.TrimSpace(r.Header.Get("X-Sudut-UUID"))
	shaHeader := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Sudut-SHA256")))
	encName := r.Header.Get("X-Sudut-Filename")
	encSender := r.Header.Get("X-Sudut-Sender")
	encBody := r.Header.Get("X-Sudut-Body")
	if evUUID == "" || len(evUUID) > 64 || len(shaHeader) != 64 {
		writeErr(w, http.StatusBadRequest, "missing media headers")
		return
	}
	if !verifyPeerSignature(rec.SharedSecret, r.Header.Get("X-Sudut-Time"), r.Header.Get("X-Sudut-Sig"), peerMediaSigPayload(evUUID, shaHeader, encName, encSender, encBody)) {
		writeErr(w, http.StatusUnauthorized, "invalid peer signature or clock skew")
		return
	}
	// Idempotency check before touching disk
	var existingID int64
	if err := srv.store.db.QueryRow(`SELECT id FROM chat_messages WHERE peer_uuid = ?`, evUUID).Scan(&existingID); err == nil && existingID > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true, "id": existingID})
		return
	}
	origName, _ := url.QueryUnescape(encName)
	origName = filepath.Base(strings.TrimSpace(origName))
	if origName == "." || origName == "/" || origName == "" {
		origName = "media.bin"
	}
	rawSender, _ := url.QueryUnescape(encSender)
	sender := cleanGuestName(rawSender)
	if sender == "" {
		sender = rec.Name
	}
	caption, _ := url.QueryUnescape(encBody)
	caption = strings.TrimSpace(caption)

	ext := strings.ToLower(filepath.Ext(origName))
	if len(ext) > 10 {
		ext = ""
	}
	randBuf := make([]byte, 16)
	if _, err := rand.Read(randBuf); err != nil {
		writeErr(w, http.StatusInternalServerError, "rng failed")
		return
	}
	stored := hex.EncodeToString(randBuf) + ext
	dstPath := filepath.Join(srv.store.uploadsDir, stored)
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save file")
		return
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(dst, io.TeeReader(io.LimitReader(r.Body, maxPeerMediaBytes+1), hasher))
	_ = dst.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusBadRequest, "upload interrupted")
		return
	}
	if n > maxPeerMediaBytes {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusRequestEntityTooLarge, "media exceeds 20 MB peer limit")
		return
	}
	if !hmac.Equal([]byte(hex.EncodeToString(hasher.Sum(nil))), []byte(shaHeader)) {
		_ = os.Remove(dstPath)
		writeErr(w, http.StatusUnauthorized, "media checksum mismatch")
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
	fileRec, err := srv.store.addFileRecord(FileItem{
		OrigName:   origName,
		StoredName: stored,
		MimeType:   mimeType,
		SizeBytes:  n,
		EntityType: "chat",
		EntityID:   *rec.RoomID,
	})
	if err != nil {
		_ = os.Remove(dstPath)
		if strings.Contains(strings.ToLower(err.Error()), "quota") {
			writeErr(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	ts := nowISO()
	res, err := srv.store.db.Exec(
		`INSERT INTO chat_messages (room_id, sender, body, file_id, reply_to_id, pinned, expires_at, burn_after_read, peer_uuid, created_at) VALUES (?, ?, ?, ?, NULL, 0, '', 0, ?, ?)`,
		*rec.RoomID, sender, caption, fileRec.ID, evUUID, ts,
	)
	if err != nil {
		_ = srv.store.deleteFile(fileRec.ID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true})
		return
	}
	mid, _ := res.LastInsertId()
	_, _ = srv.store.db.Exec(`UPDATE peer_nodes SET last_seen_at = ? WHERE id = ?`, ts, rec.ID)
	if msg, err := srv.store.getChatMessage(mid); err == nil {
		liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
		srv.dispatchRoomWebhook(msg)
		preview := caption
		if preview == "" {
			preview = "📎 " + origName
		}
		srv.sendPushAsync("🌐 "+sender+" (Peer)", preview, "/?tab=chat&room="+strconv.FormatInt(msg.RoomID, 10))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": mid, "file_id": fileRec.ID})
}

func (srv *Server) enqueuePeerMessage(msg ChatMessage) {
	var peerID int64
	if err := srv.store.db.QueryRow(`SELECT id FROM peer_nodes WHERE room_id = ? AND status = 'active' LIMIT 1`, msg.RoomID).Scan(&peerID); err != nil {
		return
	}
	evUUID, err := randomHex(16)
	if err != nil {
		return
	}
	if msg.ID > 0 {
		_, _ = srv.store.db.Exec(`UPDATE chat_messages SET peer_uuid = ? WHERE id = ? AND (peer_uuid IS NULL OR peer_uuid = '')`, evUUID, msg.ID)
	}
	sender := strings.TrimSpace(msg.Sender)
	if sender == "" || strings.EqualFold(sender, "Me") {
		sender = srv.store.peerSelfProfile().Name
	}
	if msg.File != nil {
		if rec, err := srv.store.lookupPeerByID(peerID); err == nil && rec.Status == "active" && rec.RemoteURL != "" && rec.RemoteToken != "" {
			go srv.sendPeerMediaMessage(rec, evUUID, sender, msg)
			return
		}
	}
	bodyText := msg.Body
	if bodyText == "" && msg.File != nil {
		bodyText = "📎 " + msg.File.OrigName + " (media stays local on sender's Sudut)"
	}
	srv.enqueuePeerTextFallback(peerID, evUUID, sender, bodyText, msg.CreatedAt, msg.IsBot)
}

func (srv *Server) enqueuePeerCardSync(peerID int64) error {
	rec, err := srv.store.lookupPeerByID(peerID)
	if err != nil {
		return err
	}
	if rec.Status != "active" {
		return errors.New("peer is not active")
	}
	evUUID, _ := randomHex(16)
	card := srv.store.peerSelfProfile()
	ev := peerInboxEvent{
		EventUUID: evUUID,
		Kind:      "card_sync",
		Card:      &card,
		SentAt:    nowISO(),
	}
	payload, _ := json.Marshal(ev)
	_, err = srv.store.db.Exec(
		`INSERT INTO peer_outbox (peer_id, event_uuid, kind, payload_json, attempts, next_retry_at, sent_at, last_error, created_at) VALUES (?, ?, 'card_sync', ?, 0, '', '', '', ?)`,
		peerID, evUUID, string(payload), nowISO(),
	)
	if err != nil {
		return err
	}
	go srv.store.retryPeerOutbox(srv)
	return nil
}

func (s *Store) retryPeerOutbox(srv *Server) int {
	now := time.Now()
	nowStr := now.Format(time.RFC3339)
	rows, err := s.db.Query(`
		SELECT o.id, o.peer_id, o.payload_json, o.attempts, p.remote_url, p.remote_token, p.shared_secret
		FROM peer_outbox o
		JOIN peer_nodes p ON p.id = o.peer_id
		WHERE o.sent_at = '' AND p.status = 'active' AND (o.next_retry_at = '' OR o.next_retry_at <= ?)
		ORDER BY o.id ASC LIMIT 25`, nowStr)
	if err != nil {
		return 0
	}
	type job struct {
		id, peerID int64
		payload    string
		attempts   int
		url, tok   string
		secret     string
	}
	var jobs []job
	for rows.Next() {
		var j job
		if rows.Scan(&j.id, &j.peerID, &j.payload, &j.attempts, &j.url, &j.tok, &j.secret) == nil {
			jobs = append(jobs, j)
		}
	}
	_ = rows.Close()

	delivered := 0
	for _, j := range jobs {
		code, respBody, err := srv.postSignedPeer(j.url, "/api/public/chat/peer/"+j.tok+"/inbox", j.secret, []byte(j.payload))
		if err == nil && code >= 200 && code < 300 {
			ts := nowISO()
			_, _ = s.db.Exec(`UPDATE peer_outbox SET sent_at = ?, last_error = '' WHERE id = ?`, ts, j.id)
			_, _ = s.db.Exec(`UPDATE peer_nodes SET last_seen_at = ? WHERE id = ?`, ts, j.peerID)
			delivered++
			continue
		}
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		} else {
			errMsg = fmt.Sprintf("HTTP %d %s", code, strings.TrimSpace(string(respBody)))
		}
		if len(errMsg) > 180 {
			errMsg = errMsg[:180]
		}
		nextDelay := time.Duration(1<<min(j.attempts, 6)) * time.Minute
		nextAt := now.Add(nextDelay).Format(time.RFC3339)
		_, _ = s.db.Exec(`UPDATE peer_outbox SET attempts = attempts + 1, next_retry_at = ?, last_error = ? WHERE id = ?`, nextAt, errMsg, j.id)
	}
	return delivered
}

// Owner handlers

func (srv *Server) handlePeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	items, err := srv.store.listPeers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (srv *Server) handlePeerInvite(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		BaseURL string `json:"base_url"`
	}
	_ = decodeBody(w, r, &body)
	baseURL := strings.TrimRight(strings.TrimSpace(body.BaseURL), "/")
	if baseURL == "" {
		baseURL = srv.publicURL
	}
	baseURL, err := normalizePeerBaseURL(baseURL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "set PORTAL_PUBLIC_URL or provide your node's http(s):// base_url")
		return
	}
	tok, err := randomHex(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "rng failed")
		return
	}
	secret, err := randomHex(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "rng failed")
		return
	}
	prof := srv.store.peerSelfProfile()
	res, err := srv.store.db.Exec(
		`INSERT INTO peer_nodes (name, remote_url, remote_token, local_token_hash, shared_secret, status, created_at) VALUES ('Pending Peer', '', '', ?, ?, 'pending', ?)`,
		hashShareToken(tok), secret, nowISO(),
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	id, _ := res.LastInsertId()
	bundle := peerPairBundle{
		URL: baseURL, Token: tok, Secret: secret,
		Name: prof.Name, Birthday: prof.Birthday, Bio: prof.Bio, Likes: prof.Likes, Dislikes: prof.Dislikes,
	}
	rawJSON, _ := json.Marshal(bundle)
	pairCode := peerPairPrefix + base64.RawURLEncoding.EncodeToString(rawJSON)
	writeJSON(w, http.StatusCreated, map[string]any{
		"peer_id":   id,
		"pair_code": pairCode,
		"url":       baseURL,
	})
}

func (srv *Server) handlePeerPair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		PairCode string `json:"pair_code"`
		BaseURL  string `json:"base_url"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	code := strings.TrimSpace(body.PairCode)
	code = strings.TrimPrefix(code, peerPairPrefix)
	rawJSON, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid pairing code")
		return
	}
	var b peerPairBundle
	if err := json.Unmarshal(rawJSON, &b); err != nil || b.Token == "" || len(b.Secret) < 32 {
		writeErr(w, http.StatusBadRequest, "malformed pairing bundle")
		return
	}
	remoteURL, err := normalizePeerBaseURL(b.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	myURL := strings.TrimRight(strings.TrimSpace(body.BaseURL), "/")
	if myURL == "" {
		myURL = srv.publicURL
	}
	myURL, err = normalizePeerBaseURL(myURL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "set PORTAL_PUBLIC_URL or provide your node's http(s):// base_url")
		return
	}
	myTok, err := randomHex(24)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "rng failed")
		return
	}
	myProf := srv.store.peerSelfProfile()
	acceptPayload, _ := json.Marshal(struct {
		URL      string `json:"url"`
		Token    string `json:"token"`
		Name     string `json:"name"`
		Birthday string `json:"birthday,omitempty"`
		Bio      string `json:"bio,omitempty"`
		Likes    string `json:"likes,omitempty"`
		Dislikes string `json:"dislikes,omitempty"`
	}{
		URL: myURL, Token: myTok,
		Name: myProf.Name, Birthday: myProf.Birthday, Bio: myProf.Bio, Likes: myProf.Likes, Dislikes: myProf.Dislikes,
	})
	status, respBytes, err := srv.postSignedPeer(remoteURL, "/api/public/chat/peer/"+b.Token+"/accept", b.Secret, acceptPayload)
	if err != nil || status < 200 || status >= 300 {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("peer handshake failed (HTTP %d): %v %s", status, err, string(respBytes)))
		return
	}
	var peerCard peerProfilePayload
	_ = json.Unmarshal(respBytes, &peerCard)
	if peerCard.Name == "" {
		peerCard.Name = b.Name
	}
	if peerCard.Birthday == "" {
		peerCard.Birthday = b.Birthday
	}
	if peerCard.Bio == "" {
		peerCard.Bio = b.Bio
	}
	if peerCard.Likes == "" {
		peerCard.Likes = b.Likes
	}
	if peerCard.Dislikes == "" {
		peerCard.Dislikes = b.Dislikes
	}
	pid, rid, err := srv.store.ensurePeerCRMAndRoom(peerCard.Name, peerCard)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	ts := nowISO()
	res, err := srv.store.db.Exec(`
		INSERT INTO peer_nodes (name, remote_url, remote_token, local_token_hash, shared_secret, person_id, room_id, birthday, bio, likes, dislikes, last_seen_at, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)`,
		cleanField(peerCard.Name, 60), remoteURL, b.Token, hashShareToken(myTok), b.Secret, pid, rid,
		peerCard.Birthday, peerCard.Bio, peerCard.Likes, peerCard.Dislikes, ts, ts,
	)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	id, _ := res.LastInsertId()
	liveChat.publish(ChatEvent{Type: "room_created", RoomID: rid})
	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":        true,
		"peer_id":   id,
		"name":      peerCard.Name,
		"person_id": pid,
		"room_id":   rid,
	})
}

func (srv *Server) handlePeerByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/peers/"), "/")
	if rest == "invite" {
		srv.handlePeerInvite(w, r)
		return
	}
	if rest == "pair" {
		srv.handlePeerPair(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid peer id")
		return
	}
	if len(parts) == 2 && parts[1] == "sync-card" && r.Method == http.MethodPost {
		if err := srv.enqueuePeerCardSync(id); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if r.Method == http.MethodDelete && len(parts) == 1 {
		res, err := srv.store.db.Exec(`UPDATE peer_nodes SET status = 'revoked' WHERE id = ?`, id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
}

// Public signed peer API: /api/public/chat/peer/{token}/{accept|inbox}

func (srv *Server) handlePublicPeerAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/peer/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	rec, err := srv.store.lookupPeerByLocalToken(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "peer not found or revoked")
		return
	}
	if action == "media" {
		srv.handlePeerMedia(w, r, rec)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad body")
		return
	}
	if !verifyPeerSignature(rec.SharedSecret, r.Header.Get("X-Sudut-Time"), r.Header.Get("X-Sudut-Sig"), body) {
		writeErr(w, http.StatusUnauthorized, "invalid peer signature or clock skew")
		return
	}

	switch action {
	case "accept":
		if rec.Status != "pending" {
			writeErr(w, http.StatusConflict, "peer invite already used")
			return
		}
		var req struct {
			URL      string `json:"url"`
			Token    string `json:"token"`
			Name     string `json:"name"`
			Birthday string `json:"birthday"`
			Bio      string `json:"bio"`
			Likes    string `json:"likes"`
			Dislikes string `json:"dislikes"`
		}
		if err := json.Unmarshal(body, &req); err != nil || req.Token == "" {
			writeErr(w, http.StatusBadRequest, "invalid accept payload")
			return
		}
		remoteURL, err := normalizePeerBaseURL(req.URL)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		card := peerProfilePayload{Name: req.Name, Birthday: req.Birthday, Bio: req.Bio, Likes: req.Likes, Dislikes: req.Dislikes}
		pid, rid, err := srv.store.ensurePeerCRMAndRoom(req.Name, card)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		ts := nowISO()
		_, err = srv.store.db.Exec(`
			UPDATE peer_nodes
			SET name = ?, remote_url = ?, remote_token = ?, person_id = ?, room_id = ?,
			    birthday = ?, bio = ?, likes = ?, dislikes = ?, last_seen_at = ?, status = 'active'
			WHERE id = ?`,
			cleanField(req.Name, 60), remoteURL, req.Token, pid, rid,
			cleanField(req.Birthday, 10), cleanField(req.Bio, 280), cleanField(req.Likes, 240), cleanField(req.Dislikes, 240), ts, rec.ID,
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		liveChat.publish(ChatEvent{Type: "room_created", RoomID: rid})
		srv.sendPushAsync("🌐 New Sudut Peer!", req.Name+" paired with your node", "/?tab=chat&room="+strconv.FormatInt(rid, 10))
		writeJSON(w, http.StatusOK, srv.store.peerSelfProfile())

	case "inbox":
		if rec.Status != "active" || rec.RoomID == nil {
			writeErr(w, http.StatusConflict, "peer not active")
			return
		}
		var ev peerInboxEvent
		if err := json.Unmarshal(body, &ev); err != nil || ev.EventUUID == "" {
			writeErr(w, http.StatusBadRequest, "invalid inbox payload")
			return
		}
		switch ev.Kind {
		case "read":
			sender := cleanGuestName(ev.Sender)
			if sender == "" {
				sender = rec.Name
			}
			var targetID int64
			if ru := strings.TrimSpace(ev.ReadUUID); ru != "" {
				_ = srv.store.db.QueryRow(`SELECT id FROM chat_messages WHERE room_id = ? AND peer_uuid = ? LIMIT 1`, *rec.RoomID, ru).Scan(&targetID)
			}
			if targetID == 0 {
				// Fallback for messages created before peer_uuid read tracking.
				_ = srv.store.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM chat_messages WHERE room_id = ?`, *rec.RoomID).Scan(&targetID)
			}
			if targetID > 0 && srv.store.setRoomReadDB(*rec.RoomID, sender, targetID) {
				liveChat.publish(ChatEvent{
					Type:       "read",
					RoomID:     *rec.RoomID,
					Actor:      sender,
					LastReadID: targetID,
				})
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "card_sync":
			if ev.Card != nil {
				srv.store.applyPeerCard(rec, *ev.Card)
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "call_signal":
			if len(ev.Signal) == 0 {
				writeErr(w, http.StatusBadRequest, "missing signal")
				return
			}
			var sp callSignalPayload
			if err := json.Unmarshal(ev.Signal, &sp); err != nil || !validCallKind(sp.Kind) {
				writeErr(w, http.StatusBadRequest, "invalid call signal")
				return
			}
			sender := cleanGuestName(ev.Sender)
			if sender == "" {
				sender = rec.Name
			}
			if sp.Alert {
				// Sender's local msg_id does not map to the receiver's database.
				sp.MsgID = 0
				if b, err := json.Marshal(sp); err == nil {
					ev.Signal = b
				}
			}
			liveChat.publish(ChatEvent{
				Type:   "call_signal",
				RoomID: *rec.RoomID,
				Actor:  sender,
				Signal: ev.Signal,
			})
			if sp.Kind == "ring" {
				if sp.Alert {
					pushTitle := alertBadgePrefix(normalizeAlertSeverity(sp.Severity)) + " " + sender
					pushBody := strings.TrimSpace(sp.Title)
					if pushBody == "" {
						pushBody = "Urgent alert (Peer)"
					}
					srv.sendPushAsync(pushTitle, pushBody, "/?tab=chat&room="+strconv.FormatInt(*rec.RoomID, 10))
				} else {
					mode := "voice"
					if sp.Video {
						mode = "video"
					}
					srv.sendPushAsync("📞 "+sender+" is calling…", "Incoming "+mode+" call (Peer)", "/?tab=chat&room="+strconv.FormatInt(*rec.RoomID, 10))
				}
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		case "message":
			// Idempotency check: duplicate event_uuid returns 200 without duplicating row
			var existingID int64
			if err := srv.store.db.QueryRow(`SELECT id FROM chat_messages WHERE peer_uuid = ?`, ev.EventUUID).Scan(&existingID); err == nil && existingID > 0 {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true, "id": existingID})
				return
			}
			sender := cleanGuestName(ev.Sender)
			if sender == "" {
				sender = rec.Name
			}
			text := strings.TrimSpace(ev.Body)
			if text == "" {
				writeErr(w, http.StatusBadRequest, "empty message")
				return
			}
			ts := nowISO()
			res, err := srv.store.db.Exec(
				`INSERT INTO chat_messages (room_id, sender, body, file_id, reply_to_id, pinned, expires_at, burn_after_read, is_bot, actor_token, peer_uuid, created_at) VALUES (?, ?, ?, NULL, NULL, 0, '', 0, ?, ?, ?, ?)`,
				*rec.RoomID, sender, text, boolInt(ev.IsBot), "", ev.EventUUID, ts,
			)
			if err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true})
				return
			}
			mid, _ := res.LastInsertId()
			_, _ = srv.store.db.Exec(`UPDATE peer_nodes SET last_seen_at = ? WHERE id = ?`, ts, rec.ID)
			if msg, err := srv.store.getChatMessage(mid); err == nil {
				liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
				srv.dispatchRoomWebhook(msg)
				srv.sendPushAsync("🌐 "+sender+" (Peer)", text, "/?tab=chat&room="+strconv.FormatInt(msg.RoomID, 10))
			}
			writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": mid})
		default:
			writeErr(w, http.StatusBadRequest, "unknown event kind")
		}
	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}
