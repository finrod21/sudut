package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestV400BriefingSecretsNotesPollingWebhook(t *testing.T) {
	t.Setenv("PORTAL_VAULT_KEY", "test-vault-master-key-v400")
	srv, _ := newTestServer(t, "testpass")

	mux := http.NewServeMux()
	mux.HandleFunc("/api/briefing", srv.requireAuth(srv.handleBriefing))
	mux.HandleFunc("/api/secrets", srv.requireAuth(srv.handleSecrets))
	mux.HandleFunc("/api/secrets/", srv.requireAuth(srv.handleSecretByHandle))
	mux.HandleFunc("/api/notes", srv.requireScope("notes:read", "notes:write", srv.handleNotes))
	mux.HandleFunc("/api/notes/", srv.requireScope("notes:read", "notes:write", srv.handleNoteByID))
	mux.HandleFunc("/api/chat/rooms/", srv.requireScope("chat:read", "chat:write", srv.handleChatRoomByID))
	mux.HandleFunc("/api/chat/messages", srv.requireScope("chat:read", "chat:write", srv.handleChatMessages))

	rm, err := srv.store.createChatRoom("AI Ops")
	if err != nil {
		t.Fatalf("createChatRoom: %v", err)
	}

	// 1. Create AES-256-GCM encrypted secret clip with handle
	secClip, err := srv.store.createClip(Clip{
		Title:    "Prod API Key",
		Handle:   "Prod_API_Key",
		Content:  "sk-super-secret-value-98765",
		Kind:     "secret",
		IsSecret: true,
	})
	if err != nil {
		t.Fatalf("createClip secret: %v", err)
	}
	if secClip.Handle != "prod_api_key" {
		t.Fatalf("expected normalized handle prod_api_key, got %q", secClip.Handle)
	}
	var rawStored string
	if err := srv.store.db.QueryRow(`SELECT content FROM clips WHERE id = ?`, secClip.ID).Scan(&rawStored); err != nil {
		t.Fatalf("scan raw clip: %v", err)
	}
	if !strings.HasPrefix(rawStored, vaultEncPrefix) || strings.Contains(rawStored, "sk-super-secret-value-98765") {
		t.Fatalf("expected enc:v1 ciphertext at rest, got %q", rawStored)
	}

	// Create tasks, note (human + bot wikilink), debt for briefing + backlinks
	_, _ = srv.store.createTask(Task{Title: "Pay server", DueDate: todayStr(), Priority: "high"})
	alex, _ := srv.store.createPerson(Person{Name: "Alex"})
	_, _ = srv.store.addDebt(Debt{PersonID: alex.ID, Direction: "owed", Amount: 50000, Currency: "IDR"})
	humanNote, err := srv.store.createNote(Note{Title: "Home Lab Architecture", Body: "Main router and nodes.", NoteDate: todayStr()})
	if err != nil {
		t.Fatalf("create human note: %v", err)
	}
	botNote, err := srv.store.createNote(Note{
		Title:     "Daily Wazuh Check",
		Body:      "Reviewed alerts related to [[Home Lab Architecture]] today.",
		NoteDate:  todayStr(),
		CreatedBy: "ai-bot",
	})
	if err != nil {
		t.Fatalf("create bot note: %v", err)
	}

	// Scoped tokens: one without secrets:read / money:read, one with secrets:read
	tokBasic, tokBasicRaw, err := srv.store.createAPITokenWithOptions("ai-bot", "tasks:read,chat:read,chat:write,notes:read,clips:read", strconv.FormatInt(rm.ID, 10), true)
	if err != nil {
		t.Fatalf("create basic token: %v", err)
	}
	_, tokSecRaw, err := srv.store.createAPITokenWithOptions("vault-bot", "secrets:read,chat:write", strconv.FormatInt(rm.ID, 10), true)
	if err != nil {
		t.Fatalf("create vault token: %v", err)
	}
	_ = tokBasic

	req := func(method, target, body, bearer string) *httptest.ResponseRecorder {
		var rdr io.Reader
		if body != "" {
			rdr = bytes.NewBufferString(body)
		}
		r := httptest.NewRequest(method, target, rdr)
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	// 2. Briefing scope filtering
	bw := req(http.MethodGet, "/api/briefing", "", tokBasicRaw)
	if bw.Code != http.StatusOK {
		t.Fatalf("briefing status=%d body=%s", bw.Code, bw.Body.String())
	}
	var briefing map[string]any
	if err := json.Unmarshal(bw.Body.Bytes(), &briefing); err != nil {
		t.Fatalf("unmarshal briefing: %v", err)
	}
	if briefing["tasks_open"] != float64(1) {
		t.Fatalf("expected tasks_open=1, got %+v", briefing)
	}
	if _, hasDebts := briefing["debts_open"]; hasDebts {
		t.Fatalf("briefing leaked debts_open without money:read: %+v", briefing)
	}
	if _, hasDates := briefing["dates_7d"]; hasDates {
		t.Fatalf("briefing leaked dates_7d without people:read: %+v", briefing)
	}

	// 3. Notes author filter & backlinks & GET /api/notes/{id}
	nw := req(http.MethodGet, "/api/notes?author=bot", "", tokBasicRaw)
	if nw.Code != http.StatusOK || !strings.Contains(nw.Body.String(), "Daily Wazuh Check") || strings.Contains(nw.Body.String(), `"id":`+strconv.FormatInt(humanNote.ID, 10)+`,`) {
		t.Fatalf("notes?author=bot failed: %d %s", nw.Code, nw.Body.String())
	}
	blw := req(http.MethodGet, "/api/notes/"+strconv.FormatInt(humanNote.ID, 10)+"/backlinks", "", tokBasicRaw)
	if blw.Code != http.StatusOK || !strings.Contains(blw.Body.String(), strconv.FormatInt(botNote.ID, 10)) {
		t.Fatalf("backlinks failed: %d %s", blw.Code, blw.Body.String())
	}
	gnw := req(http.MethodGet, "/api/notes/"+strconv.FormatInt(botNote.ID, 10), "", tokBasicRaw)
	if gnw.Code != http.StatusOK || !strings.Contains(gnw.Body.String(), "[[Home Lab Architecture]]") {
		t.Fatalf("GET note by id failed: %d %s", gnw.Code, gnw.Body.String())
	}

	// 4. Secret metadata, read gating, burn reveal, and bot-post redaction guard
	smw := req(http.MethodGet, "/api/secrets", "", tokBasicRaw)
	if smw.Code != http.StatusOK || strings.Contains(smw.Body.String(), "sk-super-secret-value-98765") || !strings.Contains(smw.Body.String(), "prod_api_key") {
		t.Fatalf("GET /api/secrets failed: %d %s", smw.Code, smw.Body.String())
	}
	denyW := req(http.MethodGet, "/api/secrets/prod_api_key", "", tokBasicRaw)
	if denyW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without secrets:read, got %d %s", denyW.Code, denyW.Body.String())
	}
	okSecW := req(http.MethodGet, "/api/secrets/prod_api_key", "", tokSecRaw)
	if okSecW.Code != http.StatusOK || !strings.Contains(okSecW.Body.String(), "sk-super-secret-value-98765") {
		t.Fatalf("GET /api/secrets/prod_api_key failed: %d %s", okSecW.Code, okSecW.Body.String())
	}
	revW := req(http.MethodPost, "/api/secrets/prod_api_key/reveal", `{"room_id":`+strconv.FormatInt(rm.ID, 10)+`}`, tokSecRaw)
	if revW.Code != http.StatusCreated || !strings.Contains(revW.Body.String(), "burn_message_id") {
		t.Fatalf("reveal burn bubble failed: %d %s", revW.Code, revW.Body.String())
	}
	// Bot accidentally tries to paste raw secret into chat -> redacted!
	leakW := req(http.MethodPost, "/api/chat/messages", `{"room_id":`+strconv.FormatInt(rm.ID, 10)+`,"sender":"ai-bot","body":"Oops key is sk-super-secret-value-98765"}`, tokBasicRaw)
	if leakW.Code != http.StatusCreated || strings.Contains(leakW.Body.String(), "sk-super-secret-value-98765") || !strings.Contains(leakW.Body.String(), "[REDACTED:prod_api_key]") {
		t.Fatalf("bot secret redaction failed: %d %s", leakW.Code, leakW.Body.String())
	}

	// 5. Outbound HMAC webhook: fires on human @mention, skips bot & non-matching human message
	var mu sync.Mutex
	var gotBodies []string
	var gotSigs []string
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotBodies = append(gotBodies, string(b))
		gotSigs = append(gotSigs, r.Header.Get("X-Sudut-Signature-256"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	whCfg, whSec, err := srv.store.setRoomWebhook(rm.ID, hookSrv.URL, "", "@ai")
	if err != nil || whSec == "" || !whCfg.HasSecret {
		t.Fatalf("setRoomWebhook failed: %+v sec=%q err=%v", whCfg, whSec, err)
	}
	// Human message without @ai -> should NOT trigger webhook
	m1, _ := srv.store.createChatMessageAttributed(rm.ID, "Human", "just chatting", nil, nil, false, false, "")
	srv.dispatchRoomWebhook(m1)
	// Bot message WITH @ai -> should NOT trigger webhook (loop-safe)
	m2, _ := srv.store.createChatMessageAttributed(rm.ID, "Bot", "@ai self echo", nil, nil, false, true, "ai-bot")
	srv.dispatchRoomWebhook(m2)
	// Human message WITH @ai -> MUST trigger webhook with valid HMAC
	m3, _ := srv.store.createChatMessageAttributed(rm.ID, "Human", "Hey @ai summarize today", nil, nil, false, false, "")
	srv.dispatchRoomWebhook(m3)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(gotBodies)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(gotBodies) != 1 {
		t.Fatalf("expected exactly 1 webhook call, got %d (%v)", len(gotBodies), gotBodies)
	}
	if !strings.Contains(gotBodies[0], "Hey @ai summarize today") {
		t.Fatalf("unexpected webhook body: %s", gotBodies[0])
	}
	mac := hmac.New(sha256.New, []byte(whSec))
	mac.Write([]byte(gotBodies[0]))
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSigs[0] != wantSig {
		t.Fatalf("webhook signature mismatch: got %q want %q", gotSigs[0], wantSig)
	}

	// 6. Loop-safe polling: ?since_id=&exclude_bots=1
	pw := req(http.MethodGet, "/api/chat/messages?room_id="+strconv.FormatInt(rm.ID, 10)+"&since_id="+strconv.FormatInt(m1.ID, 10)+"&exclude_bots=1", "", tokBasicRaw)
	if pw.Code != http.StatusOK {
		t.Fatalf("since_id poll failed: %d %s", pw.Code, pw.Body.String())
	}
	var polled []ChatMessage
	if err := json.Unmarshal(pw.Body.Bytes(), &polled); err != nil {
		t.Fatalf("unmarshal polled: %v", err)
	}
	if len(polled) != 1 || polled[0].ID != m3.ID {
		t.Fatalf("expected only m3 (%d), got %+v", m3.ID, polled)
	}
}
