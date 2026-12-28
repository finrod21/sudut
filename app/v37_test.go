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

func TestAILimitConfigAndWindow(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/limits/config", srv.requireAuth(srv.handleLimitConfig))
	mux.HandleFunc("/api/limits/five-hour", srv.requireAuth(srv.handleLimitFiveHour))
	cookie := loginCookie(t, mux, "pass123")

	req := httptest.NewRequest(http.MethodPut, "/api/limits/config", strings.NewReader(`{"provider":"ChatGPT","window_hours":3}`))
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("config failed: %d %s", rr.Code, rr.Body.String())
	}
	var st LimitsState
	_ = json.Unmarshal(rr.Body.Bytes(), &st)
	if st.Provider != "ChatGPT" || st.WindowHours != 3 {
		t.Fatalf("unexpected config state: %+v", st)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/api/limits/five-hour", strings.NewReader(`{"action":"start"}`))
	req2.AddCookie(cookie)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("start failed: %d %s", rr2.Code, rr2.Body.String())
	}
	var st2 LimitsState
	_ = json.Unmarshal(rr2.Body.Bytes(), &st2)
	started, _ := time.Parse(time.RFC3339, st2.FiveHourStartedAt)
	reset, _ := time.Parse(time.RFC3339, st2.FiveHourResetAt)
	if diff := reset.Sub(started); diff != 3*time.Hour {
		t.Fatalf("expected 3h window, got %v", diff)
	}
}

func TestPersonDMAndChatRoomLink(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/people/", srv.requireAuth(srv.handlePersonByID))
	cookie := loginCookie(t, mux, "pass123")

	p, err := srv.store.createPerson(Person{Name: "Budi Santoso", Relation: "friend"})
	if err != nil {
		t.Fatalf("createPerson: %v", err)
	}
	if p.ChatRoomID != nil {
		t.Fatalf("expected no linked room initially")
	}

	// First call creates DM room
	req := httptest.NewRequest(http.MethodPost, "/api/people/"+strconv.FormatInt(p.ID, 10)+"/dm", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d %s", rr.Code, rr.Body.String())
	}
	var out1 struct {
		RoomID  int64 `json:"room_id"`
		Created bool  `json:"created"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out1)
	if out1.RoomID == 0 || !out1.Created {
		t.Fatalf("unexpected dm response: %+v", out1)
	}

	// Second call reuses existing DM room
	req2 := httptest.NewRequest(http.MethodPost, "/api/people/"+strconv.FormatInt(p.ID, 10)+"/dm", nil)
	req2.AddCookie(cookie)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("expected 200 reuse, got %d %s", rr2.Code, rr2.Body.String())
	}
	var out2 struct {
		RoomID  int64 `json:"room_id"`
		Created bool  `json:"created"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &out2)
	if out2.RoomID != out1.RoomID || out2.Created {
		t.Fatalf("expected same room reused, got %+v vs %+v", out1, out2)
	}

	// listPeople reflects chat_room_id
	got, err := srv.store.getPerson(p.ID)
	if err != nil || got.ChatRoomID == nil || *got.ChatRoomID != out1.RoomID {
		t.Fatalf("expected person chat_room_id=%d, got %+v", out1.RoomID, got.ChatRoomID)
	}
}

func TestChatRoomArchive(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/chat/rooms/", srv.requireAuth(srv.handleChatRoomShares))
	cookie := loginCookie(t, mux, "pass123")

	rm, err := srv.store.createChatRoom("Old Stuff")
	if err != nil {
		t.Fatalf("createChatRoom: %v", err)
	}
	if rm.Archived {
		t.Fatalf("new room should not be archived")
	}

	req := httptest.NewRequest(http.MethodPatch, "/api/chat/rooms/"+strconv.FormatInt(rm.ID, 10), strings.NewReader(`{"archived":true}`))
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("archive failed: %d %s", rr.Code, rr.Body.String())
	}
	rooms, _ := srv.store.listChatRooms()
	found := false
	for _, r := range rooms {
		if r.ID == rm.ID {
			found = true
			if !r.Archived {
				t.Fatalf("expected room %d to be archived", rm.ID)
			}
		}
	}
	if !found {
		t.Fatalf("room %d missing from listChatRooms", rm.ID)
	}

	req2 := httptest.NewRequest(http.MethodPatch, "/api/chat/rooms/"+strconv.FormatInt(rm.ID, 10), strings.NewReader(`{"archived":false}`))
	req2.AddCookie(cookie)
	rr2 := httptest.NewRecorder()
	mux.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("unarchive failed: %d %s", rr2.Code, rr2.Body.String())
	}
	rooms2, _ := srv.store.listChatRooms()
	for _, r := range rooms2 {
		if r.ID == rm.ID && r.Archived {
			t.Fatalf("expected room %d to be unarchived", rm.ID)
		}
	}
}

func TestPeerReadReceiptAndPersistence(t *testing.T) {
	srvA, _ := newPeerHTTPNode(t, "Alice")
	srvB, _ := newPeerHTTPNode(t, "Bob")

	// Pair A -> B
	rrInv := httptest.NewRecorder()
	srvA.handlePeerInvite(rrInv, httptest.NewRequest(http.MethodPost, "/api/peers/invite", strings.NewReader(`{}`)))
	var inv struct {
		PairCode string `json:"pair_code"`
	}
	if err := json.Unmarshal(rrInv.Body.Bytes(), &inv); err != nil || inv.PairCode == "" {
		t.Fatalf("invite failed: %d %s", rrInv.Code, rrInv.Body.String())
	}
	pairBody, _ := json.Marshal(map[string]string{"pair_code": inv.PairCode})
	rrPair := httptest.NewRecorder()
	srvB.handlePeerPair(rrPair, httptest.NewRequest(http.MethodPost, "/api/peers/pair", bytes.NewReader(pairBody)))
	if rrPair.Code != http.StatusCreated {
		t.Fatalf("pair failed: %d %s", rrPair.Code, rrPair.Body.String())
	}

	peersA, _ := srvA.store.listPeers()
	peersB, _ := srvB.store.listPeers()
	roomA := *peersA[0].RoomID
	roomB := *peersB[0].RoomID

	// A sends a message to B
	msgA, err := srvA.store.createChatMessageFull(roomA, "Alice", "hello Bob", nil, nil, false)
	if err != nil {
		t.Fatalf("createChatMessageFull: %v", err)
	}
	srvA.enqueuePeerMessage(msgA)

	// Wait for B to receive it
	var msgBID int64
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		msgsB, _ := srvB.store.listChatMessages(roomB, "", false, 0, 10)
		for _, m := range msgsB {
			if m.Body == "hello Bob" {
				msgBID = m.ID
				break
			}
		}
		if msgBID > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if msgBID == 0 {
		t.Fatalf("node B never received message from A")
	}

	// B marks the message as read via API
	muxB := http.NewServeMux()
	muxB.HandleFunc("/api/auth/login", srvB.handleLogin)
	muxB.HandleFunc("/api/chat/rooms/", srvB.requireAuth(srvB.handleChatRoomShares))
	cookieB := loginCookie(t, muxB, "pass123")
	readBody, _ := json.Marshal(map[string]any{"actor": "Bob", "last_read_id": msgBID})
	reqRead := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(roomB, 10)+"/read", bytes.NewReader(readBody))
	reqRead.Header.Set("Content-Type", "application/json")
	reqRead.AddCookie(cookieB)
	rrRead := httptest.NewRecorder()
	muxB.ServeHTTP(rrRead, reqRead)
	if rrRead.Code != http.StatusOK {
		t.Fatalf("read on B failed: %d %s", rrRead.Code, rrRead.Body.String())
	}

	// Wait for A's SQLite chat_read_state to receive Bob's relayed read receipt mapped to msgA.ID
	var dbReadID int64
	deadlineA := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadlineA) {
		_ = srvA.store.db.QueryRow(`SELECT COALESCE(last_read_id, 0) FROM chat_read_state WHERE room_id = ? AND LOWER(actor) = 'bob'`, roomA).Scan(&dbReadID)
		if dbReadID >= msgA.ID {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if dbReadID < msgA.ID {
		t.Fatalf("expected Bob's relayed read receipt in node A SQLite for msg %d, got %d", msgA.ID, dbReadID)
	}

	// Simulate server restart: clear in-memory map and verify getRoomReadStateDB reloads from SQLite
	roomReadMu.Lock()
	roomReadState = map[int64]map[string]int64{}
	roomReadMu.Unlock()
	persisted := srvA.store.getRoomReadStateDB(roomA)
	if persisted["Bob"] < msgA.ID {
		t.Fatalf("expected persisted read receipt >= %d after restart, got %+v", msgA.ID, persisted)
	}
}
