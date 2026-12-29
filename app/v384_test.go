package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestTaskDueTimeAndPublicShare(t *testing.T) {
	if got := normalizeDueTime("9:5"); got != "09:05" {
		t.Fatalf("expected 09:05, got %q", got)
	}
	if got := normalizeDueTime("25:99"); got != "" {
		t.Fatalf("expected empty for invalid time, got %q", got)
	}

	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/tasks", srv.requireAuth(srv.handleTasks))
	mux.HandleFunc("/api/tasks/", srv.requireAuth(srv.handleTaskByID))
	mux.HandleFunc("/api/task-shares/", srv.requireAuth(srv.handleTaskShareRevoke))
	mux.HandleFunc("/r/", srv.handlePublicChatPage)
	mux.HandleFunc("/api/public/chat/", srv.handlePublicChatAPI)
	cookie := loginCookie(t, mux, "pass123")

	// Create tasks with different times on same day to verify sorting
	req1 := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"Afternoon call","due_date":"2026-12-30","due_time":"14:30","priority":"high","recurrence":"daily","notes":"Bring notes"}`))
	req1.AddCookie(cookie)
	rr1 := httptest.NewRecorder()
	mux.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusCreated {
		t.Fatalf("create task 1: %d %s", rr1.Code, rr1.Body.String())
	}
	var t1 Task
	_ = json.Unmarshal(rr1.Body.Bytes(), &t1)
	if t1.DueTime != "14:30" {
		t.Fatalf("expected due_time 14:30, got %q", t1.DueTime)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(`{"title":"Morning standup","due_date":"2026-12-30","due_time":"09:00"}`))
	req2.AddCookie(cookie)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, req2)

	listReq := httptest.NewRequest(http.MethodGet, "/api/tasks?filter=open", nil)
	listReq.AddCookie(cookie)
	listRR := httptest.NewRecorder()
	mux.ServeHTTP(listRR, listReq)
	var list []Task
	_ = json.Unmarshal(listRR.Body.Bytes(), &list)
	if len(list) != 2 || list[0].Title != "Morning standup" || list[1].Title != "Afternoon call" {
		t.Fatalf("expected time-sorted tasks, got %+v", list)
	}

	// Completing recurring task preserves due_time
	putReq := httptest.NewRequest(http.MethodPut, "/api/tasks/"+strconv.FormatInt(t1.ID, 10), strings.NewReader(`{"title":"Afternoon call","due_date":"2026-12-30","due_time":"14:30","priority":"high","recurrence":"daily","done":true}`))
	putReq.AddCookie(cookie)
	putRR := httptest.NewRecorder()
	mux.ServeHTTP(putRR, putReq)
	var putOut struct {
		Spawned *Task `json:"spawned"`
	}
	_ = json.Unmarshal(putRR.Body.Bytes(), &putOut)
	if putOut.Spawned == nil || putOut.Spawned.DueDate != "2026-12-31" || putOut.Spawned.DueTime != "14:30" {
		t.Fatalf("expected spawned task preserving due_time 14:30, got %+v", putOut.Spawned)
	}

	// Create public task share link
	shReq := httptest.NewRequest(http.MethodPost, "/api/tasks/"+strconv.FormatInt(t1.ID, 10)+"/shares", strings.NewReader(`{"label":"For team","expires_hours":24}`))
	shReq.AddCookie(cookie)
	shRR := httptest.NewRecorder()
	mux.ServeHTTP(shRR, shReq)
	if shRR.Code != http.StatusCreated {
		t.Fatalf("create share: %d %s", shRR.Code, shRR.Body.String())
	}
	var shOut struct {
		Share TaskShare `json:"share"`
		Token string    `json:"token"`
	}
	_ = json.Unmarshal(shRR.Body.Bytes(), &shOut)

	// Public page, API JSON, and .ics download work without auth
	for _, path := range []string{"/r/t/" + shOut.Token, "/api/public/chat/t/" + shOut.Token, "/api/public/chat/t/" + shOut.Token + "/ics"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d %s", path, rec.Code, rec.Body.String())
		}
		if strings.HasSuffix(path, "/ics") && !strings.Contains(rec.Body.String(), "DTSTART:20261230T143000") {
			t.Fatalf("expected ICS DTSTART with 14:30, got %s", rec.Body.String())
		}
	}

	// Revoke disables public link
	revReq := httptest.NewRequest(http.MethodDelete, "/api/task-shares/"+strconv.FormatInt(shOut.Share.ID, 10), nil)
	revReq.AddCookie(cookie)
	revRR := httptest.NewRecorder()
	mux.ServeHTTP(revRR, revReq)
	if revRR.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d", revRR.Code)
	}
	afterReq := httptest.NewRequest(http.MethodGet, "/api/public/chat/t/"+shOut.Token, nil)
	afterRR := httptest.NewRecorder()
	mux.ServeHTTP(afterRR, afterReq)
	if afterRR.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", afterRR.Code)
	}
}
