package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestScopedTokensRoomRestrictionAndAudit(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/tokens", srv.requireSession(srv.handleTokens))
	mux.HandleFunc("/api/tokens/audit", srv.requireSession(srv.handleTokenAudit))
	mux.HandleFunc("/api/notes", srv.requireScope("notes:read", "notes:write", srv.handleNotes))
	mux.HandleFunc("/api/money", srv.requireScope("money:read", "money:write", srv.handleMoney))
	mux.HandleFunc("/api/clips", srv.requireScope("clips:read", "clips:write", srv.handleClips))
	mux.HandleFunc("/api/search", srv.requireAuth(srv.handleSearch))
	mux.HandleFunc("/api/chat/rooms", srv.requireScope("chat:read", "chat:write", srv.handleChatRooms))
	mux.HandleFunc("/api/chat/rooms/", srv.requireAuth(srv.handleChatRoomShares))
	mux.HandleFunc("/api/chat/messages", srv.requireScope("chat:read", "chat:write", srv.handleChatMessages))
	cookie := loginCookie(t, mux, "pass123")

	rmA, err := srv.store.createChatRoom("Alerts")
	if err != nil {
		t.Fatalf("createChatRoom A: %v", err)
	}
	rmB, err := srv.store.createChatRoom("Family")
	if err != nil {
		t.Fatalf("createChatRoom B: %v", err)
	}

	// Create a secret clip so we verify clips:read without secrets:read masks it.
	if _, err := srv.store.createClip(Clip{Title: "DB Key", Content: "super-secret-value", Kind: "secret", IsSecret: true}); err != nil {
		t.Fatalf("createClip secret: %v", err)
	}

	// Create scoped AI token: allowed only in rmA, can chat/alert/notes/clips:read, NO money or secrets:read.
	reqBody := `{"name":"ops-agent","scopes":"chat:read,chat:write,alert:send,notes:write,clips:read","allowed_room_ids":"` + strconv.FormatInt(rmA.ID, 10) + `","is_bot":true}`
	req := httptest.NewRequest(http.MethodPost, "/api/tokens", strings.NewReader(reqBody))
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create scoped token: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		Token          string `json:"token"`
		Scopes         string `json:"scopes"`
		AllowedRoomIDs string `json:"allowed_room_ids"`
		IsBot          bool   `json:"is_bot"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	if !created.IsBot || created.AllowedRoomIDs != strconv.FormatInt(rmA.ID, 10) {
		t.Fatalf("unexpected token metadata: %+v", created)
	}

	doBot := func(method, path, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, path, strings.NewReader(body))
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.Header.Set("Authorization", "Bearer "+created.Token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}

	// 1. Money access denied (403)
	if rec := doBot(http.MethodGet, "/api/money", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on money, got %d", rec.Code)
	}
	// 2. Write-only notes: POST allowed, GET denied (403)
	if rec := doBot(http.MethodGet, "/api/notes", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on notes GET, got %d", rec.Code)
	}
	noteRec := doBot(http.MethodPost, "/api/notes", `{"title":"AI Summary","body":"All green"}`)
	if noteRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on notes POST, got %d %s", noteRec.Code, noteRec.Body.String())
	}
	var createdNote Note
	_ = json.Unmarshal(noteRec.Body.Bytes(), &createdNote)
	if createdNote.CreatedBy != "ops-agent" {
		t.Fatalf("expected created_by=ops-agent, got %q", createdNote.CreatedBy)
	}

	// 3. Secret clip content masked when lacking secrets:read
	clipRec := doBot(http.MethodGet, "/api/clips?kind=secret", "")
	if clipRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on clips GET, got %d", clipRec.Code)
	}
	if strings.Contains(clipRec.Body.String(), "super-secret-value") {
		t.Fatalf("secret leaked to token without secrets:read: %s", clipRec.Body.String())
	}

	// 4. Search must not leak secret content or notes/money
	searchRec := doBot(http.MethodGet, "/api/search?q=DB", "")
	if strings.Contains(searchRec.Body.String(), "super-secret-value") {
		t.Fatalf("secret leaked via /api/search: %s", searchRec.Body.String())
	}

	// 5. Room list filtered to rmA only
	roomsRec := doBot(http.MethodGet, "/api/chat/rooms", "")
	var visibleRooms []ChatRoom
	_ = json.Unmarshal(roomsRec.Body.Bytes(), &visibleRooms)
	if len(visibleRooms) != 1 || visibleRooms[0].ID != rmA.ID {
		t.Fatalf("expected only room %d, got %+v", rmA.ID, visibleRooms)
	}

	// 6. Chat send to allowed room rmA sets is_bot=true, actor_token="ops-agent"
	msgRec := doBot(http.MethodPost, "/api/chat/messages", `{"room_id":`+strconv.FormatInt(rmA.ID, 10)+`,"sender":"OpsBot","body":"Nightly check OK"}`)
	if msgRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on allowed room, got %d %s", msgRec.Code, msgRec.Body.String())
	}
	var msg ChatMessage
	_ = json.Unmarshal(msgRec.Body.Bytes(), &msg)
	if !msg.IsBot || msg.ActorToken != "ops-agent" {
		t.Fatalf("expected bot attribution, got %+v", msg)
	}

	// 7. Chat send & alert to disallowed room rmB returns 403
	if rec := doBot(http.MethodPost, "/api/chat/messages", `{"room_id":`+strconv.FormatInt(rmB.ID, 10)+`,"body":"nope"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on disallowed room message, got %d", rec.Code)
	}
	if rec := doBot(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(rmB.ID, 10)+"/alert", `{"body":"nope","severity":"info"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on disallowed room alert, got %d", rec.Code)
	}

	// 8. Audit log records note_create & chat_send without leaking bodies
	audReq := httptest.NewRequest(http.MethodGet, "/api/tokens/audit?limit=10", nil)
	audReq.AddCookie(cookie)
	audRec := httptest.NewRecorder()
	mux.ServeHTTP(audRec, audReq)
	if audRec.Code != http.StatusOK {
		t.Fatalf("audit GET: %d %s", audRec.Code, audRec.Body.String())
	}
	if strings.Contains(audRec.Body.String(), "All green") || strings.Contains(audRec.Body.String(), "Nightly check OK") {
		t.Fatalf("audit log should not contain message/note bodies: %s", audRec.Body.String())
	}
	var entries []AgentAuditEntry
	_ = json.Unmarshal(audRec.Body.Bytes(), &entries)
	if len(entries) < 2 {
		t.Fatalf("expected at least 2 audit entries, got %d", len(entries))
	}
}
