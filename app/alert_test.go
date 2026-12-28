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

func TestBotAlertAndRingCooldown(t *testing.T) {
	resetAlertCooldowns()
	t.Setenv("PORTAL_ALERT_RING_COOLDOWN_SEC", "30")

	srv, _ := newTestServer(t, "pass123")
	room, err := srv.store.createChatRoom("Alerts")
	if err != nil {
		t.Fatalf("create room: %v", err)
	}
	_, rawTok, err := srv.store.createAPIToken("Wazuh-Bot")
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/chat/rooms/", srv.requireAuth(srv.handleChatRoomShares))

	ch := liveChat.subscribe()
	defer liveChat.unsubscribe(ch)

	postAlert := func(roomID int64, auth string, body map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(http.MethodPost, "/api/chat/rooms/"+strconv.FormatInt(roomID, 10)+"/alert", strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, r)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// 0. Unauthenticated request is rejected with 401
	if c, _ := postAlert(room.ID, "", map[string]any{"body": "hi"}); c != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", c)
	}

	bearer := "Bearer " + rawTok

	// 1. Urgent alert rings immediately and publishes both message_created and alert call_signal
	code, out := postAlert(room.ID, bearer, map[string]any{
		"sender":   "Wazuh-Agent",
		"title":    "SSH brute force",
		"body":     "42 failed logins on web-01",
		"severity": "urgent",
	})
	if code != http.StatusCreated || out["ringed"] != true || out["severity"] != "urgent" {
		t.Fatalf("expected urgent ringed=true, got %d %+v", code, out)
	}
	gotMsg, gotRing := false, false
	deadline := time.After(2 * time.Second)
	for !gotMsg || !gotRing {
		select {
		case raw := <-ch:
			var ev ChatEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				continue
			}
			if ev.Type == "message_created" && ev.RoomID == room.ID && ev.Message != nil && strings.Contains(ev.Message.Body, "[URGENT]") {
				gotMsg = true
			}
			if ev.Type == "call_signal" && ev.RoomID == room.ID && ev.Actor == "Wazuh-Agent" {
				var sig callSignalPayload
				_ = json.Unmarshal(ev.Signal, &sig)
				if sig.Kind == "ring" && sig.Alert && sig.Severity == "urgent" && sig.Title == "SSH brute force" {
					gotRing = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for SSE events (msg=%v ring=%v)", gotMsg, gotRing)
		}
	}

	// 2. Immediate repeat alert from same sender is saved, but ring is suppressed by cooldown
	code2, out2 := postAlert(room.ID, bearer, map[string]any{
		"sender":   "Wazuh-Agent",
		"body":     "second alert right away",
		"severity": "urgent",
	})
	if code2 != http.StatusCreated || out2["ringed"] != false || int(out2["cooldown_sec"].(float64)) <= 0 {
		t.Fatalf("expected cooldown suppression, got %d %+v", code2, out2)
	}

	// 3. Info alert defaults to ringed=false
	code3, out3 := postAlert(room.ID, bearer, map[string]any{
		"sender":   "Backup-Bot",
		"body":     "nightly snapshot ok",
		"severity": "info",
	})
	if code3 != http.StatusCreated || out3["ringed"] != false {
		t.Fatalf("expected info ringed=false, got %d %+v", code3, out3)
	}

	// 4. Missing body -> 400; missing room -> 404
	if c, _ := postAlert(room.ID, bearer, map[string]any{"sender": "Bot"}); c != http.StatusBadRequest {
		t.Fatalf("expected 400 on empty body, got %d", c)
	}
	if c, _ := postAlert(999999, bearer, map[string]any{"body": "ghost room"}); c != http.StatusNotFound {
		t.Fatalf("expected 404 on missing room, got %d", c)
	}

	msgs, _ := srv.store.listChatMessages(room.ID, "", false, 0, 20)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 alert messages saved, got %d", len(msgs))
	}
}
