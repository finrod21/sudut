package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestWebRTCSignalingAndICE(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	room, _ := srv.store.createChatRoom("CallRoom")
	_, tok, _ := srv.store.createChatShare(room.ID, "Budi", "", 24, true, nil, "Budi", true)

	// 1. /api/chat/ice returns STUN servers without leaking TURN secrets
	rr := httptest.NewRecorder()
	srv.handleChatICE(rr, httptest.NewRequest(http.MethodGet, "/api/chat/ice", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "stun:stun.cloudflare.com:3478") {
		t.Fatalf("unexpected ICE response: %d %s", rr.Code, rr.Body.String())
	}

	// 2. Guest /ice works via public share token
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodGet, "/api/public/chat/"+tok+"/ice", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "iceServers") {
		t.Fatalf("unexpected guest ICE response: %d %s", rr.Code, rr.Body.String())
	}

	// 3. Invalid signal kind rejected
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/signal",
		strings.NewReader(`{"call_id":"c1","kind":"bogus"}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid kind, got %d", rr.Code)
	}

	// 4. Valid guest signal relays with locked sender name
	ch := liveChat.subscribe()
	defer liveChat.unsubscribe(ch)
	rr = httptest.NewRecorder()
	srv.handlePublicChatAPI(rr, httptest.NewRequest(http.MethodPost, "/api/public/chat/"+tok+"/signal",
		strings.NewReader(`{"call_id":"c1","kind":"ring","video":true,"sender":"Spoof"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 ring, got %d %s", rr.Code, rr.Body.String())
	}
	payload := <-ch
	var ev ChatEvent
	_ = json.Unmarshal(payload, &ev)
	if ev.Type != "call_signal" || ev.RoomID != room.ID || ev.Actor != "Budi" {
		t.Fatalf("unexpected relayed call event: %+v", ev)
	}

	// 5. /r/webrtc.js serves JS asset cleanly
	rr = httptest.NewRecorder()
	srv.handlePublicChatPage(rr, httptest.NewRequest(http.MethodGet, "/r/webrtc.js", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "PortalCall") {
		t.Fatalf("expected 200 webrtc.js, got %d", rr.Code)
	}

	// 6. Owner room signal works
	rr = httptest.NewRecorder()
	srv.handleChatRoomByID(rr, httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(room.ID, 10)+"/signal",
		strings.NewReader(`{"actor":"Dhany","call_id":"c1","kind":"accept"}`)))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 owner accept, got %d %s", rr.Code, rr.Body.String())
	}

	// 7. Ephemeral coturn HMAC-SHA1 credential minting via TURN_URL + TURN_SECRET
	t.Setenv("TURN_URL", "turn:turn.example.com:3478")
	t.Setenv("TURN_SECRET", "super-secret-coturn-key")
	ice := srv.buildICEServers()
	if hasTurn, _ := ice["turn"].(bool); !hasTurn {
		t.Fatalf("expected turn=true with TURN_URL+TURN_SECRET, got %+v", ice)
	}
	rawIce, _ := json.Marshal(ice)
	if !strings.Contains(string(rawIce), "turn:turn.example.com:3478") || strings.Contains(string(rawIce), "super-secret-coturn-key") {
		t.Fatalf("unexpected coturn ICE payload (leaked secret or missing URL): %s", string(rawIce))
	}
}
