package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type callSignalPayload struct {
	CallID    string          `json:"call_id"`
	Kind      string          `json:"kind"` // ring, accept, decline, offer, answer, ice, hangup
	Video     bool            `json:"video,omitempty"`
	Alert     bool            `json:"alert,omitempty"`
	Severity  string          `json:"severity,omitempty"`
	Title     string          `json:"title,omitempty"`
	MsgID     int64           `json:"msg_id,omitempty"`
	SDP       json.RawMessage `json:"sdp,omitempty"`
	Candidate json.RawMessage `json:"candidate,omitempty"`
}

func validCallKind(k string) bool {
	switch k {
	case "ring", "accept", "decline", "offer", "answer", "ice", "hangup":
		return true
	default:
		return false
	}
}

func (srv *Server) buildICEServers() map[string]any {
	fallback := []map[string]any{
		{"urls": []string{"stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"}},
	}

	keyID := strings.TrimSpace(os.Getenv("CF_TURN_KEY_ID"))
	if keyID == "" {
		keyID, _ = srv.store.getSetting("cf_turn_key_id")
	}
	apiTok := strings.TrimSpace(os.Getenv("CF_TURN_API_TOKEN"))
	if apiTok == "" {
		apiTok, _ = srv.store.getSetting("cf_turn_api_token")
	}

	// Ephemeral coturn HMAC-SHA1 credentials (TURN_URL + TURN_SECRET env vars)
	if keyID == "" || apiTok == "" {
		envTurnURL := strings.TrimSpace(os.Getenv("TURN_URL"))
		envTurnSecret := strings.TrimSpace(os.Getenv("TURN_SECRET"))
		if envTurnURL != "" && envTurnSecret != "" {
			user := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + ":sudut"
			mac := hmac.New(sha1.New, []byte(envTurnSecret))
			mac.Write([]byte(user))
			pass := base64.StdEncoding.EncodeToString(mac.Sum(nil))
			entry := map[string]any{
				"urls":       []string{envTurnURL},
				"username":   user,
				"credential": pass,
			}
			return map[string]any{"iceServers": append(fallback, entry), "turn": true}
		}
	}

	// Custom static TURN fallback if configured
	if keyID == "" || apiTok == "" {
		tURL, _ := srv.store.getSetting("turn_url")
		tUser, _ := srv.store.getSetting("turn_user")
		tPass, _ := srv.store.getSetting("turn_pass")
		if strings.TrimSpace(tURL) != "" {
			entry := map[string]any{"urls": []string{strings.TrimSpace(tURL)}}
			if tUser != "" {
				entry["username"] = tUser
			}
			if tPass != "" {
				entry["credential"] = tPass
			}
			return map[string]any{"iceServers": append(fallback, entry), "turn": true}
		}
		return map[string]any{"iceServers": fallback, "turn": false}
	}

	// Fetch short-lived ephemeral TURN credentials from Cloudflare Realtime TURN
	endpoint := "https://rtc.live.cloudflare.com/v1/turn/keys/" + keyID + "/credentials/generate-ice-servers"
	reqBody := bytes.NewReader([]byte(`{"ttl":3600}`))
	req, err := http.NewRequest(http.MethodPost, endpoint, reqBody)
	if err != nil {
		return map[string]any{"iceServers": fallback, "turn": false}
	}
	req.Header.Set("Authorization", "Bearer "+apiTok)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return map[string]any{"iceServers": fallback, "turn": false}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return map[string]any{"iceServers": fallback, "turn": false}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if err != nil {
		return map[string]any{"iceServers": fallback, "turn": false}
	}
	var cf struct {
		IceServers any `json:"iceServers"`
	}
	if json.Unmarshal(raw, &cf) != nil || cf.IceServers == nil {
		return map[string]any{"iceServers": fallback, "turn": false}
	}
	// Accept either object or array format returned by Cloudflare
	var servers []any
	switch v := cf.IceServers.(type) {
	case []any:
		servers = v
	default:
		servers = []any{v}
	}
	return map[string]any{"iceServers": servers, "turn": true}
}

func (srv *Server) handleChatICE(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, srv.buildICEServers())
}

func (srv *Server) publishCallSignal(roomID int64, roomName, actor string, isGuest bool, r *http.Request, w http.ResponseWriter) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var body callSignalPayload
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid signal JSON")
		return
	}
	if !validCallKind(body.Kind) {
		writeErr(w, http.StatusBadRequest, "invalid signal kind")
		return
	}
	sigBytes, err := json.Marshal(body)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "marshal failed")
		return
	}
	liveChat.publish(ChatEvent{
		Type:   "call_signal",
		RoomID: roomID,
		Actor:  actor,
		Signal: sigBytes,
	})
	if !isGuest {
		go srv.relayPeerCallSignal(roomID, actor, sigBytes)
	}
	if isGuest && body.Kind == "ring" {
		mode := "voice"
		if body.Video {
			mode = "video"
		}
		srv.sendPushAsync("📞 "+actor+" is calling…", "Incoming "+mode+" call in #"+roomName, "/?tab=chat&room="+strconv.FormatInt(roomID, 10))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
