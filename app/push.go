package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

type pushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
}

func (srv *Server) ensureVAPIDKeys() (pub, priv string, err error) {
	pub, _ = srv.store.getSetting("vapid_public")
	priv, _ = srv.store.getSetting("vapid_private")
	if strings.TrimSpace(pub) != "" && strings.TrimSpace(priv) != "" {
		return pub, priv, nil
	}
	priv, pub, err = webpush.GenerateVAPIDKeys()
	if err != nil {
		return "", "", err
	}
	if err := srv.store.setSetting("vapid_public", pub); err != nil {
		return "", "", err
	}
	if err := srv.store.setSetting("vapid_private", priv); err != nil {
		return "", "", err
	}
	return pub, priv, nil
}

func (srv *Server) handlePushPublicKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	pub, _, err := srv.ensureVAPIDKeys()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var count int
	_ = srv.store.db.QueryRow(`SELECT COUNT(*) FROM push_subs`).Scan(&count)
	writeJSON(w, http.StatusOK, map[string]any{
		"public_key": pub,
		"sub_count":  count,
	})
}

func (srv *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var body struct {
			Endpoint string `json:"endpoint"`
			Keys     struct {
				P256dh string `json:"p256dh"`
				Auth   string `json:"auth"`
			} `json:"keys"`
			Label string `json:"label"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		ep := strings.TrimSpace(body.Endpoint)
		if !strings.HasPrefix(ep, "https://") || body.Keys.P256dh == "" || body.Keys.Auth == "" {
			writeErr(w, http.StatusBadRequest, "invalid push subscription")
			return
		}
		label := cleanField(body.Label, 64)
		_, err := srv.store.db.Exec(`
			INSERT INTO push_subs (endpoint, p256dh, auth, label, created_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(endpoint) DO UPDATE SET p256dh=excluded.p256dh, auth=excluded.auth, label=excluded.label`,
			ep, body.Keys.P256dh, body.Keys.Auth, label, nowISO(),
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	case http.MethodDelete:
		var body struct {
			Endpoint string `json:"endpoint"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		_, _ = srv.store.db.Exec(`DELETE FROM push_subs WHERE endpoint = ?`, strings.TrimSpace(body.Endpoint))
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	sent := srv.sendPushSync("Sudut", "Push notifications are working! 🎉", "/?tab=chat")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sent": sent})
}

func (srv *Server) sendPushAsync(title, body, url string) {
	go func() {
		srv.sendPushSync(title, body, url)
	}()
}

func (srv *Server) sendPushSync(title, body, url string) int {
	pub, priv, err := srv.ensureVAPIDKeys()
	if err != nil {
		return 0
	}
	rows, err := srv.store.db.Query(`SELECT endpoint, p256dh, auth FROM push_subs`)
	if err != nil {
		return 0
	}
	type subRow struct {
		ep, p256, auth string
	}
	var subs []subRow
	for rows.Next() {
		var sr subRow
		if rows.Scan(&sr.ep, &sr.p256, &sr.auth) == nil {
			subs = append(subs, sr)
		}
	}
	_ = rows.Close()
	if len(subs) == 0 {
		return 0
	}
	if tr := []rune(title); len(tr) > 80 {
		title = string(tr[:80]) + "…"
	}
	if br := []rune(body); len(br) > 240 {
		body = string(br[:240]) + "…"
	}
	msgBytes, err := json.Marshal(pushPayload{Title: title, Body: body, URL: url})
	if err != nil {
		return 0
	}
	// Keep RecordSize <= 2048 so base64-encoded ciphertext stays well under
	// Mozilla Autopush's constrained-device limit (default 4096 causes HTTP 413).
	recordSize := uint32(len(msgBytes) + 128)
	if recordSize < 512 {
		recordSize = 512
	}
	if recordSize > 2048 {
		recordSize = 2048
	}
	client := &http.Client{Timeout: 8 * time.Second}
	subscriber := "mailto:admin@localhost"
	if srv.publicURL != "" {
		subscriber = srv.publicURL
	}
	sent := 0
	for _, sr := range subs {
		sub := &webpush.Subscription{
			Endpoint: sr.ep,
			Keys:     webpush.Keys{P256dh: sr.p256, Auth: sr.auth},
		}
		resp, err := webpush.SendNotification(msgBytes, sub, &webpush.Options{
			Subscriber:      subscriber,
			VAPIDPublicKey:  pub,
			VAPIDPrivateKey: priv,
			RecordSize:      recordSize,
			Urgency:         webpush.UrgencyHigh,
			TTL:             300,
			HTTPClient:      client,
		})
		if err != nil {
			log.Printf("webpush send err: %v", err)
			continue
		}
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			_ = resp.Body.Close()
			log.Printf("webpush HTTP %d — removing stale subscription", resp.StatusCode)
			_, _ = srv.store.db.Exec(`DELETE FROM push_subs WHERE endpoint = ?`, sr.ep)
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			_ = resp.Body.Close()
			sent++
			continue
		}
		errSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		host := sr.ep
		if idx := strings.Index(host, "://"); idx >= 0 {
			rest := host[idx+3:]
			if slash := strings.IndexByte(rest, '/'); slash >= 0 {
				host = rest[:slash]
			} else {
				host = rest
			}
		}
		log.Printf("webpush HTTP %d from %s: %s", resp.StatusCode, host, strings.TrimSpace(string(errSnippet)))
	}
	return sent
}
