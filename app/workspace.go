package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Clip struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Handle     string `json:"handle,omitempty"`
	Content    string `json:"content"`
	Kind       string `json:"kind"` // text, link, cmd, code, secret
	Tags       string `json:"tags"`
	Pinned     bool   `json:"pinned"`
	IsSecret   bool   `json:"is_secret"`
	CreatedBy  string `json:"created_by,omitempty"`
	CopyCount  int    `json:"copy_count"`
	LastCopied string `json:"last_copied"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type Note struct {
	ID        int64  `json:"id"`
	NoteDate  string `json:"note_date"` // YYYY-MM-DD
	Title     string `json:"title"`
	Body      string `json:"body"`
	Tags      string `json:"tags"`
	Mood      string `json:"mood"`   // great, good, okay, meh, rough
	Energy    int    `json:"energy"` // 0..5
	Pinned    bool   `json:"pinned"`
	CreatedBy string `json:"created_by,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type Task struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Notes      string `json:"notes"`
	DueDate    string `json:"due_date"`
	DueTime    string `json:"due_time"`
	Priority   string `json:"priority"`   // low, normal, high
	Recurrence string `json:"recurrence"` // none, daily, weekly, monthly
	PersonID   *int64 `json:"person_id"`
	PersonName string `json:"person_name,omitempty"`
	Done       bool   `json:"done"`
	DoneAt     string `json:"done_at"`
	CreatedBy  string `json:"created_by,omitempty"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type Habit struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Icon      string   `json:"icon"`
	Color     string   `json:"color"`
	Archived  bool     `json:"archived"`
	SortOrder int      `json:"sort_order"`
	CreatedAt string   `json:"created_at"`
	DoneToday bool     `json:"done_today"`
	Streak    int      `json:"streak"`
	Recent    []string `json:"recent"` // dates checked in the last 14 days
}

type FileItem struct {
	ID         int64  `json:"id"`
	OrigName   string `json:"orig_name"`
	StoredName string `json:"-"`
	MimeType   string `json:"mime_type"`
	SizeBytes  int64  `json:"size_bytes"`
	EntityType string `json:"entity_type"` // inbox, person, note, clip, chat
	EntityID   int64  `json:"entity_id"`
	Folder     string `json:"folder"`
	Notes      string `json:"notes"`
	CreatedAt  string `json:"created_at"`
}

// Clips

func detectClipKind(content string, isSecret bool) string {
	if isSecret {
		return "secret"
	}
	t := strings.TrimSpace(content)
	if (strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") || strings.HasPrefix(t, "smb://")) && !strings.Contains(t, "\n") {
		return "link"
	}
	if strings.Contains(t, "\n") {
		return "code"
	}
	for _, pref := range []string{"ssh ", "sudo ", "git ", "docker ", "curl ", "rsync ", "rclone ", "systemctl ", "uci ", "opkg "} {
		if strings.HasPrefix(t, pref) {
			return "cmd"
		}
	}
	return "text"
}

func (s *Store) listClips(query, kind string, limit int) ([]Clip, error) {
	if limit <= 0 || limit > 500 {
		limit = 300
	}
	var clauses []string
	var args []any
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(title LIKE ? OR content LIKE ? OR tags LIKE ?)")
		args = append(args, like, like, like)
	}
	if k := strings.ToLower(strings.TrimSpace(kind)); k != "" && k != "all" {
		if k == "secret" {
			clauses = append(clauses, "(is_secret = 1 OR kind = 'secret')")
		} else {
			clauses = append(clauses, "kind = ?")
			args = append(args, k)
		}
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT id, title, handle, content, kind, tags, pinned, is_secret, created_by, copy_count, last_copied, created_at, updated_at
		FROM clips %s
		ORDER BY pinned DESC, updated_at DESC, id DESC
		LIMIT ?`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Clip{}
	for rows.Next() {
		var c Clip
		var pinned, secret int
		if err := rows.Scan(&c.ID, &c.Title, &c.Handle, &c.Content, &c.Kind, &c.Tags, &pinned, &secret, &c.CreatedBy, &c.CopyCount, &c.LastCopied, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Pinned = pinned != 0
		c.IsSecret = secret != 0
		if c.IsSecret || c.Kind == "secret" {
			c.Content = decryptSecretIfEncrypted(c.Content)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) createClip(c Clip) (Clip, error) {
	now := nowISO()
	if c.Kind == "secret" {
		c.IsSecret = true
	}
	if c.Kind == "" {
		c.Kind = detectClipKind(c.Content, c.IsSecret)
	}
	c.Handle = normalizeSecretHandle(c.Handle)
	storedContent := c.Content
	if c.IsSecret || c.Kind == "secret" {
		enc, err := encryptSecretIfConfigured(c.Content)
		if err != nil {
			return c, err
		}
		storedContent = enc
	}
	res, err := s.db.Exec(
		`INSERT INTO clips (title, handle, content, kind, tags, pinned, is_secret, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(c.Title), c.Handle, storedContent, c.Kind, strings.TrimSpace(c.Tags), boolInt(c.Pinned), boolInt(c.IsSecret), strings.TrimSpace(c.CreatedBy), now, now,
	)
	if err != nil {
		return c, err
	}
	c.ID, _ = res.LastInsertId()
	c.CreatedAt = now
	c.UpdatedAt = now
	return c, nil
}

func (s *Store) updateClip(id int64, c Clip) (Clip, error) {
	now := nowISO()
	if c.Kind == "secret" {
		c.IsSecret = true
	}
	if c.Kind == "" {
		c.Kind = detectClipKind(c.Content, c.IsSecret)
	}
	c.Handle = normalizeSecretHandle(c.Handle)
	storedContent := c.Content
	if c.IsSecret || c.Kind == "secret" {
		enc, err := encryptSecretIfConfigured(c.Content)
		if err != nil {
			return c, err
		}
		storedContent = enc
	}
	res, err := s.db.Exec(
		`UPDATE clips SET title=?, handle=?, content=?, kind=?, tags=?, pinned=?, is_secret=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(c.Title), c.Handle, storedContent, c.Kind, strings.TrimSpace(c.Tags), boolInt(c.Pinned), boolInt(c.IsSecret), now, id,
	)
	if err != nil {
		return c, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return c, sql.ErrNoRows
	}
	c.ID = id
	c.UpdatedAt = now
	return c, nil
}

func (s *Store) markClipCopied(id int64) error {
	_, err := s.db.Exec(
		`UPDATE clips SET copy_count = copy_count + 1, last_copied = ? WHERE id = ?`,
		nowISO(), id,
	)
	return err
}

func (s *Store) deleteClip(id int64) error {
	_, err := s.db.Exec(`DELETE FROM clips WHERE id = ?`, id)
	return err
}

// Notes / Journal

func (s *Store) getNote(id int64) (Note, error) {
	var n Note
	var pinned int
	err := s.db.QueryRow(`
		SELECT id, note_date, title, body, tags, mood, energy, pinned, created_by, created_at, updated_at
		FROM notes WHERE id = ?`, id).
		Scan(&n.ID, &n.NoteDate, &n.Title, &n.Body, &n.Tags, &n.Mood, &n.Energy, &pinned, &n.CreatedBy, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return n, err
	}
	n.Pinned = pinned != 0
	return n, nil
}

func (s *Store) listNotes(query, date, mood string, limit int) ([]Note, error) {
	return s.listNotesFiltered(query, date, mood, "", limit)
}

func (s *Store) listNotesFiltered(query, date, mood, author string, limit int) ([]Note, error) {
	if limit <= 0 || limit > 500 {
		limit = 300
	}
	var clauses []string
	var args []any
	if d := strings.TrimSpace(date); d != "" {
		clauses = append(clauses, "note_date = ?")
		args = append(args, d)
	}
	if m := strings.TrimSpace(mood); m != "" && m != "all" {
		clauses = append(clauses, "mood = ?")
		args = append(args, m)
	}
	switch strings.ToLower(strings.TrimSpace(author)) {
	case "human":
		clauses = append(clauses, "COALESCE(created_by, '') = ''")
	case "bot", "ai":
		clauses = append(clauses, "COALESCE(created_by, '') != ''")
	case "pinned":
		clauses = append(clauses, "pinned = 1")
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(title LIKE ? OR body LIKE ? OR tags LIKE ?)")
		args = append(args, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT id, note_date, title, body, tags, mood, energy, pinned, created_by, created_at, updated_at
		FROM notes %s
		ORDER BY pinned DESC, note_date DESC, updated_at DESC, id DESC
		LIMIT ?`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Note{}
	for rows.Next() {
		var n Note
		var pinned int
		if err := rows.Scan(&n.ID, &n.NoteDate, &n.Title, &n.Body, &n.Tags, &n.Mood, &n.Energy, &pinned, &n.CreatedBy, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		n.Pinned = pinned != 0
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) createNote(n Note) (Note, error) {
	now := nowISO()
	if strings.TrimSpace(n.NoteDate) == "" {
		n.NoteDate = todayStr()
	}
	if n.Energy < 0 || n.Energy > 5 {
		n.Energy = 0
	}
	res, err := s.db.Exec(
		`INSERT INTO notes (note_date, title, body, tags, mood, energy, pinned, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(n.NoteDate), strings.TrimSpace(n.Title), n.Body, strings.TrimSpace(n.Tags), strings.TrimSpace(n.Mood), n.Energy, boolInt(n.Pinned), strings.TrimSpace(n.CreatedBy), now, now,
	)
	if err != nil {
		return n, err
	}
	n.ID, _ = res.LastInsertId()
	n.CreatedAt = now
	n.UpdatedAt = now
	return n, nil
}

func (s *Store) updateNote(id int64, n Note) (Note, error) {
	now := nowISO()
	if strings.TrimSpace(n.NoteDate) == "" {
		n.NoteDate = todayStr()
	}
	if n.Energy < 0 || n.Energy > 5 {
		n.Energy = 0
	}
	res, err := s.db.Exec(
		`UPDATE notes SET note_date=?, title=?, body=?, tags=?, mood=?, energy=?, pinned=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(n.NoteDate), strings.TrimSpace(n.Title), n.Body, strings.TrimSpace(n.Tags), strings.TrimSpace(n.Mood), n.Energy, boolInt(n.Pinned), now, id,
	)
	if err != nil {
		return n, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return n, sql.ErrNoRows
	}
	n.ID = id
	n.UpdatedAt = now
	return n, nil
}

func (s *Store) deleteNote(id int64) error {
	_, err := s.db.Exec(`DELETE FROM notes WHERE id = ?`, id)
	return err
}

func (s *Store) noteBacklinks(id int64) ([]Note, error) {
	cur, err := s.getNote(id)
	if err != nil {
		return nil, err
	}
	var conds []string
	var args []any
	conds = append(conds, "body LIKE ?")
	args = append(args, fmt.Sprintf("%%[[note:%d]]%%", id))
	if t := strings.TrimSpace(cur.Title); t != "" {
		conds = append(conds, "LOWER(body) LIKE ?")
		args = append(args, "%[["+strings.ToLower(t)+"]]%")
		conds = append(conds, "LOWER(body) LIKE ?")
		args = append(args, "%[[note:"+strings.ToLower(t)+"]]%")
	}
	sqlStr := fmt.Sprintf(
		`SELECT id, note_date, title, '', tags, mood, energy, pinned, created_by, created_at, updated_at FROM notes WHERE id != ? AND (%s) ORDER BY note_date DESC LIMIT 20`,
		strings.Join(conds, " OR "),
	)
	fullArgs := append([]any{id}, args...)
	rows, err := s.db.Query(sqlStr, fullArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Note{}
	for rows.Next() {
		var n Note
		var pinned int
		if err := rows.Scan(&n.ID, &n.NoteDate, &n.Title, &n.Body, &n.Tags, &n.Mood, &n.Energy, &pinned, &n.CreatedBy, &n.CreatedAt, &n.UpdatedAt); err != nil {
			return nil, err
		}
		n.Pinned = pinned != 0
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) journalStreak() int {
	rows, err := s.db.Query(`SELECT DISTINCT note_date FROM notes ORDER BY note_date DESC LIMIT 365`)
	if err != nil {
		return 0
	}
	defer rows.Close()
	dates := map[string]bool{}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err == nil {
			dates[d] = true
		}
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	streak := 0
	start := today
	if !dates[start.Format("2006-01-02")] {
		start = today.AddDate(0, 0, -1)
	}
	for i := 0; i < 365; i++ {
		if dates[start.AddDate(0, 0, -i).Format("2006-01-02")] {
			streak++
		} else {
			break
		}
	}
	return streak
}

// Tasks (with optional recurrence)

func nextRecurrenceDate(dueDate, rec string) string {
	base := time.Now()
	if dueDate != "" {
		if t, err := time.Parse("2006-01-02", dueDate); err == nil {
			base = t
		}
	}
	switch rec {
	case "daily":
		return base.AddDate(0, 0, 1).Format("2006-01-02")
	case "weekly":
		return base.AddDate(0, 0, 7).Format("2006-01-02")
	case "monthly":
		return base.AddDate(0, 1, 0).Format("2006-01-02")
	default:
		return ""
	}
}

func normalizeDueTime(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 {
		return ""
	}
	hh, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	mm, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", hh, mm)
}

func (s *Store) getTask(id int64) (Task, error) {
	var t Task
	var done int
	var pid sql.NullInt64
	err := s.db.QueryRow(`
		SELECT t.id, t.title, t.notes, t.due_date, t.due_time, t.priority, t.recurrence, t.person_id, COALESCE(p.name, ''), t.done, t.done_at, t.created_by, t.created_at, t.updated_at
		FROM tasks t
		LEFT JOIN people p ON p.id = t.person_id
		WHERE t.id = ?`, id).
		Scan(&t.ID, &t.Title, &t.Notes, &t.DueDate, &t.DueTime, &t.Priority, &t.Recurrence, &pid, &t.PersonName, &done, &t.DoneAt, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return t, err
	}
	if pid.Valid {
		v := pid.Int64
		t.PersonID = &v
	}
	t.Done = done != 0
	return t, nil
}

func (s *Store) listTasks(filter, query string, personID int64) ([]Task, error) {
	var clauses []string
	var args []any
	switch strings.ToLower(strings.TrimSpace(filter)) {
	case "open", "":
		clauses = append(clauses, "t.done = 0")
	case "done":
		clauses = append(clauses, "t.done = 1")
	case "due":
		clauses = append(clauses, "t.done = 0 AND t.due_date != ''")
	case "all":
	}
	if personID > 0 {
		clauses = append(clauses, "t.person_id = ?")
		args = append(args, personID)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(t.title LIKE ? OR t.notes LIKE ?)")
		args = append(args, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT t.id, t.title, t.notes, t.due_date, t.due_time, t.priority, t.recurrence, t.person_id, COALESCE(p.name, ''), t.done, t.done_at, t.created_by, t.created_at, t.updated_at
		FROM tasks t
		LEFT JOIN people p ON p.id = t.person_id
		%s
		ORDER BY t.done ASC,
		         CASE WHEN t.due_date = '' THEN 1 ELSE 0 END ASC,
		         t.due_date ASC,
		         CASE WHEN t.due_time = '' THEN 1 ELSE 0 END ASC,
		         t.due_time ASC,
		         CASE t.priority WHEN 'high' THEN 0 WHEN 'normal' THEN 1 ELSE 2 END ASC,
		         t.id DESC`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Task{}
	for rows.Next() {
		var t Task
		var done int
		var pid sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Title, &t.Notes, &t.DueDate, &t.DueTime, &t.Priority, &t.Recurrence, &pid, &t.PersonName, &done, &t.DoneAt, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		if pid.Valid {
			v := pid.Int64
			t.PersonID = &v
		}
		t.Done = done != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) createTask(t Task) (Task, error) {
	now := nowISO()
	if strings.TrimSpace(t.Priority) == "" {
		t.Priority = "normal"
	}
	if strings.TrimSpace(t.Recurrence) == "" {
		t.Recurrence = "none"
	}
	t.DueTime = normalizeDueTime(t.DueTime)
	doneAt := ""
	if t.Done {
		doneAt = now
	}
	res, err := s.db.Exec(
		`INSERT INTO tasks (title, notes, due_date, due_time, priority, recurrence, person_id, done, done_at, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		strings.TrimSpace(t.Title), t.Notes, strings.TrimSpace(t.DueDate), t.DueTime, strings.TrimSpace(t.Priority),
		strings.TrimSpace(t.Recurrence), t.PersonID, boolInt(t.Done), doneAt, strings.TrimSpace(t.CreatedBy), now, now,
	)
	if err != nil {
		return t, err
	}
	t.ID, _ = res.LastInsertId()
	t.DoneAt = doneAt
	t.CreatedAt = now
	t.UpdatedAt = now
	return t, nil
}

func (s *Store) updateTask(id int64, t Task) (Task, *Task, error) {
	var prevDone int
	var prevRec string
	if err := s.db.QueryRow(`SELECT done, recurrence FROM tasks WHERE id=?`, id).Scan(&prevDone, &prevRec); err != nil {
		return t, nil, err
	}
	now := nowISO()
	if strings.TrimSpace(t.Priority) == "" {
		t.Priority = "normal"
	}
	if strings.TrimSpace(t.Recurrence) == "" {
		t.Recurrence = prevRec
		if t.Recurrence == "" {
			t.Recurrence = "none"
		}
	}
	t.DueTime = normalizeDueTime(t.DueTime)
	doneAt := ""
	if t.Done {
		doneAt = now
	}
	if _, err := s.db.Exec(
		`UPDATE tasks SET title=?, notes=?, due_date=?, due_time=?, priority=?, recurrence=?, person_id=?, done=?, done_at=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(t.Title), t.Notes, strings.TrimSpace(t.DueDate), t.DueTime, strings.TrimSpace(t.Priority),
		strings.TrimSpace(t.Recurrence), t.PersonID, boolInt(t.Done), doneAt, now, id,
	); err != nil {
		return t, nil, err
	}
	t.ID = id
	t.DoneAt = doneAt
	t.UpdatedAt = now

	// Auto-spawn next occurrence when completing a recurring task
	var spawned *Task
	if prevDone == 0 && t.Done && t.Recurrence != "none" {
		nextDue := nextRecurrenceDate(t.DueDate, t.Recurrence)
		if nextDue != "" {
			nt, err := s.createTask(Task{
				Title:      t.Title,
				Notes:      t.Notes,
				DueDate:    nextDue,
				DueTime:    t.DueTime,
				Priority:   t.Priority,
				Recurrence: t.Recurrence,
				PersonID:   t.PersonID,
			})
			if err == nil {
				spawned = &nt
			}
		}
	}
	return t, spawned, nil
}

func (s *Store) deleteTask(id int64) error {
	_, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	return err
}

// Habits

func (s *Store) listHabits(includeArchived bool) ([]Habit, error) {
	where := "WHERE archived = 0"
	if includeArchived {
		where = ""
	}
	rows, err := s.db.Query(fmt.Sprintf(
		`SELECT id, name, icon, color, archived, sort_order, created_at FROM habits %s ORDER BY sort_order ASC, id ASC`, where,
	))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Habit{}
	for rows.Next() {
		var h Habit
		var arch int
		if err := rows.Scan(&h.ID, &h.Name, &h.Icon, &h.Color, &arch, &h.SortOrder, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.Archived = arch != 0
		h.Recent = []string{}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayS := today.Format("2006-01-02")
	cutoff14 := today.AddDate(0, 0, -13).Format("2006-01-02")

	for i := range out {
		lrows, err := s.db.Query(
			`SELECT log_date FROM habit_logs WHERE habit_id=? ORDER BY log_date DESC LIMIT 120`, out[i].ID,
		)
		if err != nil {
			continue
		}
		doneSet := map[string]bool{}
		for lrows.Next() {
			var ld string
			if err := lrows.Scan(&ld); err == nil {
				doneSet[ld] = true
				if ld >= cutoff14 {
					out[i].Recent = append(out[i].Recent, ld)
				}
			}
		}
		_ = lrows.Close()
		out[i].DoneToday = doneSet[todayS]
		start := today
		if !doneSet[todayS] {
			start = today.AddDate(0, 0, -1)
		}
		for k := 0; k < 120; k++ {
			if doneSet[start.AddDate(0, 0, -k).Format("2006-01-02")] {
				out[i].Streak++
			} else {
				break
			}
		}
	}
	return out, nil
}

func (s *Store) createHabit(h Habit) (Habit, error) {
	now := nowISO()
	if strings.TrimSpace(h.Icon) == "" {
		h.Icon = "●"
	}
	if strings.TrimSpace(h.Color) == "" {
		h.Color = "#58a6ff"
	}
	res, err := s.db.Exec(
		`INSERT INTO habits (name, icon, color, archived, sort_order, created_at) VALUES (?, ?, ?, 0, ?, ?)`,
		strings.TrimSpace(h.Name), strings.TrimSpace(h.Icon), strings.TrimSpace(h.Color), h.SortOrder, now,
	)
	if err != nil {
		return h, err
	}
	h.ID, _ = res.LastInsertId()
	h.CreatedAt = now
	h.Recent = []string{}
	return h, nil
}

func (s *Store) toggleHabit(habitID int64, dateStr string) (bool, error) {
	if strings.TrimSpace(dateStr) == "" {
		dateStr = todayStr()
	}
	var exists int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM habit_logs WHERE habit_id=? AND log_date=?`, habitID, dateStr).Scan(&exists)
	if err != nil {
		return false, err
	}
	if exists > 0 {
		_, err = s.db.Exec(`DELETE FROM habit_logs WHERE habit_id=? AND log_date=?`, habitID, dateStr)
		return false, err
	}
	_, err = s.db.Exec(`INSERT INTO habit_logs (habit_id, log_date, done_at) VALUES (?, ?, ?)`, habitID, dateStr, nowISO())
	return true, err
}

func (s *Store) deleteHabit(id int64) error {
	_, err := s.db.Exec(`DELETE FROM habits WHERE id=?`, id)
	return err
}

// Files

func cleanFolderPath(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	var parts []string
	for _, seg := range strings.Split(s, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		if len(seg) > 48 {
			seg = seg[:48]
		}
		parts = append(parts, seg)
	}
	out := strings.Join(parts, "/")
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func (s *Store) listFiles(entityType string, entityID int64) ([]FileItem, error) {
	var rows *sql.Rows
	var err error
	if entityType != "" && entityID > 0 {
		rows, err = s.db.Query(`
			SELECT id, orig_name, stored_name, mime_type, size_bytes, entity_type, entity_id, folder, notes, created_at
			FROM files WHERE entity_type=? AND entity_id=? ORDER BY id DESC`, entityType, entityID)
	} else if entityType != "" {
		rows, err = s.db.Query(`
			SELECT id, orig_name, stored_name, mime_type, size_bytes, entity_type, entity_id, folder, notes, created_at
			FROM files WHERE entity_type=? ORDER BY id DESC LIMIT 300`, entityType)
	} else {
		rows, err = s.db.Query(`
			SELECT id, orig_name, stored_name, mime_type, size_bytes, entity_type, entity_id, folder, notes, created_at
			FROM files ORDER BY id DESC LIMIT 300`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FileItem{}
	for rows.Next() {
		var f FileItem
		if err := rows.Scan(&f.ID, &f.OrigName, &f.StoredName, &f.MimeType, &f.SizeBytes, &f.EntityType, &f.EntityID, &f.Folder, &f.Notes, &f.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) getFile(id int64) (FileItem, error) {
	var f FileItem
	err := s.db.QueryRow(`
		SELECT id, orig_name, stored_name, mime_type, size_bytes, entity_type, entity_id, folder, notes, created_at
		FROM files WHERE id=?`, id).
		Scan(&f.ID, &f.OrigName, &f.StoredName, &f.MimeType, &f.SizeBytes, &f.EntityType, &f.EntityID, &f.Folder, &f.Notes, &f.CreatedAt)
	return f, err
}

func (s *Store) updateFileMeta(id int64, folder, notes, origName *string) (FileItem, error) {
	cur, err := s.getFile(id)
	if err != nil {
		return cur, err
	}
	newFolder := cur.Folder
	if folder != nil {
		newFolder = cleanFolderPath(*folder)
	}
	newNotes := cur.Notes
	if notes != nil {
		newNotes = strings.TrimSpace(*notes)
		if len(newNotes) > 2000 {
			newNotes = newNotes[:2000]
		}
	}
	newOrig := cur.OrigName
	if origName != nil {
		cleaned := filepath.Base(strings.TrimSpace(*origName))
		if cleaned != "" && cleaned != "." && cleaned != "/" {
			newOrig = cleaned
		}
	}
	if _, err := s.db.Exec(
		`UPDATE files SET folder = ?, notes = ?, orig_name = ? WHERE id = ?`,
		newFolder, newNotes, newOrig, id,
	); err != nil {
		return cur, err
	}
	cur.Folder = newFolder
	cur.Notes = newNotes
	cur.OrigName = newOrig
	return cur, nil
}

func overrideArchiveMime(origName, detected string) string {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(origName))) {
	case ".apk":
		return "application/vnd.android.package-archive"
	case ".aab":
		return "application/octet-stream"
	case ".epub":
		return "application/epub+zip"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".jar":
		return "application/java-archive"
	}
	return detected
}

func (s *Store) addFileRecord(f FileItem) (FileItem, error) {
	if s.storageLimitBytes > 0 && s.usedStorageBytes()+f.SizeBytes > s.storageLimitBytes {
		return f, fmt.Errorf("storage quota exceeded (%d MB limit)", s.storageLimitBytes/(1<<20))
	}
	f.MimeType = overrideArchiveMime(f.OrigName, f.MimeType)
	now := nowISO()
	if f.EntityType == "" {
		f.EntityType = "inbox"
	}
	f.Folder = cleanFolderPath(f.Folder)
	res, err := s.db.Exec(
		`INSERT INTO files (orig_name, stored_name, mime_type, size_bytes, entity_type, entity_id, folder, notes, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		f.OrigName, f.StoredName, f.MimeType, f.SizeBytes, f.EntityType, f.EntityID, f.Folder, strings.TrimSpace(f.Notes), now,
	)
	if err != nil {
		return f, err
	}
	f.ID, _ = res.LastInsertId()
	f.CreatedAt = now
	return f, nil
}

func (s *Store) deleteFile(id int64) error {
	f, err := s.getFile(id)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`UPDATE people SET avatar_file_id = NULL WHERE avatar_file_id = ?`, id)
	_, _ = s.db.Exec(`UPDATE qr_codes SET file_id = NULL WHERE file_id = ?`, id)
	if _, err := s.db.Exec(`DELETE FROM files WHERE id=?`, id); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(s.uploadsDir, filepath.Base(f.StoredName)))
	if cfg := loadS3Config(); cfg != nil {
		_ = cfg.deleteObject(filepath.Base(f.StoredName))
	}
	return nil
}

func (s *Store) stats() (map[string]int, error) {
	out := map[string]int{}
	queries := map[string]string{
		"clips":      `SELECT COUNT(*) FROM clips`,
		"notes":      `SELECT COUNT(*) FROM notes`,
		"people":     `SELECT COUNT(*) FROM people`,
		"tasks_open": `SELECT COUNT(*) FROM tasks WHERE done = 0`,
		"tasks_due":  `SELECT COUNT(*) FROM tasks WHERE done = 0 AND due_date != '' AND due_date <= date('now','localtime')`,
		"files":      `SELECT COUNT(*) FROM files`,
		"debts_open": `SELECT COUNT(*) FROM debts WHERE settled = 0`,
		"gifts_open": `SELECT COUNT(*) FROM gifts WHERE status != 'given'`,
		"money_tx":         `SELECT COUNT(*) FROM money_tx`,
		"qr_active":        `SELECT COUNT(*) FROM qr_codes WHERE used = 0`,
		"subs_active":      `SELECT COUNT(*) FROM subscriptions WHERE active = 1`,
		"bookmarks_unread": `SELECT COUNT(*) FROM bookmarks WHERE read = 0`,
	}
	for k, q := range queries {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	overdue, _ := s.overdueCatchups()
	out["catchup_due"] = len(overdue)
	out["journal_streak"] = s.journalStreak()
	return out, nil
}
