package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type ItemShare struct {
	ID           int64  `json:"id"`
	ItemType     string `json:"item_type"` // note | debt
	ItemID       int64  `json:"item_id"`
	Label        string `json:"label"`
	AllowEdit    bool   `json:"allow_edit"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Revoked      bool   `json:"revoked"`
	LastEditedBy string `json:"last_edited_by,omitempty"`
	LastEditedAt string `json:"last_edited_at,omitempty"`
	CreatedAt    string `json:"created_at"`
}

func validItemShareType(t string) bool {
	return t == "note" || t == "debt"
}

func (s *Store) listItemShares(itemType string, itemID int64) ([]ItemShare, error) {
	rows, err := s.db.Query(
		`SELECT id, item_type, item_id, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at
		 FROM item_shares WHERE item_type = ? AND item_id = ? ORDER BY id DESC`,
		itemType, itemID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemShare{}
	for rows.Next() {
		var sh ItemShare
		var allowEdit, rev int
		if err := rows.Scan(&sh.ID, &sh.ItemType, &sh.ItemID, &sh.Label, &allowEdit, &sh.ExpiresAt, &rev, &sh.LastEditedBy, &sh.LastEditedAt, &sh.CreatedAt); err != nil {
			return nil, err
		}
		sh.AllowEdit = allowEdit != 0
		sh.Revoked = rev != 0
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) createItemShare(itemType string, itemID int64, label string, allowEdit bool, expiresHours int) (ItemShare, string, error) {
	if !validItemShareType(itemType) {
		return ItemShare{}, "", errors.New("unsupported item_type")
	}
	if itemType == "note" {
		if _, err := s.getNote(itemID); err != nil {
			return ItemShare{}, "", err
		}
	} else {
		if _, err := s.getDebt(itemID); err != nil {
			return ItemShare{}, "", err
		}
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return ItemShare{}, "", err
	}
	raw := hex.EncodeToString(buf)
	hash := hashAPIToken(raw)
	now := nowISO()
	exp := ""
	if expiresHours > 0 {
		exp = time.Now().Add(time.Duration(expiresHours) * time.Hour).Format(time.RFC3339)
	}
	label = strings.TrimSpace(label)
	res, err := s.db.Exec(
		`INSERT INTO item_shares (item_type, item_id, token_hash, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, 0, '', '', ?)`,
		itemType, itemID, hash, label, boolInt(allowEdit), exp, now,
	)
	if err != nil {
		return ItemShare{}, "", err
	}
	id, _ := res.LastInsertId()
	return ItemShare{ID: id, ItemType: itemType, ItemID: itemID, Label: label, AllowEdit: allowEdit, ExpiresAt: exp, CreatedAt: now}, raw, nil
}

func (s *Store) revokeItemShare(id int64) error {
	res, err := s.db.Exec(`UPDATE item_shares SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) lookupActiveItemShare(rawToken string) (ItemShare, error) {
	hash := hashAPIToken(strings.TrimSpace(rawToken))
	var sh ItemShare
	var allowEdit, rev int
	err := s.db.QueryRow(
		`SELECT id, item_type, item_id, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at
		 FROM item_shares WHERE token_hash = ?`,
		hash,
	).Scan(&sh.ID, &sh.ItemType, &sh.ItemID, &sh.Label, &allowEdit, &sh.ExpiresAt, &rev, &sh.LastEditedBy, &sh.LastEditedAt, &sh.CreatedAt)
	if err != nil {
		return sh, err
	}
	sh.AllowEdit = allowEdit != 0
	sh.Revoked = rev != 0
	if sh.Revoked {
		return sh, errors.New("revoked")
	}
	if sh.ExpiresAt != "" {
		if exp, err := time.Parse(time.RFC3339, sh.ExpiresAt); err == nil && time.Now().After(exp) {
			return sh, errors.New("expired")
		}
	}
	return sh, nil
}

func (s *Store) touchItemShareEdited(id int64, editor string) {
	ed := cleanGuestName(editor)
	if ed == "" {
		ed = "Guest"
	}
	_, _ = s.db.Exec(`UPDATE item_shares SET last_edited_by = ?, last_edited_at = ? WHERE id = ?`, ed, nowISO(), id)
}

func (srv *Server) handleItemShares(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		itemType := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
		itemID, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if !validItemShareType(itemType) || itemID <= 0 {
			writeErr(w, http.StatusBadRequest, "valid type (note|debt) and id required")
			return
		}
		items, err := srv.store.listItemShares(itemType, itemID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			ItemType     string `json:"item_type"`
			ItemID       int64  `json:"item_id"`
			Label        string `json:"label"`
			AllowEdit    bool   `json:"allow_edit"`
			ExpiresHours int    `json:"expires_hours"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		body.ItemType = strings.ToLower(strings.TrimSpace(body.ItemType))
		sh, raw, err := srv.store.createItemShare(body.ItemType, body.ItemID, body.Label, body.AllowEdit, body.ExpiresHours)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "item not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		urlPath := "/r/s/" + raw
		fullURL := ""
		if srv.publicURL != "" {
			fullURL = srv.publicURL + urlPath
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"share":      sh,
			"token":      raw,
			"url_path":   urlPath,
			"url":        fullURL,
			"public_url": srv.publicURL,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleItemShareByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/item-shares/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if err := srv.store.revokeItemShare(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handlePublicItemPage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/s/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveItemShare(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Link unavailable</title><body style="font-family:system-ui;background:#080b12;color:#edf2f7;display:grid;place-items:center;min-height:100vh;margin:0"><div style="text-align:center;padding:24px"><h2>Link expired or revoked</h2><p style="color:#94a3b8">Ask the sender for a fresh link.</p></div></body>`))
		return
	}
	data, err := webFS.ReadFile("web/share_item.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (srv *Server) handlePublicItemAPI(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/public/chat/s/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	sh, err := srv.store.lookupActiveItemShare(tok)
	if err != nil {
		writeErr(w, http.StatusNotFound, "share link expired or revoked")
		return
	}
	owner, _ := srv.store.getSetting("owner")
	if strings.TrimSpace(owner) == "" {
		owner = "Owner"
	}

	switch r.Method {
	case http.MethodGet:
		if sh.ItemType == "note" {
			n, err := srv.store.getNote(sh.ItemID)
			if err != nil {
				writeErr(w, http.StatusNotFound, "note not found")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"item_type":      "note",
				"owner":          owner,
				"label":          sh.Label,
				"allow_edit":     sh.AllowEdit,
				"expires_at":     sh.ExpiresAt,
				"last_edited_by": sh.LastEditedBy,
				"last_edited_at": sh.LastEditedAt,
				"note": map[string]any{
					"id":         n.ID,
					"note_date":  n.NoteDate,
					"title":      n.Title,
					"body":       n.Body,
					"tags":       n.Tags,
					"updated_at": n.UpdatedAt,
				},
			})
			return
		}
		d, err := srv.store.getDebt(sh.ItemID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "IOU not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"item_type":      "debt",
			"owner":          owner,
			"label":          sh.Label,
			"allow_edit":     sh.AllowEdit,
			"expires_at":     sh.ExpiresAt,
			"last_edited_by": sh.LastEditedBy,
			"last_edited_at": sh.LastEditedAt,
			"debt": map[string]any{
				"id":          d.ID,
				"person_name": d.PersonName,
				"direction":   d.Direction, // owner's perspective: lent = guest owes owner, owed = owner owes guest
				"amount":      d.Amount,
				"currency":    d.Currency,
				"reason":      d.Reason,
				"happened_on": d.HappenedOn,
				"settled":     d.Settled,
				"settled_at":  d.SettledAt,
			},
		})
	case http.MethodPut:
		if !sh.AllowEdit {
			writeErr(w, http.StatusForbidden, "this share link is view-only")
			return
		}
		if sh.ItemType == "note" {
			cur, err := srv.store.getNote(sh.ItemID)
			if err != nil {
				writeErr(w, http.StatusNotFound, "note not found")
				return
			}
			var body struct {
				Editor string  `json:"editor"`
				Title  *string `json:"title"`
				Body   *string `json:"body"`
				Tags   *string `json:"tags"`
			}
			if err := decodeBody(w, r, &body); err != nil {
				writeErr(w, http.StatusBadRequest, "invalid json")
				return
			}
			if body.Title != nil {
				cur.Title = strings.TrimSpace(*body.Title)
			}
			if body.Body != nil {
				cur.Body = *body.Body
			}
			if body.Tags != nil {
				cur.Tags = strings.TrimSpace(*body.Tags)
			}
			updated, err := srv.store.updateNote(cur.ID, cur)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			editor := cleanGuestName(body.Editor)
			if editor == "" {
				editor = "Guest"
			}
			srv.store.touchItemShareEdited(sh.ID, editor)
			lbl := updated.Title
			if lbl == "" {
				lbl = "Shared note"
			}
			srv.sendPushAsync("✏️ Shared note edited", fmt.Sprintf("%s updated \"%s\"", editor, lbl), "/?tab=notes")
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": updated, "last_edited_by": editor, "last_edited_at": nowISO()})
			return
		}
		cur, err := srv.store.getDebt(sh.ItemID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "IOU not found")
			return
		}
		var body struct {
			Editor     string   `json:"editor"`
			Amount     *float64 `json:"amount"`
			Currency   *string  `json:"currency"`
			Reason     *string  `json:"reason"`
			HappenedOn *string  `json:"happened_on"`
			Settled    *bool    `json:"settled"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		// Keep direction immutable by guests so sign of the IOU cannot be flipped accidentally.
		if body.Amount != nil && *body.Amount >= 0 {
			cur.Amount = *body.Amount
		}
		if body.Currency != nil && strings.TrimSpace(*body.Currency) != "" {
			cur.Currency = strings.ToUpper(strings.TrimSpace(*body.Currency))
		}
		if body.Reason != nil {
			cur.Reason = strings.TrimSpace(*body.Reason)
		}
		if body.HappenedOn != nil && strings.TrimSpace(*body.HappenedOn) != "" {
			cur.HappenedOn = strings.TrimSpace(*body.HappenedOn)
		}
		if body.Settled != nil {
			cur.Settled = *body.Settled
		}
		updated, err := srv.store.updateDebt(cur.ID, cur)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		editor := cleanGuestName(body.Editor)
		if editor == "" {
			editor = "Guest"
		}
		srv.store.touchItemShareEdited(sh.ID, editor)
		srv.sendPushAsync("✏️ Shared IOU edited", fmt.Sprintf("%s updated %s %.0f", editor, updated.Currency, updated.Amount), "/?tab=debts")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "debt": updated, "last_edited_by": editor, "last_edited_at": nowISO()})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
