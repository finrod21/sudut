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

func TestV3ReplyReactionsPerRoomBG(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	room, _ := srv.store.createChatRoom("CozyDM")

	// Per-room background
	img, _ := srv.store.addFileRecord(FileItem{
		OrigName: "wp.png", StoredName: "wp_none.png", MimeType: "image/png", SizeBytes: 12, EntityType: "inbox",
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/chat/rooms/"+strconv.FormatInt(room.ID, 10),
		strings.NewReader(`{"bg_file_id":`+strconv.FormatInt(img.ID, 10)+`,"bg_dim":"0.50"}`))
	srv.handleChatRoomByID(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("patch room bg failed: %d %s", rr.Code, rr.Body.String())
	}
	rooms, _ := srv.store.listChatRooms()
	found := false
	for _, r := range rooms {
		if r.ID == room.ID && r.BGFileID != nil && *r.BGFileID == img.ID && r.BGDim == "0.50" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected room bg persisted, got %+v", rooms)
	}

	// Create message + reply
	m1, err := srv.store.createChatMessage(room.ID, "Dhany", "First message", nil)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := srv.store.createChatMessageWithReply(room.ID, "Budi", "Replying!", nil, &m1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m2.ReplyPreview == nil || m2.ReplyPreview.ID != m1.ID || m2.ReplyPreview.Sender != "Dhany" {
		t.Fatalf("expected reply preview for m1, got %+v", m2.ReplyPreview)
	}

	// Reaction toggle on guest endpoint forces locked identity
	_, tok, _ := srv.store.createChatShare(room.ID, "Budi", "", 24, true, nil, "Budi", true)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/messages/"+strconv.FormatInt(m1.ID, 10)+"/react",
		strings.NewReader(`{"emoji":"❤️","sender":"Spoof"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("guest react failed: %d %s", rr.Code, rr.Body.String())
	}
	var reacted ChatMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &reacted)
	if len(reacted.Reactions) != 1 || reacted.Reactions[0].Emoji != "❤️" || reacted.Reactions[0].Count != 1 || reacted.Reactions[0].Actors[0] != "Budi" {
		t.Fatalf("unexpected reactions: %+v", reacted.Reactions)
	}

	// Toggle same reaction off
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/messages/"+strconv.FormatInt(m1.ID, 10)+"/react",
		strings.NewReader(`{"emoji":"❤️","sender":"Budi"}`))
	srv.handlePublicChatAPI(rr, req)
	reacted = ChatMessage{}
	_ = json.Unmarshal(rr.Body.Bytes(), &reacted)
	if len(reacted.Reactions) != 0 {
		t.Fatalf("expected reaction toggled off, got %+v", reacted.Reactions)
	}
}

func TestV3ShareCardWishlistAndDropBox(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	srv.publicURL = "https://portal.example.com"

	// 1. Add wishlist item & create surprise-mode card
	rr := httptest.NewRecorder()
	srv.handleWishlist(rr, httptest.NewRequest(http.MethodPost, "/api/wishlist", strings.NewReader(`{"title":"Espresso Mug","price_hint":"150k"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("wishlist add failed: %d %s", rr.Code, rr.Body.String())
	}
	var wi WishlistItem
	_ = json.Unmarshal(rr.Body.Bytes(), &wi)

	rr = httptest.NewRecorder()
	srv.handleCardShares(rr, httptest.NewRequest(http.MethodPost, "/api/card-shares",
		strings.NewReader(`{"display_name":"Dhany","birthday":"1999-11-26","likes":"coffee","show_wishlist":true,"hide_reserver":true,"password":"bday"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("card create failed: %d %s", rr.Code, rr.Body.String())
	}
	var cardRes struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &cardRes)
	if cardRes.URL != "https://portal.example.com/r/card/"+cardRes.Token {
		t.Fatalf("unexpected card url: %s", cardRes.URL)
	}

	// Unlock card & reserve gift
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/card/"+cardRes.Token+"/unlock", strings.NewReader(`{"password":"bday"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("card unlock failed: %d", rr.Code)
	}
	cookies := rr.Result().Cookies()

	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/public/chat/card/"+cardRes.Token+"/reserve",
		strings.NewReader(`{"item_id":`+strconv.FormatInt(wi.ID, 10)+`,"name":"SecretFriend"}`))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("reserve failed: %d %s", rr.Code, rr.Body.String())
	}

	// Owner wishlist masks reserver name in surprise mode
	rr = httptest.NewRecorder()
	srv.handleWishlist(rr, httptest.NewRequest(http.MethodGet, "/api/wishlist", nil))
	var list []WishlistItem
	_ = json.Unmarshal(rr.Body.Bytes(), &list)
	if len(list) != 1 || !list[0].Reserved || list[0].ReservedBy == "SecretFriend" {
		t.Fatalf("surprise mode leaked reserver: %+v", list)
	}

	// 2. Drop Box (max_items=2): one text clip + one file upload, 3rd rejected
	rr = httptest.NewRecorder()
	srv.handleDropBoxes(rr, httptest.NewRequest(http.MethodPost, "/api/drop-boxes", strings.NewReader(`{"label":"Inbox","max_items":2,"allow_files":true}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("dropbox create failed: %d", rr.Code)
	}
	var dbxRes struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &dbxRes)

	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/drop/"+dbxRes.Token+"/submit",
		strings.NewReader(`{"sender":"Office","text":"https://example.com"}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("dropbox text failed: %d %s", rr.Code, rr.Body.String())
	}

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("sender", "Phone")
	fw, _ := mw.CreateFormFile("file", "drop.txt")
	_, _ = fw.Write([]byte("dropped file"))
	_ = mw.Close()
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/drop/"+dbxRes.Token+"/submit", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("dropbox file failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/drop/"+dbxRes.Token+"/submit",
		strings.NewReader(`{"text":"third"}`)))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after drop box full, got %d", rr.Code)
	}
}
