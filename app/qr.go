package main

import (
	"database/sql"
	"fmt"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

type QRItem struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Payload    string `json:"payload"`
	Kind       string `json:"kind"` // parking, ticket, wifi, voucher, loyalty, other
	ExpiresOn  string `json:"expires_on"`
	Notes      string `json:"notes"`
	FileID     *int64 `json:"file_id"`
	Pinned     bool   `json:"pinned"`
	Used       bool   `json:"used"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

func normalizeQRKind(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "parking", "ticket", "wifi", "voucher", "loyalty", "other":
		return strings.ToLower(strings.TrimSpace(k))
	default:
		return "other"
	}
}

func renderQRPNG(payload string, size int) ([]byte, error) {
	if size < 128 {
		size = 128
	}
	if size > 1024 {
		size = 1024
	}
	q, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	// DisableBorder=false guarantees a proper quiet zone for mall/parking scanners
	q.DisableBorder = false
	return q.PNG(size)
}

func (s *Store) listQRCodes(kind, status, query string, limit int) ([]QRItem, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var clauses []string
	var args []any
	if k := strings.ToLower(strings.TrimSpace(kind)); k != "" && k != "all" {
		clauses = append(clauses, "kind = ?")
		args = append(args, k)
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active", "":
		clauses = append(clauses, "used = 0")
	case "used":
		clauses = append(clauses, "used = 1")
	case "all":
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(title LIKE ? OR payload LIKE ? OR notes LIKE ? OR kind LIKE ?)")
		args = append(args, like, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT id, title, payload, kind, expires_on, notes, file_id, pinned, used, created_at, updated_at
		FROM qr_codes %s
		ORDER BY used ASC, pinned DESC, updated_at DESC, id DESC
		LIMIT ?`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []QRItem{}
	for rows.Next() {
		var it QRItem
		var fid sql.NullInt64
		var pinned, used int
		if err := rows.Scan(&it.ID, &it.Title, &it.Payload, &it.Kind, &it.ExpiresOn, &it.Notes, &fid, &pinned, &used, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		if fid.Valid {
			v := fid.Int64
			it.FileID = &v
		}
		it.Pinned = pinned != 0
		it.Used = used != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) getQRCode(id int64) (QRItem, error) {
	var it QRItem
	var fid sql.NullInt64
	var pinned, used int
	err := s.db.QueryRow(`
		SELECT id, title, payload, kind, expires_on, notes, file_id, pinned, used, created_at, updated_at
		FROM qr_codes WHERE id = ?`, id).
		Scan(&it.ID, &it.Title, &it.Payload, &it.Kind, &it.ExpiresOn, &it.Notes, &fid, &pinned, &used, &it.CreatedAt, &it.UpdatedAt)
	if fid.Valid {
		v := fid.Int64
		it.FileID = &v
	}
	it.Pinned = pinned != 0
	it.Used = used != 0
	return it, err
}

func (s *Store) createQRCode(it QRItem) (QRItem, error) {
	now := nowISO()
	it.Kind = normalizeQRKind(it.Kind)
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" {
		it.Title = strings.ToUpper(it.Kind[:1]) + it.Kind[1:] + " QR"
	}
	res, err := s.db.Exec(
		`INSERT INTO qr_codes (title, payload, kind, expires_on, notes, file_id, pinned, used, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.Title, it.Payload, it.Kind, strings.TrimSpace(it.ExpiresOn), strings.TrimSpace(it.Notes),
		it.FileID, boolInt(it.Pinned), boolInt(it.Used), now, now,
	)
	if err != nil {
		return it, err
	}
	it.ID, _ = res.LastInsertId()
	it.CreatedAt = now
	it.UpdatedAt = now
	return it, nil
}

func (s *Store) updateQRCode(id int64, it QRItem) (QRItem, error) {
	now := nowISO()
	it.Kind = normalizeQRKind(it.Kind)
	it.Title = strings.TrimSpace(it.Title)
	if it.Title == "" {
		it.Title = strings.ToUpper(it.Kind[:1]) + it.Kind[1:] + " QR"
	}
	res, err := s.db.Exec(
		`UPDATE qr_codes SET title=?, payload=?, kind=?, expires_on=?, notes=?, file_id=?, pinned=?, used=?, updated_at=? WHERE id=?`,
		it.Title, it.Payload, it.Kind, strings.TrimSpace(it.ExpiresOn), strings.TrimSpace(it.Notes),
		it.FileID, boolInt(it.Pinned), boolInt(it.Used), now, id,
	)
	if err != nil {
		return it, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return it, sql.ErrNoRows
	}
	it.ID = id
	it.UpdatedAt = now
	return it, nil
}

func (s *Store) deleteQRCode(id int64) error {
	_, err := s.db.Exec(`DELETE FROM qr_codes WHERE id=?`, id)
	return err
}
