package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

type RoomWebhook struct {
	RoomID         int64  `json:"room_id"`
	WebhookURL     string `json:"webhook_url"`
	WebhookMention string `json:"webhook_mention"`
	HasSecret      bool   `json:"has_secret"`
}

func (s *Store) getRoomWebhook(roomID int64) (url, secret, mention string, err error) {
	err = s.db.QueryRow(
		`SELECT COALESCE(webhook_url, ''), COALESCE(webhook_secret, ''), COALESCE(webhook_mention, '') FROM chat_rooms WHERE id = ?`,
		roomID,
	).Scan(&url, &secret, &mention)
	return
}

func (s *Store) setRoomWebhook(roomID int64, rawURL, rawSecret, rawMention string) (RoomWebhook, string, error) {
	u := strings.TrimSpace(rawURL)
	if u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return RoomWebhook{}, "", errors.New("webhook_url must start with http:// or https://")
	}
	mention := strings.TrimSpace(rawMention)
	if len(mention) > 48 {
		mention = mention[:48]
	}
	curURL, curSec, _, err := s.getRoomWebhook(roomID)
	if err != nil {
		return RoomWebhook{}, "", err
	}
	_ = curURL
	sec := strings.TrimSpace(rawSecret)
	generated := ""
	if u != "" && sec == "" {
		if curSec != "" {
			sec = curSec
		} else {
			generated, _ = randomHex(20)
			sec = generated
		}
	}
	if u == "" {
		sec = ""
		mention = ""
	}
	if _, err := s.db.Exec(
		`UPDATE chat_rooms SET webhook_url = ?, webhook_secret = ?, webhook_mention = ? WHERE id = ?`,
		u, sec, mention, roomID,
	); err != nil {
		return RoomWebhook{}, "", err
	}
	return RoomWebhook{
		RoomID:         roomID,
		WebhookURL:     u,
		WebhookMention: mention,
		HasSecret:      sec != "",
	}, generated, nil
}

func signWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// dispatchRoomWebhook fires an async HMAC-signed POST when a NON-BOT message lands in a room
// with a configured webhook_url (and matches webhook_mention if set). Never triggers on bots.
func (srv *Server) dispatchRoomWebhook(msg ChatMessage) {
	if msg.IsBot {
		return
	}
	whURL, whSecret, whMention, err := srv.store.getRoomWebhook(msg.RoomID)
	if err != nil || whURL == "" {
		return
	}
	if whMention != "" && !strings.Contains(strings.ToLower(msg.Body), strings.ToLower(whMention)) {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"event":      "message_created",
		"room_id":    msg.RoomID,
		"message_id": msg.ID,
		"sender":     msg.Sender,
		"body":       msg.Body,
		"created_at": msg.CreatedAt,
	})
	if err != nil {
		return
	}
	go func() {
		client := &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		req, err := http.NewRequest(http.MethodPost, whURL, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Sudut-Event", "message_created")
		if whSecret != "" {
			req.Header.Set("X-Sudut-Signature-256", signWebhookPayload(whSecret, payload))
		}
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("room %d webhook failed: %v", msg.RoomID, err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 {
			log.Printf("room %d webhook returned HTTP %d", msg.RoomID, resp.StatusCode)
		}
	}()
}

func (srv *Server) handleChatRoomWebhook(w http.ResponseWriter, r *http.Request, roomID int64) {
	tok := authTokenFromCtx(r)
	if tok != nil && !tok.hasScope("full") {
		writeErr(w, http.StatusForbidden, "token missing required scope: full")
		return
	}
	switch r.Method {
	case http.MethodGet:
		u, sec, mention, err := srv.store.getRoomWebhook(roomID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "room not found")
			return
		}
		writeJSON(w, http.StatusOK, RoomWebhook{
			RoomID:         roomID,
			WebhookURL:     u,
			WebhookMention: mention,
			HasSecret:      sec != "",
		})
	case http.MethodPut, http.MethodPost:
		var body struct {
			WebhookURL     string `json:"webhook_url"`
			WebhookSecret  string `json:"webhook_secret"`
			WebhookMention string `json:"webhook_mention"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		wh, gen, err := srv.store.setRoomWebhook(roomID, body.WebhookURL, body.WebhookSecret, body.WebhookMention)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		resp := map[string]any{
			"room_id":         wh.RoomID,
			"webhook_url":     wh.WebhookURL,
			"webhook_mention": wh.WebhookMention,
			"has_secret":      wh.HasSecret,
		}
		if gen != "" {
			resp["webhook_secret"] = gen
		}
		writeJSON(w, http.StatusOK, resp)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
