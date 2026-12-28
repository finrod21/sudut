package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

func newTestServer(t *testing.T, pass string) (*Server, http.Handler) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "portal.db")
	store, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	srv := &Server{
		store:     store,
		startedAt: time.Now(),
		envHash:   hash,
		failures:  map[string][]time.Time{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/me", srv.handleMe)
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/auth/logout", srv.handleLogout)
	mux.HandleFunc("/api/auth/password", srv.requireSession(srv.handleChangePassword))
	mux.HandleFunc("/api/overview", srv.requireAuth(srv.handleOverview))
	mux.HandleFunc("/api/limits", srv.requireAuth(srv.handleLimits))
	mux.HandleFunc("/api/limits/five-hour", srv.requireAuth(srv.handleLimitFiveHour))
	mux.HandleFunc("/api/limits/weekly", srv.requireAuth(srv.handleLimitWeekly))
	mux.HandleFunc("/api/clips", srv.requireAuth(srv.handleClips))
	mux.HandleFunc("/api/clips/", srv.requireAuth(srv.handleClipByID))
	mux.HandleFunc("/api/notes", srv.requireAuth(srv.handleNotes))
	mux.HandleFunc("/api/notes/", srv.requireAuth(srv.handleNoteByID))
	mux.HandleFunc("/api/people", srv.requireAuth(srv.handlePeople))
	mux.HandleFunc("/api/people/import-vcard", srv.requireAuth(srv.handlePeopleImportVCard))
	mux.HandleFunc("/api/people/", srv.requireAuth(srv.handlePersonByID))
	mux.HandleFunc("/api/contacts/", srv.requireAuth(srv.handleSimpleDelete("/api/contacts/", store.deletePersonContact)))
	mux.HandleFunc("/api/relationships/", srv.requireAuth(srv.handleSimpleDelete("/api/relationships/", store.deleteRelationship)))
	mux.HandleFunc("/api/interactions/", srv.requireAuth(srv.handleInteractionByID))
	mux.HandleFunc("/api/gifts/", srv.requireAuth(srv.handleGiftByID))
	mux.HandleFunc("/api/debts", srv.requireAuth(srv.handleDebts))
	mux.HandleFunc("/api/debts/", srv.requireAuth(srv.handleDebtByID))
	mux.HandleFunc("/api/money", srv.requireAuth(srv.handleMoney))
	mux.HandleFunc("/api/money/quick", srv.requireAuth(srv.handleMoneyQuick))
	mux.HandleFunc("/api/money/summary", srv.requireAuth(srv.handleMoneySummary))
	mux.HandleFunc("/api/money/export.csv", srv.requireAuth(srv.handleMoneyCSV))
	mux.HandleFunc("/api/money/", srv.requireAuth(srv.handleMoneyByID))
	mux.HandleFunc("/api/tokens", srv.requireSession(srv.handleTokens))
	mux.HandleFunc("/api/tokens/", srv.requireSession(srv.handleTokenByID))
	mux.HandleFunc("/api/qr", srv.requireAuth(srv.handleQRCodes))
	mux.HandleFunc("/api/qr/render", srv.requireAuth(srv.handleQRRender))
	mux.HandleFunc("/api/qr/", srv.requireAuth(srv.handleQRByID))
	mux.HandleFunc("/api/subscriptions", srv.requireAuth(srv.handleSubscriptions))
	mux.HandleFunc("/api/subscriptions/", srv.requireAuth(srv.handleSubscriptionByID))
	mux.HandleFunc("/api/bookmarks", srv.requireAuth(srv.handleBookmarks))
	mux.HandleFunc("/api/bookmarks/fetch-meta", srv.requireAuth(srv.handleBookmarkFetchMeta))
	mux.HandleFunc("/api/bookmarks/", srv.requireAuth(srv.handleBookmarkByID))
	mux.HandleFunc("/api/calendar", srv.requireAuth(srv.handleCalendar))
	mux.HandleFunc("/api/backups/rclone/status", srv.requireSession(srv.handleRcloneStatus))
	mux.HandleFunc("/api/backups/rclone/sync", srv.requireAuth(srv.handleRcloneSync))
	mux.HandleFunc("/api/dates/", srv.requireAuth(srv.handleSimpleDelete("/api/dates/", store.deleteImportantDate)))
	mux.HandleFunc("/api/tasks", srv.requireAuth(srv.handleTasks))
	mux.HandleFunc("/api/tasks/", srv.requireAuth(srv.handleTaskByID))
	mux.HandleFunc("/api/habits", srv.requireAuth(srv.handleHabits))
	mux.HandleFunc("/api/habits/", srv.requireAuth(srv.handleHabitByID))
	mux.HandleFunc("/api/files", srv.requireAuth(srv.handleFiles))
	mux.HandleFunc("/api/files/", srv.requireAuth(srv.handleFileByID))
	mux.HandleFunc("/api/search", srv.requireAuth(srv.handleSearch))
	mux.HandleFunc("/api/settings", srv.requireAuth(srv.handleSettings))
	mux.HandleFunc("/api/health", srv.requireAuth(srv.handleHealth))
	mux.HandleFunc("/api/backups", srv.requireAuth(srv.handleBackups))
	mux.HandleFunc("/api/backups/", srv.requireAuth(srv.handleBackupDownload))
	mux.HandleFunc("/api/export", srv.requireAuth(srv.handleExport))

	return srv, securityHeaders(mux)
}

func doJSON(h http.Handler, method, path string, body any, cookie *http.Cookie) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.RemoteAddr = "100.84.60.10:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func loginCookie(t *testing.T, h http.Handler, pass string) *http.Cookie {
	t.Helper()
	rec := doJSON(h, http.MethodPost, "/api/auth/login", map[string]string{"password": pass}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	return cookies[0]
}

func TestV1ToV2MigrationPreservesData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "portal.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open v1 db: %v", err)
	}
	v1Schema := `
CREATE TABLE sessions (token TEXT PRIMARY KEY, created_at TEXT NOT NULL, expires_at TEXT NOT NULL);
CREATE TABLE clips (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL DEFAULT '', content TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'text', tags TEXT NOT NULL DEFAULT '', pinned INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT, note_date TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', body TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', pinned INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE people (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, relation TEXT NOT NULL DEFAULT 'friend', contact TEXT NOT NULL DEFAULT '', birthday TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', last_talked TEXT NOT NULL DEFAULT '', pinned INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE interactions (id INTEGER PRIMARY KEY AUTOINCREMENT, person_id INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE, kind TEXT NOT NULL DEFAULT 'chat', happened_on TEXT NOT NULL, summary TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT NOT NULL, notes TEXT NOT NULL DEFAULT '', due_date TEXT NOT NULL DEFAULT '', priority TEXT NOT NULL DEFAULT 'normal', person_id INTEGER REFERENCES people(id) ON DELETE SET NULL, done INTEGER NOT NULL DEFAULT 0, done_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
INSERT INTO clips (title, content, kind, created_at, updated_at) VALUES ('Old clip', 'ssh root@stb', 'cmd', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO notes (note_date, title, body, created_at, updated_at) VALUES ('2026-01-01', 'Day 1', 'Hello v1', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO people (name, relation, contact, created_at, updated_at) VALUES ('Budi', 'friend', '+62812', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO interactions (person_id, kind, happened_on, summary, created_at) VALUES (1, 'met', '2026-01-01', 'Coffee', '2026-01-01T00:00:00Z');
INSERT INTO tasks (title, created_at, updated_at) VALUES ('Keep me', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
`
	if _, err := rawDB.Exec(v1Schema); err != nil {
		t.Fatalf("seed v1: %v", err)
	}
	_ = rawDB.Close()

	store, err := openStore(dbPath)
	if err != nil {
		t.Fatalf("migrate v1->v2: %v", err)
	}
	defer store.Close()

	clips, err := store.listClips("", "", 10)
	if err != nil || len(clips) != 1 || clips[0].Title != "Old clip" {
		t.Fatalf("clips lost after migration: err=%v clips=%+v", err, clips)
	}
	notes, err := store.listNotes("", "", "", 10)
	if err != nil || len(notes) != 1 || notes[0].Body != "Hello v1" {
		t.Fatalf("notes lost after migration: err=%v notes=%+v", err, notes)
	}
	people, err := store.listPeople("", "")
	if err != nil || len(people) != 1 || people[0].Name != "Budi" || people[0].AvatarColor == "" {
		t.Fatalf("people lost or not enriched after migration: err=%v people=%+v", err, people)
	}
	tasks, err := store.listTasks("all", "", 0)
	if err != nil || len(tasks) != 1 || tasks[0].Recurrence != "none" {
		t.Fatalf("tasks lost after migration: err=%v tasks=%+v", err, tasks)
	}
	habits, err := store.listHabits(false)
	if err != nil || len(habits) == 0 {
		t.Fatalf("expected starter habits after migration: err=%v len=%d", err, len(habits))
	}
}

func TestAuthRateLimitAndPasswordChange(t *testing.T) {
	_, h := newTestServer(t, "initial-pass")

	for _, p := range []string{"/api/overview", "/api/clips", "/api/people", "/api/debts", "/api/files", "/api/health", "/api/backups", "/api/export"} {
		rec := doJSON(h, http.MethodGet, p, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s expected 401 without auth, got %d", p, rec.Code)
		}
	}

	c1 := loginCookie(t, h, "initial-pass")
	c2 := loginCookie(t, h, "initial-pass")

	// Change password using c1
	rec := doJSON(h, http.MethodPost, "/api/auth/password", map[string]string{
		"current_password": "wrong",
		"new_password":     "new-secret-pw",
	}, c1)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password expected 401, got %d", rec.Code)
	}

	rec = doJSON(h, http.MethodPost, "/api/auth/password", map[string]string{
		"current_password": "initial-pass",
		"new_password":     "new-secret-pw",
	}, c1)
	if rec.Code != http.StatusOK {
		t.Fatalf("password change expected 200, got %d %s", rec.Code, rec.Body.String())
	}

	// c1 stays valid, c2 is revoked
	if doJSON(h, http.MethodGet, "/api/overview", nil, c1).Code != http.StatusOK {
		t.Fatal("current session should stay valid after password change")
	}
	if doJSON(h, http.MethodGet, "/api/overview", nil, c2).Code != http.StatusUnauthorized {
		t.Fatal("other session should be invalidated after password change")
	}

	// Old password fails, new password succeeds
	if doJSON(h, http.MethodPost, "/api/auth/login", map[string]string{"password": "initial-pass"}, nil).Code != http.StatusUnauthorized {
		t.Fatal("old password should fail")
	}
	_ = loginCookie(t, h, "new-secret-pw")

	// Rate limiting after 8 failures from same IP
	for i := 0; i < 8; i++ {
		doJSON(h, http.MethodPost, "/api/auth/login", map[string]string{"password": "bad"}, nil)
	}
	if rec := doJSON(h, http.MethodPost, "/api/auth/login", map[string]string{"password": "new-secret-pw"}, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 rate limit, got %d", rec.Code)
	}
}

func TestPortalV2CRMAndWorkspace(t *testing.T) {
	srv, h := newTestServer(t, "testpass")
	cookie := loginCookie(t, h, "testpass")

	// Clips: auto-detect, secret filter, copy counter
	rec := doJSON(h, http.MethodPost, "/api/clips", map[string]any{
		"title":     "Router key",
		"content":   "super-secret-token",
		"is_secret": true,
		"tags":      "wifi",
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create secret clip: %d %s", rec.Code, rec.Body.String())
	}
	var secretClip Clip
	_ = json.Unmarshal(rec.Body.Bytes(), &secretClip)
	if secretClip.Kind != "secret" || !secretClip.IsSecret {
		t.Fatalf("expected secret clip, got %+v", secretClip)
	}
	if r := doJSON(h, http.MethodPost, fmt.Sprintf("/api/clips/%d/copied", secretClip.ID), nil, cookie); r.Code != http.StatusOK {
		t.Fatalf("mark clip copied: %d", r.Code)
	}
	rec = doJSON(h, http.MethodGet, "/api/clips?kind=secret", nil, cookie)
	var clips []Clip
	_ = json.Unmarshal(rec.Body.Bytes(), &clips)
	if len(clips) != 1 || clips[0].CopyCount != 1 {
		t.Fatalf("expected copy_count=1 secret clip, got %+v", clips)
	}

	// Notes / Journal: mood, energy, streak
	today := todayStr()
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	for _, n := range []map[string]any{
		{"note_date": today, "title": "Today log", "body": "Shipped v2", "mood": "great", "energy": 5},
		{"note_date": yesterday, "title": "Yesterday", "body": "Built CRM", "mood": "good", "energy": 4},
	} {
		if r := doJSON(h, http.MethodPost, "/api/notes", n, cookie); r.Code != http.StatusCreated {
			t.Fatalf("create note: %d %s", r.Code, r.Body.String())
		}
	}
	rec = doJSON(h, http.MethodGet, "/api/notes?mood=great", nil, cookie)
	var greatNotes []Note
	_ = json.Unmarshal(rec.Body.Bytes(), &greatNotes)
	if len(greatNotes) != 1 || greatNotes[0].Energy != 5 {
		t.Fatalf("mood filter failed: %+v", greatNotes)
	}
	if srv.store.journalStreak() != 2 {
		t.Fatalf("expected journal streak 2, got %d", srv.store.journalStreak())
	}

	// People (CRM): create two people, catch-up overdue, sub-resources
	oldDate := time.Now().AddDate(0, 0, -40).Format("2006-01-02")
	in10 := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	bdaySoon := time.Now().AddDate(0, 0, 5).Format("01-02")
	rec = doJSON(h, http.MethodPost, "/api/people", map[string]any{
		"name":             "Ayu",
		"nickname":         "Yu",
		"relation":         "friend",
		"company":          "Studio",
		"birthday":         bdaySoon,
		"last_talked":      oldDate,
		"touch_every_days": 14,
		"likes":            "matcha",
	}, cookie)
	var ayu Person
	_ = json.Unmarshal(rec.Body.Bytes(), &ayu)
	if !ayu.CatchupOverdue {
		t.Fatalf("expected Ayu to be overdue for catch-up: %+v", ayu)
	}

	rec = doJSON(h, http.MethodPost, "/api/people", map[string]any{"name": "Raka", "relation": "family"}, cookie)
	var raka Person
	_ = json.Unmarshal(rec.Body.Bytes(), &raka)

	// Extra contact channel & bidirectional relationship
	if r := doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/contacts", ayu.ID), map[string]any{"label": "telegram", "value": "@ayu"}, cookie); r.Code != http.StatusCreated {
		t.Fatalf("add contact: %d %s", r.Code, r.Body.String())
	}
	if r := doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/relationships", ayu.ID), map[string]any{"related_id": raka.ID, "kind": "sibling"}, cookie); r.Code != http.StatusCreated {
		t.Fatalf("add relationship: %d %s", r.Code, r.Body.String())
	}
	// Check reverse side sees Ayu
	rec = doJSON(h, http.MethodGet, fmt.Sprintf("/api/people/%d/relationships", raka.ID), nil, cookie)
	var rakaRels []Relationship
	_ = json.Unmarshal(rec.Body.Bytes(), &rakaRels)
	if len(rakaRels) != 1 || rakaRels[0].RelatedName != "Ayu" {
		t.Fatalf("expected bidirectional relationship on Raka, got %+v", rakaRels)
	}

	// Interaction updates last_talked
	rec = doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/interactions", ayu.ID), map[string]any{
		"kind": "met", "happened_on": today, "mood": "great", "summary": "Matcha catchup",
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add interaction: %d", rec.Code)
	}
	var it Interaction
	_ = json.Unmarshal(rec.Body.Bytes(), &it)
	if r := doJSON(h, http.MethodPut, fmt.Sprintf("/api/interactions/%d", it.ID), map[string]any{
		"kind": "met", "happened_on": today, "mood": "good", "summary": "Matcha + ramen",
	}, cookie); r.Code != http.StatusOK {
		t.Fatalf("update interaction: %d", r.Code)
	}
	updatedAyu, _ := srv.store.getPerson(ayu.ID)
	if updatedAyu.LastTalked != today || updatedAyu.CatchupOverdue {
		t.Fatalf("expected last_talked=%s and not overdue, got %+v", today, updatedAyu)
	}

	// Gifts
	rec = doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/gifts", ayu.ID), map[string]any{
		"name": "Ceremonial Matcha", "status": "idea", "price": 150000, "currency": "IDR",
	}, cookie)
	var gift Gift
	_ = json.Unmarshal(rec.Body.Bytes(), &gift)
	if r := doJSON(h, http.MethodPut, fmt.Sprintf("/api/gifts/%d", gift.ID), map[string]any{
		"name": "Ceremonial Matcha", "status": "planned", "price": 150000, "currency": "IDR",
	}, cookie); r.Code != http.StatusOK {
		t.Fatalf("update gift: %d", r.Code)
	}

	// Debts & summary
	doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/debts", ayu.ID), map[string]any{"direction": "lent", "amount": 200000, "currency": "IDR", "reason": "Dinner"}, cookie)
	rec = doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/debts", raka.ID), map[string]any{"direction": "owed", "amount": 50000, "currency": "IDR", "reason": "Taxi"}, cookie)
	var owed Debt
	_ = json.Unmarshal(rec.Body.Bytes(), &owed)
	rec = doJSON(h, http.MethodGet, "/api/debts?filter=open", nil, cookie)
	var debtResp struct {
		Debts  []Debt        `json:"debts"`
		Totals []DebtSummary `json:"totals"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &debtResp)
	if len(debtResp.Totals) != 1 || debtResp.Totals[0].Net != 150000 {
		t.Fatalf("expected net IDR 150000, got %+v", debtResp.Totals)
	}
	doJSON(h, http.MethodPut, fmt.Sprintf("/api/debts/%d", owed.ID), map[string]any{"direction": "owed", "amount": 50000, "currency": "IDR", "reason": "Taxi", "settled": true}, cookie)
	totals, _ := srv.store.debtSummary()
	if len(totals) != 1 || totals[0].Net != 200000 {
		t.Fatalf("expected net 200000 after settling owed, got %+v", totals)
	}

	// Important date & upcoming events (birthday + recurring + non-recurring)
	doJSON(h, http.MethodPost, fmt.Sprintf("/api/people/%d/dates", ayu.ID), map[string]any{"label": "Anniversary", "date_value": in10, "recurring": false}, cookie)
	events, err := srv.store.upcomingEvents(30)
	if err != nil || len(events) != 2 {
		t.Fatalf("expected 2 upcoming events, got err=%v events=%+v", err, events)
	}

	// vCard import (folded lines, multi-contact)
	vcf := strings.Join([]string{
		"BEGIN:VCARD",
		"VERSION:3.0",
		"FN:Siti Rahma",
		"TEL;TYPE=CELL:+628111222333",
		"EMAIL:siti@example.com",
		"ORG:Acme Corp",
		"TITLE:Engineer",
		"BDAY:19950615",
		"NOTE:Met at",
		" conference",
		"END:VCARD",
		"BEGIN:VCARD",
		"N:Santoso;Bambang;;;",
		"TEL:+628999",
		"END:VCARD",
	}, "\r\n")
	rec = doJSON(h, http.MethodPost, "/api/people/import-vcard", map[string]string{"vcard": vcf}, cookie)
	var imp map[string]int
	_ = json.Unmarshal(rec.Body.Bytes(), &imp)
	if imp["imported"] != 2 || imp["parsed"] != 2 {
		t.Fatalf("expected 2 imported vcards, got %+v", imp)
	}

	// Recurring task auto-spawn
	rec = doJSON(h, http.MethodPost, "/api/tasks", map[string]any{
		"title": "Water plants", "due_date": today, "recurrence": "weekly", "person_id": ayu.ID,
	}, cookie)
	var task Task
	_ = json.Unmarshal(rec.Body.Bytes(), &task)
	task.Done = true
	rec = doJSON(h, http.MethodPut, fmt.Sprintf("/api/tasks/%d", task.ID), task, cookie)
	var taskRes struct {
		Task    Task  `json:"task"`
		Spawned *Task `json:"spawned"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &taskRes)
	expectedNext := time.Now().AddDate(0, 0, 7).Format("2006-01-02")
	if taskRes.Spawned == nil || taskRes.Spawned.DueDate != expectedNext {
		t.Fatalf("expected spawned task due %s, got %+v", expectedNext, taskRes.Spawned)
	}

	// Habits toggle & streak
	rec = doJSON(h, http.MethodPost, "/api/habits", map[string]any{"name": "Stretch", "icon": "🧘"}, cookie)
	var habit Habit
	_ = json.Unmarshal(rec.Body.Bytes(), &habit)
	doJSON(h, http.MethodPost, fmt.Sprintf("/api/habits/%d/toggle", habit.ID), map[string]string{"date": today}, cookie)
	habits, _ := srv.store.listHabits(false)
	var found *Habit
	for i := range habits {
		if habits[i].ID == habit.ID {
			found = &habits[i]
		}
	}
	if found == nil || !found.DoneToday || found.Streak != 1 || len(found.Recent) != 1 {
		t.Fatalf("habit toggle/streak mismatch: %+v", found)
	}

	// Files: upload, download (nosniff), avatar unlink on delete
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "hello.txt")
	_, _ = fw.Write([]byte("hello portal v2"))
	_ = mw.WriteField("entity_type", "person")
	_ = mw.WriteField("entity_id", fmt.Sprintf("%d", ayu.ID))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	fRec := httptest.NewRecorder()
	h.ServeHTTP(fRec, req)
	if fRec.Code != http.StatusCreated {
		t.Fatalf("upload file: %d %s", fRec.Code, fRec.Body.String())
	}
	var fi FileItem
	_ = json.Unmarshal(fRec.Body.Bytes(), &fi)

	// Attach as avatar, download raw, then delete and verify avatar_file_id cleared
	updatedAyu.AvatarFileID = &fi.ID
	if r := doJSON(h, http.MethodPut, fmt.Sprintf("/api/people/%d", ayu.ID), updatedAyu, cookie); r.Code != http.StatusOK {
		t.Fatalf("attach avatar: %d %s", r.Code, r.Body.String())
	}
	rawRec := doJSON(h, http.MethodGet, fmt.Sprintf("/api/files/%d/raw", fi.ID), nil, cookie)
	if rawRec.Code != http.StatusOK || rawRec.Body.String() != "hello portal v2" || rawRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("raw file download unexpected: %d %q %v", rawRec.Code, rawRec.Body.String(), rawRec.Header())
	}
	storedRec, _ := srv.store.getFile(fi.ID)
	diskPath := filepath.Join(srv.store.uploadsDir, storedRec.StoredName)
	if r := doJSON(h, http.MethodDelete, fmt.Sprintf("/api/files/%d", fi.ID), nil, cookie); r.Code != http.StatusOK {
		t.Fatalf("delete file: %d", r.Code)
	}
	if _, err := os.Stat(diskPath); !os.IsNotExist(err) {
		t.Fatalf("expected disk file removed: %s", diskPath)
	}
	ayuAfter, _ := srv.store.getPerson(ayu.ID)
	if ayuAfter.AvatarFileID != nil {
		t.Fatalf("expected avatar_file_id cleared after file delete, got %v", *ayuAfter.AvatarFileID)
	}

	// Global search hits interactions & gifts too
	rec = doJSON(h, http.MethodGet, "/api/search?q=matcha", nil, cookie)
	var sRes map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &sRes)
	for _, k := range []string{"people", "interactions", "gifts"} {
		if string(sRes[k]) == "[]" || len(sRes[k]) <= 2 {
			t.Fatalf("expected search hits in %s, got %s", k, sRes[k])
		}
	}

	// Backups: create, rotate, reject path traversal
	b1, err := srv.store.createBackup(2)
	if err != nil {
		t.Fatalf("createBackup 1: %v", err)
	}
	_, _ = srv.store.createBackup(2)
	b3, _ := srv.store.createBackup(2)
	list, _ := srv.store.listBackups()
	if len(list) != 2 {
		t.Fatalf("expected backup rotation to keep 2, got %d", len(list))
	}
	if r := doJSON(h, http.MethodGet, "/api/backups/"+b3.Name, nil, cookie); r.Code != http.StatusOK || r.Body.Len() == 0 {
		t.Fatalf("backup download failed: %d len=%d", r.Code, r.Body.Len())
	}
	if r := doJSON(h, http.MethodGet, "/api/backups/..%2Fetc%2Fpasswd", nil, cookie); r.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on traversal attempt, got %d", r.Code)
	}
	_ = b1

	// Health & export
	rec = doJSON(h, http.MethodGet, "/api/health", nil, cookie)
	var health map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	if health["version"] != portalVersion {
		t.Fatalf("health version mismatch: %v", health["version"])
	}
	rec = doJSON(h, http.MethodGet, "/api/export", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("export failed: %d", rec.Code)
	}
	var exp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &exp)
	for _, k := range []string{"clips", "notes", "people", "interactions", "gifts", "debts", "dates", "tasks", "habits", "files", "money", "qr_codes", "subscriptions", "bookmarks"} {
		if _, ok := exp[k]; !ok {
			t.Fatalf("export missing key %s", k)
		}
	}
}

func TestV23SubscriptionsBookmarksCalendarRcloneSysInfo(t *testing.T) {
	_, h := newTestServer(t, "v23pass")
	cookie := loginCookie(t, h, "v23pass")
	today := todayStr()
	ym := time.Now().Format("2006-01")

	// 1. Subscriptions + burn + Pay auto-logs into Money
	rec := doJSON(h, http.MethodPost, "/api/subscriptions", map[string]any{
		"name": "VPS Hosting", "amount": 100000, "currency": "IDR", "cycle": "monthly",
		"next_due": today, "category": "Tech", "account": "Bank", "auto_log_money": true,
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create sub: %d %s", rec.Code, rec.Body.String())
	}
	var sub Subscription
	_ = json.Unmarshal(rec.Body.Bytes(), &sub)

	doJSON(h, http.MethodPost, "/api/subscriptions", map[string]any{
		"name": "Domain", "amount": 120000, "currency": "IDR", "cycle": "yearly",
		"next_due": today, "auto_log_money": false,
	}, cookie)

	rec = doJSON(h, http.MethodGet, "/api/subscriptions", nil, cookie)
	var subResp struct {
		Subscriptions []Subscription `json:"subscriptions"`
		Burn          []BurnTotal    `json:"burn"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &subResp)
	if len(subResp.Burn) != 1 || subResp.Burn[0].Monthly != 110000 {
		t.Fatalf("expected monthly burn 110000, got %+v", subResp.Burn)
	}

	payRec := doJSON(h, http.MethodPost, fmt.Sprintf("/api/subscriptions/%d/pay", sub.ID), nil, cookie)
	if payRec.Code != http.StatusOK {
		t.Fatalf("pay sub: %d %s", payRec.Code, payRec.Body.String())
	}
	var payRes struct {
		Subscription Subscription `json:"subscription"`
		MoneyTx      *MoneyTx     `json:"money_tx"`
	}
	_ = json.Unmarshal(payRec.Body.Bytes(), &payRes)
	if payRes.MoneyTx == nil || payRes.MoneyTx.Amount != 100000 || payRes.Subscription.NextDue == today {
		t.Fatalf("pay should advance date and log MoneyTx: %+v", payRes)
	}

	// 2. Bookmarks + SSRF guard
	rec = doJSON(h, http.MethodPost, "/api/bookmarks", map[string]any{
		"url": "https://example.com/article", "title": "Go Tips", "tags": "go",
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create bookmark: %d", rec.Code)
	}
	for _, bad := range []string{"http://127.0.0.1:8088", "http://192.168.1.1", "http://100.64.0.1:8088"} {
		if _, _, err := fetchPageMeta(bad); err == nil {
			t.Fatalf("SSRF guard failed to block %s", bad)
		}
	}
	sRec := doJSON(h, http.MethodGet, "/api/search?q=Go+Tips", nil, cookie)
	if !strings.Contains(sRec.Body.String(), "example.com/article") {
		t.Fatalf("search missed bookmark: %s", sRec.Body.String())
	}

	// 3. Global Calendar aggregates birthday, bill, task, note
	doJSON(h, http.MethodPost, "/api/people", map[string]any{"name": "Dina", "birthday": today}, cookie)
	doJSON(h, http.MethodPost, "/api/tasks", map[string]any{"title": "Pay rent", "due_date": today}, cookie)
	doJSON(h, http.MethodPost, "/api/notes", map[string]any{"note_date": today, "title": "Cal log", "body": "nice", "mood": "good"}, cookie)
	calRec := doJSON(h, http.MethodGet, "/api/calendar?month="+ym, nil, cookie)
	var calResp struct {
		Events []CalendarItem `json:"events"`
	}
	_ = json.Unmarshal(calRec.Body.Bytes(), &calResp)
	seen := map[string]bool{}
	for _, ev := range calResp.Events {
		seen[ev.Kind] = true
	}
	for _, k := range []string{"birthday", "bill", "task", "note"} {
		if !seen[k] {
			t.Fatalf("calendar missing kind %s in %+v", k, calResp.Events)
		}
	}

	// 4. rclone remote validation & session-only enforcement
	if r := doJSON(h, http.MethodPut, "/api/backups/rclone/status", map[string]any{"remote": "--evil-flag"}, cookie); r.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad rclone remote, got %d", r.Code)
	}
	if r := doJSON(h, http.MethodPut, "/api/backups/rclone/status", map[string]any{"remote": "gdrive-crypt:portal", "sync_uploads": true, "auto_sync": false}, cookie); r.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid rclone remote, got %d %s", r.Code, r.Body.String())
	}

	// 5. Health includes STB system info
	hRec := doJSON(h, http.MethodGet, "/api/health", nil, cookie)
	var health map[string]any
	_ = json.Unmarshal(hRec.Body.Bytes(), &health)
	sys, ok := health["system"].(map[string]any)
	if !ok || sys["arch"] == "" {
		t.Fatalf("expected system info in health, got %+v", health["system"])
	}
	if _, ok := sys["services"].([]any); !ok {
		t.Fatalf("expected services slice in system info, got %+v", sys)
	}
}

func TestQuickExpenseRegexAndDailyAutoDebet(t *testing.T) {
	srv, h := newTestServer(t, "quickpass")
	cookie := loginCookie(t, h, "quickpass")

	// Quick Indonesian expenses
	cases := []struct {
		text string
		amt  float64
		cat  string
	}{
		{"pengeluaran indomart 20ribu", 20000, "Groceries"},
		{"parkir 5000", 5000, "Transport"},
		{"pengeluaran transport 25000", 25000, "Transport"},
		{"jajan kopi 22rb via gopay", 22000, "Food"},
	}
	for _, tc := range cases {
		rec := doJSON(h, http.MethodPost, "/api/money/quick", map[string]string{"text": tc.text}, cookie)
		if rec.Code != http.StatusCreated {
			t.Fatalf("quick %q failed: %d %s", tc.text, rec.Code, rec.Body.String())
		}
		var resp struct {
			Type    string  `json:"type"`
			MoneyTx MoneyTx `json:"money_tx"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Type != "tx" || resp.MoneyTx.Amount != tc.amt || resp.MoneyTx.Category != tc.cat {
			t.Fatalf("quick %q mismatch: got %+v", tc.text, resp)
		}
	}

	// Daily auto-debet via natural text ("pengeluaran harian kopi 15rb")
	rec := doJSON(h, http.MethodPost, "/api/money/quick", map[string]string{"text": "pengeluaran harian kopi 15rb"}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("quick daily auto-debet failed: %d %s", rec.Code, rec.Body.String())
	}
	var adResp struct {
		Type         string       `json:"type"`
		Subscription Subscription `json:"subscription"`
		Debited      int          `json:"debited"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &adResp)
	if adResp.Type != "auto_debet" || adResp.Subscription.Cycle != "daily" || !adResp.Subscription.AutoDebet || adResp.Debited != 1 {
		t.Fatalf("daily auto-debet unexpected: %+v", adResp)
	}
	// Verify next_due moved to tomorrow so calling processAutoDebets again does NOT double-debit
	if extra := srv.store.processAutoDebets(); extra != 0 {
		t.Fatalf("expected 0 extra debits on same day, got %d", extra)
	}

	// Also test backdated 2-day catch-up on daily auto-debet
	twoDaysAgo := time.Now().AddDate(0, 0, -2).Format("2006-01-02")
	_, err := srv.store.createSubscription(Subscription{
		Name: "Backdated", Amount: 10000, Currency: "IDR", Cycle: "daily",
		NextDue: twoDaysAgo, Category: "Transport", Account: "Cash",
		AutoLogMoney: true, AutoDebet: true, Active: true,
	})
	if err != nil {
		t.Fatalf("create backdated sub: %v", err)
	}
	if n := srv.store.processAutoDebets(); n != 3 {
		t.Fatalf("expected 3 catch-up daily debits (-2d, -1d, today), got %d", n)
	}
}

func TestQRSaverAndPNGRender(t *testing.T) {
	srv, h := newTestServer(t, "qrpass")
	cookie := loginCookie(t, h, "qrpass")

	// Unauth rejected
	if r := doJSON(h, http.MethodGet, "/api/qr", nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /api/qr, got %d", r.Code)
	}

	// Create parking ticket QR
	rec := doJSON(h, http.MethodPost, "/api/qr", map[string]any{
		"title":   "Mall Parking B2",
		"kind":    "parking",
		"payload": "PARK-20261220-B2-9941",
		"notes":   "Pillar D4",
		"pinned":  true,
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create qr: %d %s", rec.Code, rec.Body.String())
	}
	var qr QRItem
	_ = json.Unmarshal(rec.Body.Bytes(), &qr)

	// Render saved QR PNG (verify PNG signature & nosniff)
	pngRec := doJSON(h, http.MethodGet, fmt.Sprintf("/api/qr/%d/png?size=300", qr.ID), nil, cookie)
	if pngRec.Code != http.StatusOK || pngRec.Header().Get("Content-Type") != "image/png" || pngRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("qr png unexpected: %d %v", pngRec.Code, pngRec.Header())
	}
	if !bytes.HasPrefix(pngRec.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatal("qr png missing PNG magic bytes")
	}

	// Ad-hoc render endpoint (also works for Clips & VPS)
	adhoc := doJSON(h, http.MethodGet, "/api/qr/render?text=WIFI%3AT%3AWPA%3BS%3AHome%3BP%3Asecret%3B%3B&size=256", nil, cookie)
	if adhoc.Code != http.StatusOK || !bytes.HasPrefix(adhoc.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("qr render unexpected: %d len=%d", adhoc.Code, adhoc.Body.Len())
	}

	// Attach photo and confirm deleting file nulls qr.file_id
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "ticket.jpg")
	_, _ = fw.Write([]byte("fake-jpg-bytes"))
	_ = mw.Close()
	upReq := httptest.NewRequest(http.MethodPost, "/api/files", &buf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.AddCookie(cookie)
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	var fi FileItem
	_ = json.Unmarshal(upRec.Body.Bytes(), &fi)
	qr.FileID = &fi.ID
	if r := doJSON(h, http.MethodPut, fmt.Sprintf("/api/qr/%d", qr.ID), qr, cookie); r.Code != http.StatusOK {
		t.Fatalf("attach ticket photo: %d", r.Code)
	}
	doJSON(h, http.MethodDelete, fmt.Sprintf("/api/files/%d", fi.ID), nil, cookie)
	qrAfter, _ := srv.store.getQRCode(qr.ID)
	if qrAfter.FileID != nil {
		t.Fatalf("expected qr.file_id cleared on file delete, got %v", *qrAfter.FileID)
	}

	// Global search hits QR codes
	sRec := doJSON(h, http.MethodGet, "/api/search?q=9941", nil, cookie)
	if !strings.Contains(sRec.Body.String(), "Mall Parking B2") {
		t.Fatalf("expected search hit for QR, got %s", sRec.Body.String())
	}

	// Mark used -> hidden from active list, visible in used list
	qrAfter.Used = true
	if r := doJSON(h, http.MethodPut, fmt.Sprintf("/api/qr/%d", qr.ID), qrAfter, cookie); r.Code != http.StatusOK {
		t.Fatalf("mark used failed: %d %s", r.Code, r.Body.String())
	}
	actRec := doJSON(h, http.MethodGet, "/api/qr?status=active", nil, cookie)
	var active []QRItem
	_ = json.Unmarshal(actRec.Body.Bytes(), &active)
	if len(active) != 0 {
		t.Fatalf("expected 0 active QRs, got %+v", active)
	}
	usedRec := doJSON(h, http.MethodGet, "/api/qr?status=used", nil, cookie)
	var used []QRItem
	_ = json.Unmarshal(usedRec.Body.Bytes(), &used)
	if len(used) != 1 || used[0].Title != "Mall Parking B2" {
		t.Fatalf("expected 1 used QR, got %+v", used)
	}
}

func TestMoneyAPITokensAndHDDHealth(t *testing.T) {
	_, h := newTestServer(t, "pass123")
	cookie := loginCookie(t, h, "pass123")

	// Set monthly budget & currency
	if r := doJSON(h, http.MethodPut, "/api/settings", map[string]string{"currency": "IDR", "monthly_budget": "1000000"}, cookie); r.Code != http.StatusOK {
		t.Fatalf("settings update: %d", r.Code)
	}

	// Money CRUD + summary + CSV
	ym := time.Now().Format("2006-01")
	today := todayStr()
	if r := doJSON(h, http.MethodPost, "/api/money", map[string]any{
		"tx_date": today, "kind": "income", "amount": 5000000, "currency": "IDR",
		"category": "Salary", "account": "Bank", "note": "Monthly pay",
	}, cookie); r.Code != http.StatusCreated {
		t.Fatalf("create income: %d %s", r.Code, r.Body.String())
	}
	rec := doJSON(h, http.MethodPost, "/api/money", map[string]any{
		"tx_date": today, "kind": "expense", "amount": 250000, "currency": "IDR",
		"category": "Food", "account": "Cash", "note": "Ramen dinner",
	}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create expense: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(h, http.MethodGet, "/api/money/summary?month="+ym, nil, cookie)
	var sum MoneySummary
	_ = json.Unmarshal(rec.Body.Bytes(), &sum)
	if sum.Income != 5000000 || sum.Expense != 250000 || sum.Net != 4750000 || sum.BudgetLeft != 750000 {
		t.Fatalf("money summary mismatch: %+v", sum)
	}
	if len(sum.ByCategory) != 1 || sum.ByCategory[0].Category != "Food" || len(sum.Accounts) != 2 || len(sum.History) != 6 {
		t.Fatalf("money breakdown mismatch: cats=%+v accts=%+v hist=%d", sum.ByCategory, sum.Accounts, len(sum.History))
	}
	csvRec := doJSON(h, http.MethodGet, "/api/money/export.csv?month="+ym, nil, cookie)
	if csvRec.Code != http.StatusOK || !strings.Contains(csvRec.Body.String(), "Ramen dinner") {
		t.Fatalf("money CSV export unexpected: %d %q", csvRec.Code, csvRec.Body.String())
	}

	// API Tokens: create, use on /api/clips & /api/money, forbid session-only endpoints, revoke
	rec = doJSON(h, http.MethodPost, "/api/tokens", map[string]string{"name": "my-vps"}, cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tokResp)
	if !strings.HasPrefix(tokResp.Token, "ptl_") {
		t.Fatalf("expected ptl_ prefix, got %q", tokResp.Token)
	}

	doBearer := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+tokResp.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	if r := doBearer(http.MethodPost, "/api/clips", map[string]any{"title": "From VPS", "content": "ok"}); r.Code != http.StatusCreated {
		t.Fatalf("bearer clip push failed: %d %s", r.Code, r.Body.String())
	}
	if r := doBearer(http.MethodGet, "/api/money/summary", nil); r.Code != http.StatusOK {
		t.Fatalf("bearer money summary failed: %d", r.Code)
	}
	// Session-only routes must reject Bearer tokens
	if r := doBearer(http.MethodPost, "/api/tokens", map[string]string{"name": "nested"}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for token creating token, got %d", r.Code)
	}
	if r := doBearer(http.MethodPost, "/api/auth/password", map[string]string{"current_password": "pass123", "new_password": "hacked-password"}); r.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for token changing password, got %d", r.Code)
	}

	// Revoke token -> 401
	if r := doJSON(h, http.MethodDelete, fmt.Sprintf("/api/tokens/%d", tokResp.ID), nil, cookie); r.Code != http.StatusOK {
		t.Fatalf("revoke token: %d", r.Code)
	}
	if r := doBearer(http.MethodGet, "/api/health", nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoke, got %d", r.Code)
	}

	// Health includes ext4 HDD statfs fields & max_upload_mb=200
	rec = doJSON(h, http.MethodGet, "/api/health", nil, cookie)
	var health map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &health)
	hdd, ok := health["hdd"].(map[string]any)
	if !ok || hdd["total_bytes"].(float64) <= 0 {
		t.Fatalf("expected valid hdd statfs in health, got %+v", health["hdd"])
	}
	if int(health["max_upload_mb"].(float64)) != 200 {
		t.Fatalf("expected max_upload_mb=200, got %v", health["max_upload_mb"])
	}
}
