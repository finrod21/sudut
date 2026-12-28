package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func newPeerHTTPNode(t *testing.T, owner string) (*Server, *httptest.Server) {
	t.Helper()
	srv, _ := newTestServer(t, "pass123")
	_ = srv.store.setSetting("owner", owner)
	_, _ = srv.store.db.Exec(
		`INSERT INTO card_shares (token_hash, display_name, bio, birthday, likes, dislikes, show_wishlist, hide_reserver, pass_hash, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, ?, 1, 1, '', '', 0, ?)`,
		hashShareToken(owner+"cardtoken123456"), owner, owner+" bio", "1999-11-26", "coffee", "bugs", nowISO(),
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/public/chat/peer/", srv.handlePublicPeerAPI)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	srv.publicURL = ts.URL
	return srv, ts
}

func TestTwoNodeSudutPeeringAndIdempotency(t *testing.T) {
	nodeA, _ := newPeerHTTPNode(t, "Alice")
	nodeB, _ := newPeerHTTPNode(t, "Budi")

	// 1. Node A creates pairing code
	rr := httptest.NewRecorder()
	nodeA.handlePeerInvite(rr, httptest.NewRequest(http.MethodPost, "/api/peers/invite", strings.NewReader(`{}`)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("invite failed: %d %s", rr.Code, rr.Body.String())
	}
	var inv struct {
		PeerID   int64  `json:"peer_id"`
		PairCode string `json:"pair_code"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &inv)
	if !strings.HasPrefix(inv.PairCode, peerPairPrefix) {
		t.Fatalf("unexpected pair code: %s", inv.PairCode)
	}

	// 2. Node B pairs with Node A using the code
	pairBody, _ := json.Marshal(map[string]string{"pair_code": inv.PairCode})
	rr = httptest.NewRecorder()
	nodeB.handlePeerPair(rr, httptest.NewRequest(http.MethodPost, "/api/peers/pair", bytes.NewReader(pairBody)))
	if rr.Code != http.StatusCreated {
		t.Fatalf("pair failed: %d %s", rr.Code, rr.Body.String())
	}

	// Confirm both sides are active with linked rooms & People entries
	peersA, _ := nodeA.store.listPeers()
	peersB, _ := nodeB.store.listPeers()
	if len(peersA) != 1 || peersA[0].Status != "active" || peersA[0].RoomID == nil || peersA[0].Name != "Budi" {
		t.Fatalf("unexpected Node A peer: %+v", peersA)
	}
	if len(peersB) != 1 || peersB[0].Status != "active" || peersB[0].RoomID == nil || peersB[0].Name != "Alice" {
		t.Fatalf("unexpected Node B peer: %+v", peersB)
	}

	// 3. Alice sends DM in her Peer: Budi room with empty sender -> defaults to owner "Alice" (never "Me")
	msgA, err := nodeA.store.createChatMessage(*peersA[0].RoomID, "", "hello from node A!", nil)
	if err != nil {
		t.Fatal(err)
	}
	if msgA.Sender != "Alice" {
		t.Fatalf("expected default sender 'Alice', got %q", msgA.Sender)
	}
	nodeA.enqueuePeerMessage(msgA)
	// Trigger synchronous retry to avoid race in unit test
	time.Sleep(50 * time.Millisecond)
	nodeA.store.retryPeerOutbox(nodeA)

	msgsB, err := nodeB.store.listChatMessages(*peersB[0].RoomID, "", false, 0, 20)
	if err != nil || len(msgsB) != 1 || msgsB[0].Body != "hello from node A!" || msgsB[0].Sender != "Alice" {
		t.Fatalf("expected peer message from 'Alice' on Node B, got %+v err=%v", msgsB, err)
	}

	// 4. Verify HMAC rejection & clock-skew rejection & idempotent duplicate delivery
	recB, _ := nodeB.store.lookupPeerByID(peersB[0].ID)
	recA, _ := nodeA.store.lookupPeerByID(peersA[0].ID)
	dupPayload := []byte(`{"event_uuid":"dup-test-1","kind":"message","sender":"Alice","body":"once only"}`)
	badReq := httptest.NewRequest(http.MethodPost, "/api/public/chat/peer/"+recA.RemoteToken+"/inbox", bytes.NewReader(dupPayload))
	badReq.Header.Set("X-Sudut-Time", strconv.FormatInt(time.Now().Unix(), 10))
	badReq.Header.Set("X-Sudut-Sig", "sha256=deadbeef")
	rr = httptest.NewRecorder()
	nodeB.handlePublicPeerAPI(rr, badReq)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 bad signature, got %d", rr.Code)
	}

	staleTS := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
	staleReq := httptest.NewRequest(http.MethodPost, "/api/public/chat/peer/"+recA.RemoteToken+"/inbox", bytes.NewReader(dupPayload))
	staleReq.Header.Set("X-Sudut-Time", staleTS)
	staleReq.Header.Set("X-Sudut-Sig", signPeerBody(recB.SharedSecret, staleTS, dupPayload))
	rr = httptest.NewRecorder()
	nodeB.handlePublicPeerAPI(rr, staleReq)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 stale timestamp, got %d", rr.Code)
	}

	// Valid delivery twice -> only 1 message saved
	for i := 0; i < 2; i++ {
		code, _, err := nodeA.postSignedPeer(recA.RemoteURL, "/api/public/chat/peer/"+recA.RemoteToken+"/inbox", recA.SharedSecret, dupPayload)
		if err != nil || (code != 200 && code != 201) {
			t.Fatalf("signed inbox call %d failed: %d %v", i, code, err)
		}
	}
	msgsB, _ = nodeB.store.listChatMessages(*peersB[0].RoomID, "", false, 0, 20)
	if len(msgsB) != 2 {
		t.Fatalf("expected exactly 2 messages after idempotent retry, got %d", len(msgsB))
	}

	// 5. Profile card sync updates friend's likes on Node B
	_, _ = nodeA.store.db.Exec(`UPDATE card_shares SET likes = 'matcha & go' WHERE display_name = 'Alice'`)
	if err := nodeA.enqueuePeerCardSync(peersA[0].ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	nodeA.store.retryPeerOutbox(nodeA)
	var likesB string
	_ = nodeB.store.db.QueryRow(`SELECT likes FROM people WHERE id = ?`, *peersB[0].PersonID).Scan(&likesB)
	if likesB != "matcha & go" {
		t.Fatalf("expected synced likes on Node B People row, got %q", likesB)
	}

	// 6. Cross-node WebRTC call_signal relays Node A -> Node B liveChat
	chB := liveChat.subscribe()
	defer liveChat.unsubscribe(chB)
	sigReq := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(*peersA[0].RoomID, 10)+"/signal",
		strings.NewReader(`{"call_id":"peer-call-1","kind":"ring","video":true}`))
	rr = httptest.NewRecorder()
	nodeA.publishCallSignal(*peersA[0].RoomID, "Peer: Budi", "Alice", false, sigReq, rr)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 peer call signal, got %d %s", rr.Code, rr.Body.String())
	}
	gotPeerRing := false
	deadline := time.After(2 * time.Second)
	for !gotPeerRing {
		select {
		case raw := <-chB:
			var ev ChatEvent
			if json.Unmarshal(raw, &ev) == nil && ev.Type == "call_signal" && ev.RoomID == *peersB[0].RoomID && ev.Actor == "Alice" {
				gotPeerRing = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for cross-node call_signal on Node B")
		}
	}
}
