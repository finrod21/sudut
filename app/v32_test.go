package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestV32PushKeysTypingReadGalleryTTLBurn(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")

	// 1. VAPID key auto-generation persists cleanly
	rr := httptest.NewRecorder()
	srv.handlePushPublicKey(rr, httptest.NewRequest(http.MethodGet, "/api/push/public-key", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("push public key failed: %d %s", rr.Code, rr.Body.String())
	}
	var pk struct {
		PublicKey string `json:"public_key"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &pk)
	if len(pk.PublicKey) < 20 {
		t.Fatalf("invalid VAPID public key: %q", pk.PublicKey)
	}
	rr2 := httptest.NewRecorder()
	srv.handlePushPublicKey(rr2, httptest.NewRequest(http.MethodGet, "/api/push/public-key", nil))
	var pk2 struct {
		PublicKey string `json:"public_key"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &pk2)
	if pk2.PublicKey != pk.PublicKey {
		t.Fatalf("expected persisted VAPID key, got %q vs %q", pk.PublicKey, pk2.PublicKey)
	}

	// 2. Room TTL & expired purge
	roomA, _ := srv.store.createChatRoom("RoomA")
	roomB, _ := srv.store.createChatRoom("RoomB")
	ttl := 3600
	rm, err := srv.store.updateChatRoomBG(roomA.ID, nil, false, nil, &ttl, nil)
	if err != nil || rm.TTLSeconds != 3600 {
		t.Fatalf("expected ttl=3600, got %+v err=%v", rm, err)
	}
	mExp, err := srv.store.createChatMessageFull(roomA.ID, "Dhany", "disappear", nil, nil, false)
	if err != nil || mExp.ExpiresAt == "" {
		t.Fatalf("expected expires_at set for TTL room, got %+v err=%v", mExp, err)
	}
	// Backdate expiry and run janitor
	past := time.Now().Add(-10 * time.Minute).Format(time.RFC3339)
	_, _ = srv.store.db.Exec(`UPDATE chat_messages SET expires_at = ? WHERE id = ?`, past, mExp.ID)
	if n := srv.store.purgeExpiredChatMessages(); n != 1 {
		t.Fatalf("expected 1 purged message, got %d", n)
	}

	// 3. Read state monotonic tracking
	if !setRoomRead(roomA.ID, "Budi", 10) {
		t.Fatalf("expected read state advance")
	}
	if setRoomRead(roomA.ID, "Budi", 5) {
		t.Fatalf("expected stale read state ignored")
	}
	rs := getRoomReadState(roomA.ID)
	if rs["Budi"] != 10 {
		t.Fatalf("unexpected read state: %+v", rs)
	}

	// 4. Media gallery strictly isolated per room
	fA, _ := srv.store.addFileRecord(FileItem{OrigName: "a.png", StoredName: "a_none.png", MimeType: "image/png", SizeBytes: 10, EntityType: "chat", EntityID: roomA.ID})
	fB, _ := srv.store.addFileRecord(FileItem{OrigName: "b.png", StoredName: "b_none.png", MimeType: "image/png", SizeBytes: 10, EntityType: "chat", EntityID: roomB.ID})
	_, _ = srv.store.createChatMessage(roomA.ID, "Dhany", "", &fA.ID)
	_, _ = srv.store.createChatMessage(roomB.ID, "Dhany", "", &fB.ID)
	medA, _ := srv.store.listChatRoomMedia(roomA.ID)
	if len(medA) != 1 || medA[0].OrigName != "a.png" {
		t.Fatalf("gallery leaked cross-room media: %+v", medA)
	}

	// 5. Burn after read isolated per room
	mBurn, err := srv.store.createChatMessageFull(roomA.ID, "Dhany", "secret burn", nil, nil, true)
	if err != nil || !mBurn.BurnAfterRead {
		t.Fatalf("expected burn message, got %+v err=%v", mBurn, err)
	}
	_, tokA, _ := srv.store.createChatShare(roomA.ID, "A", "", 24, true, nil, "Budi", true)
	_, tokB, _ := srv.store.createChatShare(roomB.ID, "B", "", 24, true, nil, "Other", true)

	// Cross-room burn rejected 404
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tokB+"/messages/"+strconv.FormatInt(mBurn.ID, 10)+"/burn", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cross-room burn, got %d", rr.Code)
	}
	// Same-room burn deletes message
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tokA+"/messages/"+strconv.FormatInt(mBurn.ID, 10)+"/burn", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 same-room burn, got %d %s", rr.Code, rr.Body.String())
	}
	if _, err := srv.store.getChatMessage(mBurn.ID); err == nil {
		t.Fatalf("expected burned message deleted")
	}

	// Typing endpoint returns 200
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tokA+"/typing", strings.NewReader(`{}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 typing, got %d", rr.Code)
	}
}
