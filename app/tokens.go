package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

var validTokenScopes = map[string]bool{
	"full":         true,
	"chat:read":    true,
	"chat:write":   true,
	"alert:send":   true,
	"notes:read":   true,
	"notes:write":  true,
	"tasks:read":   true,
	"tasks:write":  true,
	"money:read":   true,
	"money:write":  true,
	"people:read":  true,
	"people:write": true,
	"clips:read":   true,
	"clips:write":  true,
	"secrets:read": true,
}

type APIToken struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Prefix         string `json:"prefix"`
	Scopes         string `json:"scopes"`
	AllowedRoomIDs string `json:"allowed_room_ids"`
	IsBot          bool   `json:"is_bot"`
	LastUsed       string `json:"last_used"`
	CreatedAt      string `json:"created_at"`
}

type AgentAuditEntry struct {
	ID         int64  `json:"id"`
	TokenID    int64  `json:"token_id"`
	TokenName  string `json:"token_name"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   int64  `json:"target_id"`
	CreatedAt  string `json:"created_at"`
}

func normalizeTokenScopes(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "full", nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		sc := strings.ToLower(strings.TrimSpace(part))
		if sc == "" {
			continue
		}
		if !validTokenScopes[sc] {
			return "", fmt.Errorf("unknown scope: %s", sc)
		}
		if sc == "full" {
			return "full", nil
		}
		if !seen[sc] {
			seen[sc] = true
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		return "full", nil
	}
	return strings.Join(out, ","), nil
}

func normalizeAllowedRoomIDs(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	seen := map[int64]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, strconv.FormatInt(id, 10))
	}
	return strings.Join(out, ",")
}

func (t *APIToken) hasScope(need string) bool {
	if t == nil {
		return true
	}
	need = strings.ToLower(strings.TrimSpace(need))
	if need == "" {
		return true
	}
	for _, part := range strings.Split(t.Scopes, ",") {
		sc := strings.ToLower(strings.TrimSpace(part))
		if sc == "full" || sc == need {
			return true
		}
	}
	return false
}

func (t *APIToken) allowsRoom(roomID int64) bool {
	if t == nil || strings.TrimSpace(t.AllowedRoomIDs) == "" {
		return true
	}
	for _, part := range strings.Split(t.AllowedRoomIDs, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && id == roomID {
			return true
		}
	}
	return false
}

func hashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *Store) createAPIToken(name string) (APIToken, string, error) {
	return s.createAPITokenWithOptions(name, "full", "", true)
}

func (s *Store) createAPITokenWithOptions(name, rawScopes, rawRooms string, isBot bool) (APIToken, string, error) {
	scopes, err := normalizeTokenScopes(rawScopes)
	if err != nil {
		return APIToken{}, "", err
	}
	rooms := normalizeAllowedRoomIDs(rawRooms)
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return APIToken{}, "", err
	}
	raw := "ptl_" + hex.EncodeToString(buf)
	prefix := raw[:12]
	hash := hashAPIToken(raw)
	now := nowISO()
	name = strings.TrimSpace(name)
	if name == "" {
		name = "vps-token"
	}
	res, err := s.db.Exec(
		`INSERT INTO api_tokens (name, token_hash, prefix, scopes, allowed_room_ids, is_bot, last_used, created_at) VALUES (?, ?, ?, ?, ?, ?, '', ?)`,
		name, hash, prefix, scopes, rooms, boolInt(isBot), now,
	)
	if err != nil {
		return APIToken{}, "", err
	}
	id, _ := res.LastInsertId()
	return APIToken{
		ID:             id,
		Name:           name,
		Prefix:         prefix,
		Scopes:         scopes,
		AllowedRoomIDs: rooms,
		IsBot:          isBot,
		CreatedAt:      now,
	}, raw, nil
}

func (s *Store) listAPITokens() ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT id, name, prefix, scopes, allowed_room_ids, is_bot, last_used, created_at FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		var isBotInt int
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &t.Scopes, &t.AllowedRoomIDs, &isBotInt, &t.LastUsed, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.IsBot = isBotInt != 0
		if strings.TrimSpace(t.Scopes) == "" {
			t.Scopes = "full"
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) deleteAPIToken(id int64) error {
	_, err := s.db.Exec(`DELETE FROM api_tokens WHERE id=?`, id)
	return err
}

func (s *Store) verifyAPITokenMeta(raw string) (*APIToken, bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "ptl_") || len(raw) < 20 {
		return nil, false
	}
	hash := hashAPIToken(raw)
	var t APIToken
	var isBotInt int
	if err := s.db.QueryRow(
		`SELECT id, name, prefix, scopes, allowed_room_ids, is_bot, last_used, created_at FROM api_tokens WHERE token_hash = ?`,
		hash,
	).Scan(&t.ID, &t.Name, &t.Prefix, &t.Scopes, &t.AllowedRoomIDs, &isBotInt, &t.LastUsed, &t.CreatedAt); err != nil {
		return nil, false
	}
	t.IsBot = isBotInt != 0
	if strings.TrimSpace(t.Scopes) == "" {
		t.Scopes = "full"
	}
	_, _ = s.db.Exec(`UPDATE api_tokens SET last_used = ? WHERE id = ?`, nowISO(), t.ID)
	return &t, true
}

func (s *Store) verifyAPIToken(raw string) bool {
	_, ok := s.verifyAPITokenMeta(raw)
	return ok
}

func (s *Store) recordAgentAudit(tok *APIToken, action, targetType string, targetID int64) {
	if tok == nil {
		return
	}
	_, _ = s.db.Exec(
		`INSERT INTO agent_audit (token_id, token_name, action, target_type, target_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		tok.ID, tok.Name, action, targetType, targetID, nowISO(),
	)
	_, _ = s.db.Exec(`DELETE FROM agent_audit WHERE id <= (SELECT id FROM agent_audit ORDER BY id DESC LIMIT 1 OFFSET 1000)`)
}

func (s *Store) listAgentAudit(limit int) ([]AgentAuditEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id, token_id, token_name, action, target_type, target_id, created_at FROM agent_audit ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentAuditEntry{}
	for rows.Next() {
		var e AgentAuditEntry
		if err := rows.Scan(&e.ID, &e.TokenID, &e.TokenName, &e.Action, &e.TargetType, &e.TargetID, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
