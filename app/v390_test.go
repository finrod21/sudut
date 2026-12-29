package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConsentEditableSharesTaskNoteDebt(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/tasks", srv.requireAuth(srv.handleTasks))
	mux.HandleFunc("/api/tasks/", srv.requireAuth(srv.handleTaskByID))
	mux.HandleFunc("/api/item-shares", srv.requireAuth(srv.handleItemShares))
	mux.HandleFunc("/api/item-shares/", srv.requireAuth(srv.handleItemShareByID))
	mux.HandleFunc("/r/", srv.handlePublicChatPage)
	mux.HandleFunc("/api/public/chat/", srv.handlePublicChatAPI)
	cookie := loginCookie(t, mux, "pass123")

	// 1. Task: view-only rejects PUT (403); allow_edit accepts PUT and logs editor
	tk, err := srv.store.createTask(Task{Title: "Buy snacks", DueDate: "2026-12-30", DueTime: "16:00"})
	if err != nil {
		t.Fatalf("createTask: %v", err)
	}
	_, roTaskTok, _ := srv.store.createTaskShare(tk.ID, "ro", false, 0)
	_, rwTaskTok, _ := srv.store.createTaskShare(tk.ID, "rw", true, 0)

	roRec := httptest.NewRecorder()
	mux.ServeHTTP(roRec, httptest.NewRequest(http.MethodPut, "/api/public/chat/t/"+roTaskTok, strings.NewReader(`{"done":true}`)))
	if roRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on view-only task PUT, got %d", roRec.Code)
	}
	rwRec := httptest.NewRecorder()
	mux.ServeHTTP(rwRec, httptest.NewRequest(http.MethodPut, "/api/public/chat/t/"+rwTaskTok, strings.NewReader(`{"editor":"Rina","title":"Buy drinks","due_time":"17:15","done":true}`)))
	if rwRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on consented task PUT, got %d %s", rwRec.Code, rwRec.Body.String())
	}
	gotTask, _ := srv.store.getTask(tk.ID)
	if gotTask.Title != "Buy drinks" || gotTask.DueTime != "17:15" || !gotTask.Done {
		t.Fatalf("task not updated: %+v", gotTask)
	}
	shTask, _, _ := srv.store.lookupActiveTaskShare(rwTaskTok)
	if shTask.LastEditedBy != "Rina" {
		t.Fatalf("expected last_edited_by=Rina, got %q", shTask.LastEditedBy)
	}

	// 2. Note: consented edit share works via /r/s/ and /api/public/chat/s/
	note, err := srv.store.createNote(Note{NoteDate: "2026-12-29", Title: "Trip Plan", Body: "Day 1: Jakarta"})
	if err != nil {
		t.Fatalf("createNote: %v", err)
	}
	reqNoteSh := httptest.NewRequest(http.MethodPost, "/api/item-shares", strings.NewReader(`{"item_type":"note","item_id":`+jsonInt(note.ID)+`,"label":"collab","allow_edit":true}`))
	reqNoteSh.AddCookie(cookie)
	rrNoteSh := httptest.NewRecorder()
	mux.ServeHTTP(rrNoteSh, reqNoteSh)
	if rrNoteSh.Code != http.StatusCreated {
		t.Fatalf("create note share: %d %s", rrNoteSh.Code, rrNoteSh.Body.String())
	}
	var noteShOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rrNoteSh.Body.Bytes(), &noteShOut)
	pageRec := httptest.NewRecorder()
	mux.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/r/s/"+noteShOut.Token, nil))
	if pageRec.Code != http.StatusOK {
		t.Fatalf("GET /r/s/ expected 200, got %d", pageRec.Code)
	}
	putNoteRec := httptest.NewRecorder()
	mux.ServeHTTP(putNoteRec, httptest.NewRequest(http.MethodPut, "/api/public/chat/s/"+noteShOut.Token, strings.NewReader(`{"editor":"Budi","body":"Day 1: Bandung"}`)))
	if putNoteRec.Code != http.StatusOK {
		t.Fatalf("PUT shared note failed: %d %s", putNoteRec.Code, putNoteRec.Body.String())
	}
	gotNote, _ := srv.store.getNote(note.ID)
	if gotNote.Body != "Day 1: Bandung" {
		t.Fatalf("note body not updated: %+v", gotNote)
	}

	// 3. Debt/IOU: guest can edit amount/settled, but direction stays immutable ("lent")
	person, _ := srv.store.createPerson(Person{Name: "Budi", Relation: "friend"})
	debt, err := srv.store.addDebt(Debt{PersonID: person.ID, Direction: "lent", Amount: 100000, Currency: "IDR", Reason: "Dinner"})
	if err != nil {
		t.Fatalf("addDebt: %v", err)
	}
	_, roDebtTok, _ := srv.store.createItemShare("debt", debt.ID, "ro", false, 0)
	_, rwDebtTok, _ := srv.store.createItemShare("debt", debt.ID, "rw", true, 0)

	roDebtRec := httptest.NewRecorder()
	mux.ServeHTTP(roDebtRec, httptest.NewRequest(http.MethodPut, "/api/public/chat/s/"+roDebtTok, strings.NewReader(`{"settled":true}`)))
	if roDebtRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on view-only debt PUT, got %d", roDebtRec.Code)
	}
	rwDebtRec := httptest.NewRecorder()
	mux.ServeHTTP(rwDebtRec, httptest.NewRequest(http.MethodPut, "/api/public/chat/s/"+rwDebtTok, strings.NewReader(`{"editor":"Budi","direction":"owed","amount":120000,"settled":true,"reason":"Dinner + tip"}`)))
	if rwDebtRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on consented debt PUT, got %d %s", rwDebtRec.Code, rwDebtRec.Body.String())
	}
	gotDebt, _ := srv.store.getDebt(debt.ID)
	if gotDebt.Direction != "lent" || gotDebt.Amount != 120000 || !gotDebt.Settled || gotDebt.Reason != "Dinner + tip" {
		t.Fatalf("unexpected updated debt: %+v", gotDebt)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
