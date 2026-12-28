package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestFriendInviteQRFlow(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	srv.publicURL = "https://portal.example.com"

	// 1. Owner creates a 1-use invite with passcode
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/friend-invites", strings.NewReader(`{"label":"Coffee Shop","password":"hi99","expires_hours":24,"max_uses":1,"allow_media":true}`))
	srv.handleFriendInvites(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create invite failed: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		Invite FriendInvite `json:"invite"`
		Token  string       `json:"token"`
		URL    string       `json:"url"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.URL != "https://portal.example.com/r/join/"+created.Token {
		t.Fatalf("unexpected url: %s", created.URL)
	}

	// Join HTML page renders
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/r/join/"+created.Token, nil)
	srv.handlePublicChatPage(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Private Friend Invite") {
		t.Fatalf("expected 200 join page, got %d", rr.Code)
	}

	// Wrong passcode fails without consuming use
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/join/"+created.Token+"/register",
		strings.NewReader(`{"password":"wrong","name":"Budi Santoso"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong pass, got %d", rr.Code)
	}

	// Bad name fails without consuming use
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/join/"+created.Token+"/register",
		strings.NewReader(`{"password":"hi99","name":"Guest"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 bad name, got %d", rr.Code)
	}

	// Valid registration succeeds and creates Person + DM room + bound share
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/join/"+created.Token+"/register",
		strings.NewReader(`{"password":"hi99","name":"Budi Santoso","nickname":"Budi","contact":"@budi","how_met":"cafe","birthday":"1998-05-12"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", rr.Code, rr.Body.String())
	}
	var reg struct {
		Redirect    string `json:"redirect"`
		Token       string `json:"token"`
		RoomName    string `json:"room_name"`
		DisplayName string `json:"display_name"`
		PersonID    int64  `json:"person_id"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &reg)
	if reg.RoomName != "DM: Budi" || reg.DisplayName != "Budi" || reg.PersonID == 0 || reg.Redirect != "/r/"+reg.Token {
		t.Fatalf("unexpected register result: %+v", reg)
	}

	// Verify People CRM entry created with birthday + contact
	var pName, pNick, pContact, pBday string
	if err := srv.store.db.QueryRow(`SELECT name, nickname, contact, birthday FROM people WHERE id = ?`, reg.PersonID).Scan(&pName, &pNick, &pContact, &pBday); err != nil {
		t.Fatal(err)
	}
	if pName != "Budi Santoso" || pNick != "Budi" || pContact != "@budi" || pBday != "1998-05-12" {
		t.Fatalf("unexpected person row: %q %q %q %q", pName, pNick, pContact, pBday)
	}

	// Personal DM link is verified and enforces sender="Budi"
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+reg.Token+"/messages",
		strings.NewReader(`{"sender":"Fake","body":"hello dm"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("DM post failed: %d %s", rr.Code, rr.Body.String())
	}
	var msg ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &msg)
	if msg.Sender != "Budi" {
		t.Fatalf("expected enforced sender Budi, got %q", msg.Sender)
	}

	// Second use of 1-use invite must return 404
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/join/"+created.Token+"/register",
		strings.NewReader(`{"password":"hi99","name":"Someone Else"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on exhausted invite, got %d", rr.Code)
	}

	// Multi-use invite handles duplicate nickname without room name collision
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/friend-invites", strings.NewReader(`{"label":"Meetup","max_uses":5}`))
	srv.handleFriendInvites(rr, req)
	var inv2 struct {
		Invite FriendInvite `json:"invite"`
		Token  string       `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &inv2)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/join/"+inv2.Token+"/register",
		strings.NewReader(`{"name":"Budi Two","nickname":"Budi"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("duplicate nickname register failed: %d %s", rr.Code, rr.Body.String())
	}
	var reg2 struct {
		RoomName string `json:"room_name"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &reg2)
	if reg2.RoomName == "DM: Budi" || !strings.HasPrefix(reg2.RoomName, "DM: Budi #") {
		t.Fatalf("expected deduplicated DM room name, got %q", reg2.RoomName)
	}

	// Revoke stops invite immediately
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/friend-invites/"+strconv.FormatInt(inv2.Invite.ID, 10), nil)
	srv.handleFriendInviteByID(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/r/join/"+inv2.Token, nil)
	srv.handlePublicChatPage(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", rr.Code)
	}
}
