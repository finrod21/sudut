package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestPrivateChatRoomShareIsolation(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")

	// Create Room A (private) and Room B (shared)
	roomA, err := srv.store.createChatRoom("PrivateRoom")
	if err != nil {
		t.Fatal(err)
	}
	roomB, err := srv.store.createChatRoom("GuestRoom")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.createChatMessage(roomA.ID, "Owner", "top secret", nil); err != nil {
		t.Fatal(err)
	}
	// Upload a file in Room A that guest in Room B must NOT be able to access
	secretFile, err := srv.store.addFileRecord(FileItem{
		OrigName: "secret.txt", StoredName: "secret_test_none.txt", MimeType: "text/plain", SizeBytes: 4, EntityType: "chat", EntityID: roomA.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.createChatMessage(roomA.ID, "Owner", "with file", &secretFile.ID); err != nil {
		t.Fatal(err)
	}

	// Owner creates share link for Room B with passcode "1234" and media disallowed first
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(roomB.ID, 10)+"/shares", strings.NewReader(`{"label":"Friend","password":"1234","expires_hours":24,"allow_media":false}`))
	srv.handleChatRoomShares(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create share status=%d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		Share ChatShare `json:"share"`
		Token string    `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	tok := created.Token

	// Guest page renders 200
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/r/"+tok, nil)
	srv.handlePublicChatPage(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Private Room") {
		t.Fatalf("guest page status=%d", rr.Code)
	}

	// Unauthenticated guest cannot read messages before unlock
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/messages", nil)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before unlock, got %d", rr.Code)
	}

	// Wrong passcode fails
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/unlock", strings.NewReader(`{"password":"wrong"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong pass, got %d", rr.Code)
	}

	// Correct passcode succeeds and sets cookie
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/unlock", strings.NewReader(`{"password":"1234"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK || len(rr.Result().Cookies()) == 0 {
		t.Fatalf("unlock failed status=%d cookies=%v", rr.Code, rr.Result().Cookies())
	}
	cookie := rr.Result().Cookies()[0]

	// Guest posts message into Room B only
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/messages", strings.NewReader(`{"sender":"Budi","body":"hi!"}`))
	req.AddCookie(cookie)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("guest send failed status=%d body=%s", rr.Code, rr.Body.String())
	}

	// Guest sees ONLY Room B (never "top secret" from Room A)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/messages", nil)
	req.AddCookie(cookie)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "hi!") || strings.Contains(rr.Body.String(), "top secret") {
		t.Fatalf("room isolation failed: %s", rr.Body.String())
	}

	// Guest CANNOT access Room A file ID
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/files/"+strconv.FormatInt(secretFile.ID, 10), nil)
	req.AddCookie(cookie)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-room file, got %d", rr.Code)
	}

	// Guest CANNOT upload media when allow_media=false
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "x.txt")
	_, _ = fw.Write([]byte("nope"))
	_ = mw.Close()
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/messages", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when allow_media=false, got %d", rr.Code)
	}

	// Revoke link immediately locks guest out
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/api/chat/shares/"+strconv.FormatInt(created.Share.ID, 10), nil)
	srv.handleChatShareRevoke(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("revoke failed status=%d", rr.Code)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/messages", nil)
	req.AddCookie(cookie)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoke, got %d", rr.Code)
	}
}

func TestChatShareUpdatePublicURLAndClientIP(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	srv.publicURL = "https://portal.example.com"

	// 1. clientIP trusts CF-Connecting-IP only from loopback
	rLoop := httptest.NewRequest(http.MethodGet, "/", nil)
	rLoop.RemoteAddr = "127.0.0.1:54321"
	rLoop.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := srv.clientIP(rLoop); got != "203.0.113.9" {
		t.Fatalf("expected CF IP from loopback, got %q", got)
	}
	rExt := httptest.NewRequest(http.MethodGet, "/", nil)
	rExt.RemoteAddr = "10.0.0.5:54321"
	rExt.Header.Set("CF-Connecting-IP", "203.0.113.9")
	if got := srv.clientIP(rExt); got != "10.0.0.5" {
		t.Fatalf("expected spoofed CF IP ignored for non-loopback, got %q", got)
	}

	// 2. Create share returns public_url and full url
	room, err := srv.store.createChatRoom("EditRoom")
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(room.ID, 10)+"/shares", strings.NewReader(`{"label":"Old","password":"pw1","expires_hours":24,"allow_media":false}`))
	srv.handleChatRoomShares(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rr.Code, rr.Body.String())
	}
	var created struct {
		Share     ChatShare `json:"share"`
		Token     string    `json:"token"`
		URL       string    `json:"url"`
		PublicURL string    `json:"public_url"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.PublicURL != "https://portal.example.com" || created.URL != "https://portal.example.com/r/"+created.Token {
		t.Fatalf("unexpected url fields: %+v", created)
	}

	// Unlock with old password
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+created.Token+"/unlock", strings.NewReader(`{"password":"pw1"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("unlock pw1 status=%d", rr.Code)
	}
	oldCookies := rr.Result().Cookies()

	// 3. PATCH share: rename, enable media, rotate password, set never expire
	sid := strconv.FormatInt(created.Share.ID, 10)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPatch, "/api/chat/shares/"+sid, strings.NewReader(`{"label":"Updated","password":"pw2","expires_hours":0,"allow_media":true}`))
	srv.handleChatShareRevoke(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", rr.Code, rr.Body.String())
	}
	var updated ChatShare
	if err := json.Unmarshal(rr.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Label != "Updated" || !updated.AllowMedia || updated.ExpiresAt != "" || !updated.HasPass {
		t.Fatalf("unexpected updated share: %+v", updated)
	}

	// Old guest session must be invalidated after password change
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+created.Token+"/messages", nil)
	for _, c := range oldCookies {
		req.AddCookie(c)
	}
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old session after pass change, got %d", rr.Code)
	}

	// Old password fails, new password works
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+created.Token+"/unlock", strings.NewReader(`{"password":"pw1"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with old password, got %d", rr.Code)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+created.Token+"/unlock", strings.NewReader(`{"password":"pw2"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with new password, got %d", rr.Code)
	}

	// 4. Clear password makes it open without unlock
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPatch, "/api/chat/shares/"+sid, strings.NewReader(`{"clear_password":true}`))
	srv.handleChatShareRevoke(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("clear pass patch status=%d", rr.Code)
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+created.Token+"/messages", nil)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 after clearing pass, got %d", rr.Code)
	}
}

func TestChatSharePersonBoundAndRequiredName(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	room, err := srv.store.createChatRoom("IdentityRoom")
	if err != nil {
		t.Fatal(err)
	}

	// Create a Person with nickname "Budi"
	personRes, err := srv.store.db.Exec(
		`INSERT INTO people (name, nickname, relation, created_at, updated_at) VALUES (?, ?, 'friend', ?, ?)`,
		"Budi Santoso", "Budi", nowISO(), nowISO(),
	)
	if err != nil {
		t.Fatal(err)
	}
	personID, _ := personRes.LastInsertId()

	// 1. Unbound link defaults to require_name=true
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(room.ID, 10)+"/shares", strings.NewReader(`{"label":"OpenGroup","allow_media":false}`))
	srv.handleChatRoomShares(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create open share failed: %d %s", rr.Code, rr.Body.String())
	}
	var openShare struct {
		Share ChatShare `json:"share"`
		Token string    `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &openShare)
	if !openShare.Share.RequireName || openShare.Share.LockedName != "" {
		t.Fatalf("expected require_name=true unbound share, got %+v", openShare.Share)
	}

	// Rejects blank and "Guest" sender
	for _, bad := range []string{"", "Guest", "guest", "a", "Anonymous"} {
		body, _ := json.Marshal(map[string]string{"sender": bad, "body": "hi"})
		rr = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+openShare.Token+"/messages", bytes.NewReader(body))
		srv.handlePublicChatAPI(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for sender %q, got %d", bad, rr.Code)
		}
	}
	// Accepts real name
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+openShare.Token+"/messages", strings.NewReader(`{"sender":"Dina","body":"hello"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 for valid sender Dina, got %d %s", rr.Code, rr.Body.String())
	}

	// 2. Person-bound share auto-fills label & forces sender server-side
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(room.ID, 10)+"/shares",
		strings.NewReader(`{"person_id":`+strconv.FormatInt(personID, 10)+`,"allow_media":true}`))
	srv.handleChatRoomShares(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create bound share failed: %d %s", rr.Code, rr.Body.String())
	}
	var bound struct {
		Share ChatShare `json:"share"`
		Token string    `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &bound)
	if bound.Share.LockedName != "Budi" || bound.Share.Label != "Budi" {
		t.Fatalf("expected locked_name=Budi and auto label=Budi, got %+v", bound.Share)
	}

	// info endpoint reports verified + locked_name
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/"+bound.Token+"/info", nil)
	srv.handlePublicChatAPI(rr, req)
	var info map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &info)
	if info["locked_name"] != "Budi" || info["verified"] != true {
		t.Fatalf("unexpected info: %+v", info)
	}

	// Spoofed JSON sender must be overridden to "Budi"
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+bound.Token+"/messages", strings.NewReader(`{"sender":"FakeAdmin","body":"hey"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("bound JSON post failed: %d %s", rr.Code, rr.Body.String())
	}
	var m1 ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &m1)
	if m1.Sender != "Budi" {
		t.Fatalf("expected server-enforced sender Budi, got %q", m1.Sender)
	}

	// Spoofed multipart upload sender must also be overridden to "Budi"
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("sender", "EvilSpoof")
	_ = mw.WriteField("body", "pic")
	fw, _ := mw.CreateFormFile("file", "note.txt")
	_, _ = fw.Write([]byte("hello"))
	_ = mw.Close()
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+bound.Token+"/messages", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("bound multipart post failed: %d %s", rr.Code, rr.Body.String())
	}
	var m2 ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &m2)
	if m2.Sender != "Budi" {
		t.Fatalf("expected multipart sender Budi, got %q", m2.Sender)
	}

	// 3. PATCH clears person binding and switches to anonymous open mode
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPatch, "/api/chat/shares/"+strconv.FormatInt(bound.Share.ID, 10),
		strings.NewReader(`{"clear_person":true,"require_name":false}`))
	srv.handleChatShareRevoke(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("patch clear person failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+bound.Token+"/messages", strings.NewReader(`{"sender":"","body":"anon ok"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201 for anon after require_name=false, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestSecurityHeadersAndChatBg(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	h := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Public pages get noindex + no-referrer + DENY
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/r/abcdef", nil))
	if rr.Header().Get("X-Robots-Tag") != "noindex, nofollow, noarchive" || rr.Header().Get("Referrer-Policy") != "no-referrer" || rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("unexpected public headers: %+v", rr.Header())
	}

	// File raw preview allows SAMEORIGIN for PDF iframe
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/public/chat/f/abcdef/raw", nil))
	if rr.Header().Get("X-Frame-Options") != "SAMEORIGIN" || rr.Header().Get("X-Robots-Tag") != "noindex, nofollow, noarchive" {
		t.Fatalf("unexpected pdf raw headers: %+v", rr.Header())
	}

	// Chat background stays hidden from guests unless chat_bg_public == "1"
	imgFile, err := srv.store.addFileRecord(FileItem{
		OrigName: "bg.png", StoredName: "bg_missing_ok.png", MimeType: "image/png", SizeBytes: 10, EntityType: "inbox",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = srv.store.setSetting("chat_bg_file_id", strconv.FormatInt(imgFile.ID, 10))
	_ = srv.store.setSetting("chat_bg_public", "0")

	room, _ := srv.store.createChatRoom("BgRoom")
	_, tok, err := srv.store.createChatShare(room.ID, "bg", "", 24, false, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/info", nil))
	var info map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &info)
	if _, ok := info["bg_url"]; ok {
		t.Fatalf("expected bg_url hidden when chat_bg_public=0, got %+v", info)
	}

	_ = srv.store.setSetting("chat_bg_public", "1")
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/info", nil))
	info = map[string]any{}
	_ = json.Unmarshal(rr.Body.Bytes(), &info)
	if info["bg_url"] != "/api/public/chat/"+tok+"/bg?v="+strconv.FormatInt(imgFile.ID, 10) {
		t.Fatalf("expected bg_url when chat_bg_public=1, got %+v", info)
	}
}
