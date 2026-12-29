package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type TaskShare struct {
	ID           int64  `json:"id"`
	TaskID       int64  `json:"task_id"`
	Label        string `json:"label"`
	AllowEdit    bool   `json:"allow_edit"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Revoked      bool   `json:"revoked"`
	LastEditedBy string `json:"last_edited_by,omitempty"`
	LastEditedAt string `json:"last_edited_at,omitempty"`
	CreatedAt    string `json:"created_at"`
}

func (s *Store) listTaskShares(taskID int64) ([]TaskShare, error) {
	rows, err := s.db.Query(
		`SELECT id, task_id, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at FROM task_shares WHERE task_id = ? ORDER BY id DESC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskShare{}
	for rows.Next() {
		var sh TaskShare
		var allowEdit, rev int
		if err := rows.Scan(&sh.ID, &sh.TaskID, &sh.Label, &allowEdit, &sh.ExpiresAt, &rev, &sh.LastEditedBy, &sh.LastEditedAt, &sh.CreatedAt); err != nil {
			return nil, err
		}
		sh.AllowEdit = allowEdit != 0
		sh.Revoked = rev != 0
		out = append(out, sh)
	}
	return out, rows.Err()
}

func (s *Store) createTaskShare(taskID int64, label string, allowEdit bool, expiresHours int) (TaskShare, string, error) {
	if _, err := s.getTask(taskID); err != nil {
		return TaskShare{}, "", err
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return TaskShare{}, "", err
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
		`INSERT INTO task_shares (task_id, token_hash, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at) VALUES (?, ?, ?, ?, ?, 0, '', '', ?)`,
		taskID, hash, label, boolInt(allowEdit), exp, now,
	)
	if err != nil {
		return TaskShare{}, "", err
	}
	id, _ := res.LastInsertId()
	return TaskShare{ID: id, TaskID: taskID, Label: label, AllowEdit: allowEdit, ExpiresAt: exp, CreatedAt: now}, raw, nil
}

func (s *Store) revokeTaskShare(id int64) error {
	res, err := s.db.Exec(`UPDATE task_shares SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) lookupActiveTaskShare(rawToken string) (TaskShare, Task, error) {
	hash := hashAPIToken(strings.TrimSpace(rawToken))
	var sh TaskShare
	var allowEdit, rev int
	err := s.db.QueryRow(
		`SELECT id, task_id, label, allow_edit, expires_at, revoked, last_edited_by, last_edited_at, created_at FROM task_shares WHERE token_hash = ?`,
		hash,
	).Scan(&sh.ID, &sh.TaskID, &sh.Label, &allowEdit, &sh.ExpiresAt, &rev, &sh.LastEditedBy, &sh.LastEditedAt, &sh.CreatedAt)
	if err != nil {
		return sh, Task{}, err
	}
	sh.AllowEdit = allowEdit != 0
	sh.Revoked = rev != 0
	if sh.Revoked {
		return sh, Task{}, errors.New("revoked")
	}
	if sh.ExpiresAt != "" {
		if exp, err := time.Parse(time.RFC3339, sh.ExpiresAt); err == nil && time.Now().After(exp) {
			return sh, Task{}, errors.New("expired")
		}
	}
	t, err := s.getTask(sh.TaskID)
	if err != nil {
		return sh, Task{}, err
	}
	return sh, t, nil
}

func (s *Store) touchTaskShareEdited(id int64, editor string) {
	ed := cleanGuestName(editor)
	if ed == "" {
		ed = "Guest"
	}
	_, _ = s.db.Exec(`UPDATE task_shares SET last_edited_by = ?, last_edited_at = ? WHERE id = ?`, ed, nowISO(), id)
}

func escapeICS(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, ";", "\\;")
	s = strings.ReplaceAll(s, ",", "\\,")
	s = strings.ReplaceAll(s, "\r\n", "\\n")
	s = strings.ReplaceAll(s, "\n", "\\n")
	return s
}

func formatTaskICS(t Task) string {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Sudut//Tasks//EN\r\nBEGIN:VEVENT\r\n")
	b.WriteString(fmt.Sprintf("UID:sudut-task-%d@sudut\r\n", t.ID))
	b.WriteString(fmt.Sprintf("DTSTAMP:%s\r\n", time.Now().UTC().Format("20060102T150405Z")))
	if t.DueDate != "" {
		dClean := strings.ReplaceAll(t.DueDate, "-", "")
		if t.DueTime != "" {
			tClean := strings.ReplaceAll(t.DueTime, ":", "") + "00"
			b.WriteString(fmt.Sprintf("DTSTART:%sT%s\r\n", dClean, tClean))
			if parsed, err := time.ParseInLocation("2006-01-02 15:04", t.DueDate+" "+t.DueTime, time.Local); err == nil {
				b.WriteString(fmt.Sprintf("DTEND:%s\r\n", parsed.Add(30*time.Minute).Format("20060102T150405")))
			}
		} else {
			b.WriteString(fmt.Sprintf("DTSTART;VALUE=DATE:%s\r\n", dClean))
		}
	} else {
		b.WriteString(fmt.Sprintf("DTSTART;VALUE=DATE:%s\r\n", time.Now().Format("20060102")))
	}
	b.WriteString("SUMMARY:" + escapeICS(t.Title) + "\r\n")
	if strings.TrimSpace(t.Notes) != "" {
		b.WriteString("DESCRIPTION:" + escapeICS(t.Notes) + "\r\n")
	}
	if t.Done {
		b.WriteString("STATUS:COMPLETED\r\n")
	}
	b.WriteString("END:VEVENT\r\nEND:VCALENDAR\r\n")
	return b.String()
}

func (srv *Server) handleTaskShares(w http.ResponseWriter, r *http.Request, taskID int64) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listTaskShares(taskID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			Label        string `json:"label"`
			AllowEdit    bool   `json:"allow_edit"`
			ExpiresHours int    `json:"expires_hours"`
		}
		_ = decodeBody(w, r, &body)
		sh, raw, err := srv.store.createTaskShare(taskID, body.Label, body.AllowEdit, body.ExpiresHours)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "task not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		urlPath := "/r/t/" + raw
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

func (srv *Server) handleTaskShareRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/task-shares/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if err := srv.store.revokeTaskShare(id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handlePublicTaskPage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/t/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, _, err := srv.store.lookupActiveTaskShare(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Task unavailable</title><body style="font-family:system-ui;background:#080b12;color:#edf2f7;display:grid;place-items:center;min-height:100vh;margin:0"><div style="text-align:center;padding:24px"><h2>Link expired or revoked</h2><p style="color:#94a3b8">Ask the sender for a fresh link.</p></div></body>`))
		return
	}
	data, err := webFS.ReadFile("web/share_task.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (srv *Server) handlePublicTaskAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/public/chat/t/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) < 1 || parts[0] == "" {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	sh, task, err := srv.store.lookupActiveTaskShare(parts[0])
	if err != nil {
		writeErr(w, http.StatusNotFound, "task link expired or revoked")
		return
	}
	if len(parts) == 2 && parts[1] == "ics" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%d.ics"`, task.ID))
		_, _ = w.Write([]byte(formatTaskICS(task)))
		return
	}
	if r.Method == http.MethodPut {
		if !sh.AllowEdit {
			writeErr(w, http.StatusForbidden, "this share link is view-only")
			return
		}
		var body struct {
			Editor  string  `json:"editor"`
			Title   *string `json:"title"`
			Notes   *string `json:"notes"`
			DueDate *string `json:"due_date"`
			DueTime *string `json:"due_time"`
			Done    *bool   `json:"done"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if body.Title != nil && strings.TrimSpace(*body.Title) != "" {
			task.Title = strings.TrimSpace(*body.Title)
		}
		if body.Notes != nil {
			task.Notes = *body.Notes
		}
		if body.DueDate != nil {
			task.DueDate = strings.TrimSpace(*body.DueDate)
		}
		if body.DueTime != nil {
			task.DueTime = normalizeDueTime(*body.DueTime)
		}
		if body.Done != nil {
			task.Done = *body.Done
		}
		updated, _, err := srv.store.updateTask(task.ID, task)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		editor := cleanGuestName(body.Editor)
		if editor == "" {
			editor = "Guest"
		}
		srv.store.touchTaskShareEdited(sh.ID, editor)
		srv.sendPushAsync("✏️ Shared task edited", fmt.Sprintf("%s updated \"%s\"", editor, updated.Title), "/?tab=tasks")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": updated, "last_edited_by": editor, "last_edited_at": nowISO()})
		return
	}
	owner, _ := srv.store.getSetting("owner")
	writeJSON(w, http.StatusOK, map[string]any{
		"owner":          owner,
		"label":          sh.Label,
		"allow_edit":     sh.AllowEdit,
		"expires_at":     sh.ExpiresAt,
		"last_edited_by": sh.LastEditedBy,
		"last_edited_at": sh.LastEditedAt,
		"task": map[string]any{
			"id":         task.ID,
			"title":      task.Title,
			"notes":      task.Notes,
			"due_date":   task.DueDate,
			"due_time":   task.DueTime,
			"priority":   task.Priority,
			"recurrence": task.Recurrence,
			"done":       task.Done,
		},
	})
}
