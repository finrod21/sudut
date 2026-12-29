package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type alertRingKey struct {
	roomID int64
	sender string
}

var (
	alertRingMu   sync.Mutex
	alertRingLast = map[alertRingKey]time.Time{}
)

func alertRingCooldown() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("PORTAL_ALERT_RING_COOLDOWN_SEC")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 30 * time.Second
}

// checkAlertRingCooldown atomically allows or suppresses ringing for (roomID, sender).
// Returns (allowed, remainingSeconds).
func checkAlertRingCooldown(roomID int64, sender string, now time.Time, cd time.Duration) (bool, int) {
	if cd <= 0 {
		return true, 0
	}
	key := alertRingKey{roomID: roomID, sender: strings.ToLower(strings.TrimSpace(sender))}
	alertRingMu.Lock()
	defer alertRingMu.Unlock()
	if last, ok := alertRingLast[key]; ok {
		if rem := cd - now.Sub(last); rem > 0 {
			secs := int(rem.Seconds())
			if rem%time.Second != 0 {
				secs++
			}
			return false, secs
		}
	}
	alertRingLast[key] = now
	return true, 0
}

func resetAlertCooldowns() {
	alertRingMu.Lock()
	alertRingLast = map[alertRingKey]time.Time{}
	alertRingMu.Unlock()
}

func normalizeAlertSeverity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "info", "low":
		return "info"
	case "urgent", "critical", "high":
		return "urgent"
	default:
		return "warn"
	}
}

func alertBadgePrefix(severity string) string {
	switch severity {
	case "urgent":
		return "🚨 [URGENT]"
	case "info":
		return "ℹ️ [INFO]"
	default:
		return "⚠️ [WARN]"
	}
}

// handleChatRoomAlert lets bots, monitoring tools (e.g. Wazuh), or AI agents post an alert
// to a room and optionally ring the owner's device like an incoming call.
// Auth: normal Bearer API token (ptl_...) or owner session cookie.
func (srv *Server) handleChatRoomAlert(w http.ResponseWriter, r *http.Request, roomID int64) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var rmName string
	if err := srv.store.db.QueryRow(`SELECT name FROM chat_rooms WHERE id = ?`, roomID).Scan(&rmName); err != nil {
		writeErr(w, http.StatusNotFound, "room not found")
		return
	}
	var req struct {
		Sender   string `json:"sender"`
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"` // info | warn | urgent
		Ring     *bool  `json:"ring"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" {
		writeErr(w, http.StatusBadRequest, "body is required")
		return
	}
	if len(body) > 4000 {
		body = body[:4000]
	}
	sender := cleanGuestName(req.Sender)
	if sender == "" {
		sender = "Agent"
	}
	if len(sender) > 48 {
		sender = sender[:48]
	}
	title := strings.TrimSpace(req.Title)
	if len(title) > 120 {
		title = title[:120]
	}
	severity := normalizeAlertSeverity(req.Severity)
	wantRing := severity == "urgent"
	if req.Ring != nil {
		wantRing = *req.Ring
	}

	prefix := alertBadgePrefix(severity)
	msgBody := prefix
	if title != "" {
		msgBody += " " + title + "\n" + body
	} else {
		msgBody += " " + body
	}

	tok := authTokenFromCtx(r)
	isBot := true
	actorTok := ""
	if tok != nil {
		isBot = tok.IsBot
		actorTok = tok.Name
	}
	if isBot {
		msgBody, _ = srv.store.redactKnownSecrets(msgBody)
	}
	msg, err := srv.store.createChatMessageAttributed(roomID, sender, msgBody, nil, nil, false, isBot, actorTok)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	srv.store.recordAgentAudit(tok, "chat_alert", "chat_room", roomID)
	liveChat.publish(ChatEvent{Type: "message_created", RoomID: roomID, ID: msg.ID, Message: &msg})
	srv.enqueuePeerMessage(msg)

	pushTitle := prefix + " " + sender
	pushBody := body
	if title != "" {
		pushBody = title + " — " + body
	}
	if len(pushBody) > 180 {
		pushBody = pushBody[:180]
	}
	srv.sendPushAsync(pushTitle, pushBody, "/?tab=chat&room="+strconv.FormatInt(roomID, 10))

	ringed := false
	cooldownSec := 0
	if wantRing {
		var ok bool
		ok, cooldownSec = checkAlertRingCooldown(roomID, sender, time.Now(), alertRingCooldown())
		if ok {
			ringed = true
			evTitle := title
			if evTitle == "" {
				evTitle = body
				if len(evTitle) > 120 {
					evTitle = evTitle[:120]
				}
			}
			cid, _ := randomHex(6)
			sigBytes, _ := json.Marshal(callSignalPayload{
				CallID:   "a_" + cid,
				Kind:     "ring",
				Alert:    true,
				Severity: severity,
				Title:    evTitle,
				MsgID:    msg.ID,
			})
			liveChat.publish(ChatEvent{
				Type:   "call_signal",
				RoomID: roomID,
				Actor:  sender,
				Signal: sigBytes,
			})
			go srv.relayPeerCallSignal(roomID, sender, sigBytes)
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"ok":           true,
		"id":           msg.ID,
		"room_id":      roomID,
		"room":         rmName,
		"severity":     severity,
		"ringed":       ringed,
		"cooldown_sec": cooldownSec,
		"message":      msg,
	})
}
