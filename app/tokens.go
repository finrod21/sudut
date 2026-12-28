package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

type APIToken struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	LastUsed  string `json:"last_used"`
	CreatedAt string `json:"created_at"`
}

func hashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *Store) createAPIToken(name string) (APIToken, string, error) {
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
		`INSERT INTO api_tokens (name, token_hash, prefix, last_used, created_at) VALUES (?, ?, ?, '', ?)`,
		name, hash, prefix, now,
	)
	if err != nil {
		return APIToken{}, "", err
	}
	id, _ := res.LastInsertId()
	return APIToken{
		ID:        id,
		Name:      name,
		Prefix:    prefix,
		CreatedAt: now,
	}, raw, nil
}

func (s *Store) listAPITokens() ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT id, name, prefix, last_used, created_at FROM api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &t.LastUsed, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) deleteAPIToken(id int64) error {
	_, err := s.db.Exec(`DELETE FROM api_tokens WHERE id=?`, id)
	return err
}

func (s *Store) verifyAPIToken(raw string) bool {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "ptl_") || len(raw) < 20 {
		return false
	}
	hash := hashAPIToken(raw)
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM api_tokens WHERE token_hash = ?`, hash).Scan(&id); err != nil {
		return false
	}
	_, _ = s.db.Exec(`UPDATE api_tokens SET last_used = ? WHERE id = ?`, nowISO(), id)
	return true
}
