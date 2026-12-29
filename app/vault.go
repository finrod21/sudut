package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
)

const vaultEncPrefix = "enc:v1:"

var secretHandleRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)

func vaultKeyBytes() []byte {
	raw := strings.TrimSpace(os.Getenv("PORTAL_VAULT_KEY"))
	if raw == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func vaultEnabled() bool {
	return vaultKeyBytes() != nil
}

func normalizeSecretHandle(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, " ", "-")
	if s == "" {
		return ""
	}
	if !secretHandleRe.MatchString(s) {
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
				b.WriteRune(r)
			}
		}
		s = strings.Trim(b.String(), "-_")
		if len(s) > 48 {
			s = s[:48]
		}
	}
	return s
}

func encryptSecretIfConfigured(plain string) (string, error) {
	key := vaultKeyBytes()
	if key == nil || plain == "" || strings.HasPrefix(plain, vaultEncPrefix) {
		return plain, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return vaultEncPrefix + base64.StdEncoding.EncodeToString(ct), nil
}

func decryptSecretIfEncrypted(val string) string {
	if !strings.HasPrefix(val, vaultEncPrefix) {
		return val
	}
	key := vaultKeyBytes()
	if key == nil {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(val, vaultEncPrefix))
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return ""
	}
	ns := gcm.NonceSize()
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return ""
	}
	return string(pt)
}

type SecretMeta struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Handle    string `json:"handle"`
	Tags      string `json:"tags"`
	Encrypted bool   `json:"encrypted"`
	UpdatedAt string `json:"updated_at"`
}

func (s *Store) listSecretMeta() ([]SecretMeta, error) {
	rows, err := s.db.Query(`
		SELECT id, title, handle, content, tags, updated_at
		FROM clips
		WHERE (is_secret = 1 OR kind = 'secret')
		ORDER BY handle = '' ASC, updated_at DESC, id DESC
		LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecretMeta{}
	for rows.Next() {
		var m SecretMeta
		var content string
		if err := rows.Scan(&m.ID, &m.Title, &m.Handle, &content, &m.Tags, &m.UpdatedAt); err != nil {
			return nil, err
		}
		m.Encrypted = strings.HasPrefix(content, vaultEncPrefix)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) getSecretByHandle(handle string) (Clip, error) {
	h := normalizeSecretHandle(handle)
	if h == "" {
		return Clip{}, sql.ErrNoRows
	}
	var c Clip
	var pinned, secret int
	err := s.db.QueryRow(`
		SELECT id, title, handle, content, kind, tags, pinned, is_secret, created_by, copy_count, last_copied, created_at, updated_at
		FROM clips
		WHERE LOWER(handle) = LOWER(?) AND (is_secret = 1 OR kind = 'secret')
		LIMIT 1`, h).
		Scan(&c.ID, &c.Title, &c.Handle, &c.Content, &c.Kind, &c.Tags, &pinned, &secret, &c.CreatedBy, &c.CopyCount, &c.LastCopied, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, err
	}
	c.Pinned = pinned != 0
	c.IsSecret = secret != 0
	c.Content = decryptSecretIfEncrypted(c.Content)
	return c, nil
}

// redactKnownSecrets replaces any accidental plaintext secret clip values (len >= 8)
// posted by bot/AI tokens so credentials never leak into chat history.
func (s *Store) redactKnownSecrets(body string) (string, int) {
	if body == "" {
		return body, 0
	}
	rows, err := s.db.Query(`SELECT handle, title, content FROM clips WHERE (is_secret = 1 OR kind = 'secret')`)
	if err != nil {
		return body, 0
	}
	defer rows.Close()
	redacted := 0
	out := body
	for rows.Next() {
		var handle, title, raw string
		if rows.Scan(&handle, &title, &raw) != nil {
			continue
		}
		val := strings.TrimSpace(decryptSecretIfEncrypted(raw))
		if len(val) < 8 {
			continue
		}
		if strings.Contains(out, val) {
			lbl := handle
			if lbl == "" {
				lbl = title
			}
			if lbl == "" {
				lbl = "secret"
			}
			out = strings.ReplaceAll(out, val, "[REDACTED:"+lbl+"]")
			redacted++
		}
	}
	return out, redacted
}

func (srv *Server) handleSecrets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tok := authTokenFromCtx(r)
	if tok != nil && !tok.hasScope("clips:read") && !tok.hasScope("secrets:read") {
		writeErr(w, http.StatusForbidden, "token missing required scope: clips:read")
		return
	}
	items, err := srv.store.listSecretMeta()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"vault_encrypted": vaultEnabled(),
		"secrets":         items,
	})
}

func (srv *Server) handleSecretByHandle(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/secrets/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) < 1 || parts[0] == "" {
		writeErr(w, http.StatusBadRequest, "handle required")
		return
	}
	handle := parts[0]
	tok := authTokenFromCtx(r)
	if len(parts) == 2 && parts[1] == "reveal" && r.Method == http.MethodPost {
		if tok != nil && !tok.hasScope("secrets:read") && !tok.hasScope("chat:write") {
			writeErr(w, http.StatusForbidden, "token missing required scope: secrets:read")
			return
		}
		var req struct {
			RoomID int64 `json:"room_id"`
		}
		_ = decodeBody(w, r, &req)
		if tok != nil && req.RoomID > 0 && !tok.allowsRoom(req.RoomID) {
			writeErr(w, http.StatusForbidden, "token not allowed in this room")
			return
		}
		sec, err := srv.store.getSecretByHandle(handle)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "secret handle not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "secret_reveal", "clip", sec.ID)
		if req.RoomID > 0 {
			sender := "Vault"
			isBot := false
			actorTok := ""
			if tok != nil {
				sender = tok.Name
				isBot = tok.IsBot
				actorTok = tok.Name
			}
			msgBody := "🔑 Secret `" + sec.Handle + "`:\n" + sec.Content
			msg, err := srv.store.createChatMessageAttributed(req.RoomID, sender, msgBody, nil, nil, true, isBot, actorTok)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			liveChat.publish(ChatEvent{Type: "message_created", RoomID: msg.RoomID, ID: msg.ID, Message: &msg})
			writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "handle": sec.Handle, "burn_message_id": msg.ID, "room_id": msg.RoomID})
			return
		}
		// Require explicit secrets:read to return raw value directly
		if tok != nil && !tok.hasScope("secrets:read") {
			writeErr(w, http.StatusForbidden, "token missing required scope: secrets:read")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"handle": sec.Handle, "title": sec.Title, "value": sec.Content})
		return
	}
	if r.Method != http.MethodGet || len(parts) != 1 {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if tok != nil && !tok.hasScope("secrets:read") {
		writeErr(w, http.StatusForbidden, "token missing required scope: secrets:read")
		return
	}
	sec, err := srv.store.getSecretByHandle(handle)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "secret handle not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	srv.store.recordAgentAudit(tok, "secret_read", "clip", sec.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":         sec.ID,
		"handle":     sec.Handle,
		"title":      sec.Title,
		"value":      sec.Content,
		"updated_at": sec.UpdatedAt,
	})
}
