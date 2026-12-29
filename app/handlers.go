package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "portal_session"
	maxUploadBytes    = 200 << 20 // 200 MB streamed straight to ext4 HDD
)

type Server struct {
	store     *Store
	startedAt time.Time
	envHash   []byte
	publicURL string
	signupURL string
	mu        sync.Mutex
	failures  map[string][]time.Time
}

func (srv *Server) activePassHash() []byte {
	if dbHash, ok := srv.store.getSetting("password_hash"); ok && strings.TrimSpace(dbHash) != "" {
		return []byte(dbHash)
	}
	return srv.envHash
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	return dec.Decode(dst)
}

func (srv *Server) clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	if host == "127.0.0.1" || host == "::1" {
		if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
			return cf
		}
	}
	return host
}

func (srv *Server) rateLimited(ip string) bool {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	cutoff := time.Now().Add(-5 * time.Minute)
	var kept []time.Time
	for _, t := range srv.failures[ip] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	srv.failures[ip] = kept
	return len(kept) >= 8
}

func (srv *Server) recordFailure(ip string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	srv.failures[ip] = append(srv.failures[ip], time.Now())
}

func (srv *Server) clearFailures(ip string) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	delete(srv.failures, ip)
}

type authCtxKey struct{}

type authPrincipal struct {
	kind  string // "session" or "token"
	token *APIToken
}

func (srv *Server) resolveAuth(r *http.Request) authPrincipal {
	if c, err := r.Cookie(sessionCookieName); err == nil && srv.store.validSession(c.Value) {
		return authPrincipal{kind: "session"}
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		if tok, ok := srv.store.verifyAPITokenMeta(strings.TrimPrefix(auth, "Bearer ")); ok {
			return authPrincipal{kind: "token", token: tok}
		}
	}
	return authPrincipal{}
}

func (srv *Server) authKind(r *http.Request) string {
	return srv.resolveAuth(r).kind
}

func authTokenFromCtx(r *http.Request) *APIToken {
	if p, ok := r.Context().Value(authCtxKey{}).(authPrincipal); ok {
		return p.token
	}
	return nil
}

func (srv *Server) isAuthed(r *http.Request) bool {
	return srv.authKind(r) != ""
}

func (srv *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := srv.resolveAuth(r)
		if p.kind == "" {
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		ctx := context.WithValue(r.Context(), authCtxKey{}, p)
		next(w, r.WithContext(ctx))
	}
}

func (srv *Server) requireScope(readScope, writeScope string, next http.HandlerFunc) http.HandlerFunc {
	return srv.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		tok := authTokenFromCtx(r)
		if tok != nil {
			need := writeScope
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				need = readScope
			}
			if !tok.hasScope(need) {
				writeErr(w, http.StatusForbidden, "token missing required scope: "+need)
				return
			}
		}
		next(w, r)
	})
}

func (srv *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if srv.authKind(r) != "session" {
			writeErr(w, http.StatusForbidden, "interactive session required")
			return
		}
		next(w, r)
	}
}

func parseID(s string) (int64, bool) {
	id, err := strconv.ParseInt(strings.Trim(s, "/"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// Auth

func (srv *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	authed := srv.isAuthed(r)
	resp := map[string]any{
		"authenticated": authed,
		"version":       portalVersion,
		"public_url":    srv.publicURL,
	}
	if authed {
		owner, _ := srv.store.getSetting("owner")
		if strings.TrimSpace(owner) == "" {
			owner = "Me"
		}
		resp["owner"] = strings.TrimSpace(owner)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (srv *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ip := srv.clientIP(r)
	if srv.rateLimited(ip) {
		writeErr(w, http.StatusTooManyRequests, "too many attempts, wait a few minutes")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := bcrypt.CompareHashAndPassword(srv.activePassHash(), []byte(req.Password)); err != nil {
		srv.recordFailure(ip)
		writeErr(w, http.StatusUnauthorized, "wrong password")
		return
	}
	srv.clearFailures(ip)
	tok, err := srv.store.createSession(30 * 24 * time.Hour)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create session")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 24 * 3600,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		srv.store.deleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (srv *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(req.NewPassword) < 6 {
		writeErr(w, http.StatusBadRequest, "new password must be at least 6 characters")
		return
	}
	if err := bcrypt.CompareHashAndPassword(srv.activePassHash(), []byte(req.CurrentPassword)); err != nil {
		writeErr(w, http.StatusUnauthorized, "current password is incorrect")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "hash error")
		return
	}
	if err := srv.store.setSetting("password_hash", string(newHash)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		srv.store.clearOtherSessions(c.Value)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Overview

func (srv *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	srv.store.processAutoDebets()
	stats, err := srv.store.stats()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	clips, _ := srv.store.listClips("", "", 8)
	notes, _ := srv.store.listNotes("", todayStr(), "", 10)
	tasks, _ := srv.store.listTasks("open", "", 0)
	if len(tasks) > 8 {
		tasks = tasks[:8]
	}
	events, _ := srv.store.upcomingEvents(45)
	catchups, _ := srv.store.overdueCatchups()
	if len(catchups) > 6 {
		catchups = catchups[:6]
	}
	recent, _ := srv.store.listInteractions(0, 8)
	habits, _ := srv.store.listHabits(false)
	debtTotals, _ := srv.store.debtSummary()
	settings := srv.store.publicSettings()
	money, _ := srv.store.moneySummary(time.Now().Format("2006-01"), settings["currency"])
	qrs, _ := srv.store.listQRCodes("", "active", "", 6)
	subs, _ := srv.store.listSubscriptions(false)
	upcomingBills := []Subscription{}
	for _, sub := range subs {
		if sub.DaysUntil != nil && *sub.DaysUntil <= 14 {
			upcomingBills = append(upcomingBills, sub)
		}
	}
	limits, _ := srv.store.getLimits(time.Now(), false)

	writeJSON(w, http.StatusOK, map[string]any{
		"today":          todayStr(),
		"settings":       settings,
		"stats":          stats,
		"clips":          clips,
		"today_notes":    notes,
		"open_tasks":     tasks,
		"events":         events,
		"catchups":       catchups,
		"interactions":   recent,
		"habits":         habits,
		"debt_totals":    debtTotals,
		"money":          money,
		"qr_codes":       qrs,
		"upcoming_bills": upcomingBills,
		"limits":         limits,
	})
}

// Limit reset scheduler (configurable AI provider weekly + rolling session windows)

func (srv *Server) handleLimits(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st, err := srv.store.getLimits(time.Now(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (srv *Server) handleLimitFiveHour(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Action           string `json:"action"`
		StartedAt        string `json:"started_at"`
		RemainingSeconds *int64 `json:"remaining_seconds"`
	}
	_ = decodeBody(w, r, &req)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "start"
	}
	now := time.Now()
	var (
		st  LimitsState
		err error
	)
	switch action {
	case "start", "restart":
		st, err = srv.store.startFiveHour(now)
	case "set":
		if rawStart := strings.TrimSpace(req.StartedAt); rawStart != "" {
			startedAt, perr := time.Parse(time.RFC3339, rawStart)
			if perr != nil {
				writeErr(w, http.StatusBadRequest, "started_at must be RFC3339")
				return
			}
			st, err = srv.store.setFiveHourManual(startedAt, now)
		} else if req.RemainingSeconds != nil {
			rem := *req.RemainingSeconds
			winDur := srv.store.limitWindowDuration()
			maxSec := int64(winDur / time.Second)
			if rem <= 0 || rem > maxSec {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("remaining_seconds must be between 1 and %d", maxSec))
				return
			}
			startedAt := now.Add(-(winDur - time.Duration(rem)*time.Second))
			st, err = srv.store.setFiveHourManual(startedAt, now)
		} else {
			writeErr(w, http.StatusBadRequest, "started_at or remaining_seconds required for action=set")
			return
		}
	case "clear":
		st, err = srv.store.clearFiveHour(now)
	default:
		writeErr(w, http.StatusBadRequest, "action must be start, set, or clear")
		return
	}
	if err != nil {
		if errors.Is(err, errInvalidLimitTime) {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (srv *Server) handleLimitWeekly(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Day  int    `json:"day"`
		Time string `json:"time"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	st, err := srv.store.setWeeklySchedule(req.Day, req.Time, time.Now())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (srv *Server) handleLimitConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Provider    string `json:"provider"`
		WindowHours int    `json:"window_hours"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	st, err := srv.store.setLimitConfig(req.Provider, req.WindowHours, time.Now())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// Clips

func (srv *Server) handleClips(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listClips(r.URL.Query().Get("q"), r.URL.Query().Get("kind"), 300)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if tok := authTokenFromCtx(r); tok != nil && !tok.hasScope("secrets:read") {
			for i := range items {
				if items[i].IsSecret || items[i].Kind == "secret" {
					items[i].Content = ""
				}
			}
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var c Clip
		if err := decodeBody(w, r, &c); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(c.Content) == "" {
			writeErr(w, http.StatusBadRequest, "content is required")
			return
		}
		tok := authTokenFromCtx(r)
		if tok != nil {
			c.CreatedBy = tok.Name
		}
		created, err := srv.store.createClip(c)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "clip_create", "clip", created.ID)
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleClipByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/clips/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "copied" && r.Method == http.MethodPost {
		_ = srv.store.markClipCopied(id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if len(parts) != 1 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var c Clip
		if err := decodeBody(w, r, &c); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(c.Content) == "" {
			writeErr(w, http.StatusBadRequest, "content is required")
			return
		}
		updated, err := srv.store.updateClip(id, c)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "clip_update", "clip", id)
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteClip(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "clip_delete", "clip", id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Notes / Journal

func (srv *Server) handleNotes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		items, err := srv.store.listNotesFiltered(q.Get("q"), q.Get("date"), q.Get("mood"), q.Get("author"), 300)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var n Note
		if err := decodeBody(w, r, &n); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(n.Body) == "" && strings.TrimSpace(n.Title) == "" {
			writeErr(w, http.StatusBadRequest, "title or body is required")
			return
		}
		tok := authTokenFromCtx(r)
		if tok != nil {
			n.CreatedBy = tok.Name
		}
		created, err := srv.store.createNote(n)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "note_create", "note", created.ID)
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleNoteByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/notes/"), "/")
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "backlinks" && r.Method == http.MethodGet {
		items, err := srv.store.noteBacklinks(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
		return
	}
	switch r.Method {
	case http.MethodGet:
		n, err := srv.store.getNote(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, n)
	case http.MethodPut:
		var n Note
		if err := decodeBody(w, r, &n); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := srv.store.updateNote(id, n)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "note_update", "note", id)
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteNote(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "note_delete", "note", id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// People & CRM sub-resources

func (srv *Server) handlePeople(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listPeople(r.URL.Query().Get("q"), r.URL.Query().Get("relation"))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var p Person
		if err := decodeBody(w, r, &p); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(p.Name) == "" {
			writeErr(w, http.StatusBadRequest, "name is required")
			return
		}
		created, err := srv.store.createPerson(p)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handlePeopleImportVCard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var raw string
	ct := r.Header.Get("Content-Type")
	if strings.Contains(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid multipart upload")
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "file required")
			return
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 4<<20))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read failed")
			return
		}
		raw = string(b)
	} else {
		var req struct {
			VCard string `json:"vcard"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		raw = req.VCard
	}
	parsed := parseVCard(raw)
	imported := 0
	for _, p := range parsed {
		if _, err := srv.store.createPerson(p); err == nil {
			imported++
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"imported": imported, "parsed": len(parsed)})
}

func (srv *Server) handlePersonByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/people/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}

	if len(parts) == 2 {
		switch parts[1] {
		case "dm":
			if r.Method != http.MethodPost {
				writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			p, err := srv.store.getPerson(id)
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "person not found")
				return
			}
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			if p.ChatRoomID != nil {
				writeJSON(w, http.StatusOK, map[string]any{"room_id": *p.ChatRoomID, "is_peer": p.IsPeer, "created": false})
				return
			}
			rm, err := srv.store.createChatRoom("DM: " + p.Name)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			liveChat.publish(ChatEvent{Type: "room_created", RoomID: rm.ID})
			writeJSON(w, http.StatusCreated, map[string]any{"room_id": rm.ID, "is_peer": false, "created": true})
			return

		case "interactions":
			if r.Method == http.MethodPost {
				var it Interaction
				if err := decodeBody(w, r, &it); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				if strings.TrimSpace(it.Summary) == "" {
					writeErr(w, http.StatusBadRequest, "summary is required")
					return
				}
				it.PersonID = id
				created, err := srv.store.addInteraction(it)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listInteractions(id, 200)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return

		case "contacts":
			if r.Method == http.MethodPost {
				var pc PersonContact
				if err := decodeBody(w, r, &pc); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				if strings.TrimSpace(pc.Value) == "" {
					writeErr(w, http.StatusBadRequest, "value is required")
					return
				}
				pc.PersonID = id
				created, err := srv.store.addPersonContact(pc)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listPersonContacts(id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return

		case "relationships":
			if r.Method == http.MethodPost {
				var rel Relationship
				if err := decodeBody(w, r, &rel); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				rel.PersonID = id
				created, err := srv.store.addRelationship(rel)
				if err != nil {
					writeErr(w, http.StatusBadRequest, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listRelationships(id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return

		case "gifts":
			if r.Method == http.MethodPost {
				var g Gift
				if err := decodeBody(w, r, &g); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				if strings.TrimSpace(g.Name) == "" {
					writeErr(w, http.StatusBadRequest, "name is required")
					return
				}
				g.PersonID = id
				created, err := srv.store.addGift(g)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listGifts(id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return

		case "debts":
			if r.Method == http.MethodPost {
				var d Debt
				if err := decodeBody(w, r, &d); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				if d.Amount <= 0 {
					writeErr(w, http.StatusBadRequest, "amount must be > 0")
					return
				}
				d.PersonID = id
				created, err := srv.store.addDebt(d)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listDebts(id, false)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return

		case "dates":
			if r.Method == http.MethodPost {
				var d ImportantDate
				if err := decodeBody(w, r, &d); err != nil {
					writeErr(w, http.StatusBadRequest, "invalid json")
					return
				}
				if strings.TrimSpace(d.Label) == "" || strings.TrimSpace(d.DateValue) == "" {
					writeErr(w, http.StatusBadRequest, "label and date_value are required")
					return
				}
				d.PersonID = id
				created, err := srv.store.addImportantDate(d)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				writeJSON(w, http.StatusCreated, created)
				return
			}
			items, err := srv.store.listImportantDates(id)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, items)
			return
		}
		writeErr(w, http.StatusNotFound, "not found")
		return
	}

	if len(parts) != 1 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		p, err := srv.store.getPerson(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		contacts, _ := srv.store.listPersonContacts(id)
		rels, _ := srv.store.listRelationships(id)
		logs, _ := srv.store.listInteractions(id, 200)
		gifts, _ := srv.store.listGifts(id)
		debts, _ := srv.store.listDebts(id, false)
		dates, _ := srv.store.listImportantDates(id)
		tasks, _ := srv.store.listTasks("all", "", id)
		files, _ := srv.store.listFiles("person", id)
		writeJSON(w, http.StatusOK, map[string]any{
			"person":        p,
			"contacts":      contacts,
			"relationships": rels,
			"interactions":  logs,
			"gifts":         gifts,
			"debts":         debts,
			"dates":         dates,
			"tasks":         tasks,
			"files":         files,
		})
	case http.MethodPut:
		var p Person
		if err := decodeBody(w, r, &p); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(p.Name) == "" {
			writeErr(w, http.StatusBadRequest, "name is required")
			return
		}
		updated, err := srv.store.updatePerson(id, p)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deletePerson(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleSimpleDelete(prefix string, delFn func(int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		id, ok := parseID(strings.TrimPrefix(r.URL.Path, prefix))
		if !ok {
			writeErr(w, http.StatusBadRequest, "invalid id")
			return
		}
		if err := delFn(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (srv *Server) handleInteractionByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/interactions/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var it Interaction
		if err := decodeBody(w, r, &it); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := srv.store.updateInteraction(id, it)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteInteraction(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleGiftByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/gifts/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var g Gift
		if err := decodeBody(w, r, &g); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := srv.store.updateGift(id, g)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteGift(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleDebts(w http.ResponseWriter, r *http.Request) {
	onlyOpen := r.URL.Query().Get("filter") == "open"
	items, err := srv.store.listDebts(0, onlyOpen)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	totals, _ := srv.store.debtSummary()
	writeJSON(w, http.StatusOK, map[string]any{"debts": items, "totals": totals})
}

func (srv *Server) handleDebtByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/debts/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var d Debt
		if err := decodeBody(w, r, &d); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := srv.store.updateDebt(id, d)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteDebt(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Money / Personal Finance

func (srv *Server) handleMoney(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		srv.store.processAutoDebets()
		q := r.URL.Query()
		items, err := srv.store.listMoneyTx(q.Get("month"), q.Get("kind"), q.Get("category"), q.Get("account"), q.Get("q"), 500)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var tx MoneyTx
		if err := decodeBody(w, r, &tx); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if tx.Amount <= 0 {
			writeErr(w, http.StatusBadRequest, "amount must be > 0")
			return
		}
		tok := authTokenFromCtx(r)
		if tok != nil {
			tx.CreatedBy = tok.Name
		}
		created, err := srv.store.createMoneyTx(tx)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "money_create", "money_tx", created.ID)
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleMoneyByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/money/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var tx MoneyTx
		if err := decodeBody(w, r, &tx); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if tx.Amount <= 0 {
			writeErr(w, http.StatusBadRequest, "amount must be > 0")
			return
		}
		updated, err := srv.store.updateMoneyTx(id, tx)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "money_update", "money_tx", id)
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteMoneyTx(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "money_delete", "money_tx", id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleMoneyQuick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Text           string `json:"text"`
		DefaultAccount string `json:"default_account"`
		DryRun         bool   `json:"dry_run"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	parsed, err := parseQuickExpenseText(req.Text, req.DefaultAccount)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{"type": "preview", "parsed": parsed})
		return
	}
	if parsed.AutoDebet {
		sub, err := srv.store.createSubscription(Subscription{
			Name:         parsed.Note,
			Amount:       parsed.Amount,
			Currency:     srv.store.defaultCurrency(),
			Cycle:        parsed.Cycle,
			NextDue:      todayStr(),
			Category:     parsed.Category,
			Account:      parsed.Account,
			AutoLogMoney: true,
			AutoDebet:    true,
			Active:       true,
			Notes:        "Quick: " + strings.TrimSpace(req.Text),
		})
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		debited := srv.store.processAutoDebets()
		updated, _ := srv.store.getSubscription(sub.ID)
		writeJSON(w, http.StatusCreated, map[string]any{
			"type":         "auto_debet",
			"parsed":       parsed,
			"subscription": updated,
			"debited":      debited,
		})
		return
	}
	tx, err := srv.store.createMoneyTx(MoneyTx{
		TxDate:   todayStr(),
		Kind:     parsed.Kind,
		Amount:   parsed.Amount,
		Currency: srv.store.defaultCurrency(),
		Category: parsed.Category,
		Account:  parsed.Account,
		Note:     parsed.Note,
		Tags:     "quick-text",
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"type":     "tx",
		"parsed":   parsed,
		"money_tx": tx,
	})
}

func (srv *Server) handleMoneySummary(w http.ResponseWriter, r *http.Request) {
	srv.store.processAutoDebets()
	q := r.URL.Query()
	sum, err := srv.store.moneySummary(q.Get("month"), q.Get("currency"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (srv *Server) handleMoneyCSV(w http.ResponseWriter, r *http.Request) {
	month := strings.TrimSpace(r.URL.Query().Get("month"))
	fname := "portal-money-all.csv"
	if month != "" {
		fname = "portal-money-" + strings.NewReplacer(`"`, "", "/", "", "\\", "").Replace(month) + ".csv"
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	_ = srv.store.writeMoneyCSV(w, month)
}

// API Tokens (session-only management for VPS / external script access)

func (srv *Server) handleTokens(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listAPITokens()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var req struct {
			Name           string `json:"name"`
			Scopes         string `json:"scopes"`
			AllowedRoomIDs string `json:"allowed_room_ids"`
			IsBot          *bool  `json:"is_bot"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		isBot := true
		if req.IsBot != nil {
			isBot = *req.IsBot
		}
		meta, raw, err := srv.store.createAPITokenWithOptions(req.Name, req.Scopes, req.AllowedRoomIDs, isBot)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"id":               meta.ID,
			"name":             meta.Name,
			"prefix":           meta.Prefix,
			"scopes":           meta.Scopes,
			"allowed_room_ids": meta.AllowedRoomIDs,
			"is_bot":           meta.IsBot,
			"created_at":       meta.CreatedAt,
			"token":            raw, // returned ONCE
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleTokenAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := srv.store.listAgentAudit(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (srv *Server) handleTokenByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/tokens/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if err := srv.store.deleteAPIToken(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// QR Saver

func (srv *Server) handleQRCodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		items, err := srv.store.listQRCodes(q.Get("kind"), q.Get("status"), q.Get("q"), 200)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var it QRItem
		if err := decodeBody(w, r, &it); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(it.Payload) == "" && it.FileID == nil {
			writeErr(w, http.StatusBadRequest, "payload text or ticket photo is required")
			return
		}
		created, err := srv.store.createQRCode(it)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleQRRender(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" {
		writeErr(w, http.StatusBadRequest, "text parameter required")
		return
	}
	if len(text) > 2048 {
		writeErr(w, http.StatusBadRequest, "text too long for QR code")
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if size <= 0 {
		size = 420
	}
	png, err := renderQRPNG(text, size)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=600")
	if r.URL.Query().Get("dl") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="qr-code.png"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}

func (srv *Server) handleQRByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/qr/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "png" && r.Method == http.MethodGet {
		it, err := srv.store.getQRCode(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if strings.TrimSpace(it.Payload) == "" {
			writeErr(w, http.StatusNotFound, "no QR payload stored for this item")
			return
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("size"))
		if size <= 0 {
			size = 512
		}
		png, err := renderQRPNG(it.Payload, size)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		if r.URL.Query().Get("dl") == "1" {
			safe := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "", "/", "", " ", "-").Replace(it.Title)
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.png"`, safe))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(png)
		return
	}
	if len(parts) != 1 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		it, err := srv.store.getQRCode(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, it)
	case http.MethodPut:
		var it QRItem
		if err := decodeBody(w, r, &it); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(it.Payload) == "" && it.FileID == nil {
			writeErr(w, http.StatusBadRequest, "payload text or ticket photo is required")
			return
		}
		updated, err := srv.store.updateQRCode(id, it)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteQRCode(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Subscriptions & Recurring Bills

func (srv *Server) handleSubscriptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		srv.store.processAutoDebets()
		includeAll := r.URL.Query().Get("all") == "1"
		items, err := srv.store.listSubscriptions(includeAll)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"subscriptions": items,
			"burn":          srv.store.subscriptionBurn(),
		})
	case http.MethodPost:
		var sub Subscription
		if err := decodeBody(w, r, &sub); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(sub.Name) == "" || sub.Amount <= 0 {
			writeErr(w, http.StatusBadRequest, "name and amount > 0 are required")
			return
		}
		sub.Active = true
		created, err := srv.store.createSubscription(sub)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if created.AutoDebet {
			srv.store.processAutoDebets()
			if refreshed, err := srv.store.getSubscription(created.ID); err == nil {
				created = refreshed
			}
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleSubscriptionByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/subscriptions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "pay" && r.Method == http.MethodPost {
		logMoney := r.URL.Query().Get("log") == "1"
		updated, logged, err := srv.store.paySubscription(id, logMoney)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"subscription": updated, "money_tx": logged})
		return
	}
	if len(parts) != 1 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var sub Subscription
		if err := decodeBody(w, r, &sub); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(sub.Name) == "" || sub.Amount <= 0 {
			writeErr(w, http.StatusBadRequest, "name and amount > 0 are required")
			return
		}
		updated, err := srv.store.updateSubscription(id, sub)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteSubscription(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Bookmarks / Read-Later Shelf

func (srv *Server) handleBookmarks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		items, err := srv.store.listBookmarks(q.Get("status"), q.Get("q"), 300)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var b Bookmark
		if err := decodeBody(w, r, &b); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(b.URL) == "" {
			writeErr(w, http.StatusBadRequest, "url is required")
			return
		}
		if !strings.HasPrefix(b.URL, "http://") && !strings.HasPrefix(b.URL, "https://") {
			b.URL = "https://" + strings.TrimSpace(b.URL)
		}
		if strings.TrimSpace(b.Title) == "" {
			if t, d, err := fetchPageMeta(b.URL); err == nil {
				b.Title = t
				if b.Description == "" {
					b.Description = d
				}
			}
		}
		created, err := srv.store.createBookmark(b)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleBookmarkFetchMeta(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := decodeBody(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	u := strings.TrimSpace(req.URL)
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "https://" + u
	}
	title, desc, err := fetchPageMeta(u)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": u, "title": title, "description": desc})
}

func (srv *Server) handleBookmarkByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(strings.TrimPrefix(r.URL.Path, "/api/bookmarks/"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodPut:
		var b Bookmark
		if err := decodeBody(w, r, &b); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(b.URL) == "" {
			writeErr(w, http.StatusBadRequest, "url is required")
			return
		}
		updated, err := srv.store.updateBookmark(id, b)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteBookmark(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Global Calendar

func (srv *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	month := r.URL.Query().Get("month")
	items, err := srv.store.calendarEvents(month)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if month == "" {
		month = time.Now().Format("2006-01")
	}
	writeJSON(w, http.StatusOK, map[string]any{"month": month, "events": items})
}

// Off-STB Backup Sync (rclone)

func (srv *Server) handleRcloneStatus(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, srv.store.rcloneStatus())
	case http.MethodPut:
		var req struct {
			Remote      string `json:"remote"`
			SyncUploads bool   `json:"sync_uploads"`
			AutoSync    bool   `json:"auto_sync"`
		}
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		rem := strings.TrimSpace(req.Remote)
		if rem != "" && !reSafeRemote.MatchString(rem) {
			writeErr(w, http.StatusBadRequest, "invalid remote (example: gdrive-crypt:portal)")
			return
		}
		_ = srv.store.setSetting("rclone_remote", rem)
		if req.SyncUploads {
			_ = srv.store.setSetting("rclone_sync_uploads", "1")
		} else {
			_ = srv.store.setSetting("rclone_sync_uploads", "0")
		}
		if req.AutoSync {
			_ = srv.store.setSetting("rclone_auto_sync", "1")
		} else {
			_ = srv.store.setSetting("rclone_auto_sync", "0")
		}
		writeJSON(w, http.StatusOK, srv.store.rcloneStatus())
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleRcloneSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	summary, err := srv.store.runRcloneBackupSync()
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": summary, "synced_at": nowISO()})
}

// Tasks

func (srv *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var pid int64
		if v := r.URL.Query().Get("person_id"); v != "" {
			pid, _ = strconv.ParseInt(v, 10, 64)
		}
		items, err := srv.store.listTasks(r.URL.Query().Get("filter"), r.URL.Query().Get("q"), pid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var t Task
		if err := decodeBody(w, r, &t); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(t.Title) == "" {
			writeErr(w, http.StatusBadRequest, "title is required")
			return
		}
		tok := authTokenFromCtx(r)
		if tok != nil {
			t.CreatedBy = tok.Name
		}
		created, err := srv.store.createTask(t)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(tok, "task_create", "task", created.ID)
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleTaskByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/")
	parts := strings.Split(rest, "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "shares" {
		srv.handleTaskShares(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "ics" && r.Method == http.MethodGet {
		t, err := srv.store.getTask(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%d.ics"`, t.ID))
		_, _ = w.Write([]byte(formatTaskICS(t)))
		return
	}
	switch r.Method {
	case http.MethodPut:
		var t Task
		if err := decodeBody(w, r, &t); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(t.Title) == "" {
			writeErr(w, http.StatusBadRequest, "title is required")
			return
		}
		updated, spawned, err := srv.store.updateTask(id, t)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "task_update", "task", id)
		if spawned != nil {
			writeJSON(w, http.StatusOK, map[string]any{"task": updated, "spawned": spawned})
			return
		}
		writeJSON(w, http.StatusOK, updated)
	case http.MethodDelete:
		if err := srv.store.deleteTask(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.store.recordAgentAudit(authTokenFromCtx(r), "task_delete", "task", id)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Habits

func (srv *Server) handleHabits(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listHabits(r.URL.Query().Get("all") == "1")
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var h Habit
		if err := decodeBody(w, r, &h); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		if strings.TrimSpace(h.Name) == "" {
			writeErr(w, http.StatusBadRequest, "name is required")
			return
		}
		created, err := srv.store.createHabit(h)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleHabitByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/habits/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "toggle" && r.Method == http.MethodPost {
		var req struct {
			Date string `json:"date"`
		}
		_ = decodeBody(w, r, &req)
		done, err := srv.store.toggleHabit(id, req.Date)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"done": done})
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if err := srv.store.deleteHabit(id); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
}

// Files / Uploads

func (srv *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		var eid int64
		if v := r.URL.Query().Get("entity_id"); v != "" {
			eid, _ = strconv.ParseInt(v, 10, 64)
		}
		items, err := srv.store.listFiles(r.URL.Query().Get("entity_type"), eid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		// Stream multipart straight to ext4 HDD (never buffer to /tmp tmpfs RAM on OpenWrt)
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(2<<20))
		mr, err := r.MultipartReader()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "expected multipart/form-data upload")
			return
		}

		var (
			origName   string
			stored     string
			dstPath    string
			written    int64
			mimeType   = "application/octet-stream"
			entityType = "inbox"
			entityID   int64
			folder     string
			notes      string
			gotFile    bool
		)
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				if dstPath != "" {
					_ = os.Remove(dstPath)
				}
				writeErr(w, http.StatusBadRequest, "upload interrupted or exceeds 200 MB limit")
				return
			}
			switch part.FormName() {
			case "entity_type":
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				v := strings.TrimSpace(string(b))
				if v == "person" || v == "note" || v == "clip" || v == "chat" {
					entityType = v
				}
			case "entity_id":
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				entityID, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
			case "folder":
				b, _ := io.ReadAll(io.LimitReader(part, 256))
				folder = cleanFolderPath(string(b))
			case "notes":
				b, _ := io.ReadAll(io.LimitReader(part, 2048))
				notes = string(b)
			case "file":
				if gotFile {
					_ = part.Close()
					continue
				}
				gotFile = true
				origName = filepath.Base(part.FileName())
				if origName == "." || origName == "/" || origName == "" {
					origName = "upload.bin"
				}
				ext := strings.ToLower(filepath.Ext(origName))
				if len(ext) > 10 {
					ext = ""
				}
				randBuf := make([]byte, 16)
				if _, err := rand.Read(randBuf); err != nil {
					_ = part.Close()
					writeErr(w, http.StatusInternalServerError, "rng failed")
					return
				}
				stored = hex.EncodeToString(randBuf) + ext
				dstPath = filepath.Join(srv.store.uploadsDir, stored)
				dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
				if err != nil {
					_ = part.Close()
					writeErr(w, http.StatusInternalServerError, "could not save file")
					return
				}
				n, copyErr := io.Copy(dst, io.LimitReader(part, maxUploadBytes+1))
				_ = dst.Close()
				_ = part.Close()
				if copyErr != nil || n > maxUploadBytes {
					_ = os.Remove(dstPath)
					writeErr(w, http.StatusBadRequest, "file exceeds 200 MB limit")
					return
				}
				written = n
				if rf, err := os.Open(dstPath); err == nil {
					sniff := make([]byte, 512)
					sn, _ := rf.Read(sniff)
					_ = rf.Close()
					if sn > 0 {
						mimeType = http.DetectContentType(sniff[:sn])
					}
				}
				continue
			}
			_ = part.Close()
		}
		if !gotFile {
			writeErr(w, http.StatusBadRequest, "file is required")
			return
		}

		rec, err := srv.store.addFileRecord(FileItem{
			OrigName:   origName,
			StoredName: stored,
			MimeType:   mimeType,
			SizeBytes:  written,
			EntityType: entityType,
			EntityID:   entityID,
			Folder:     folder,
			Notes:      notes,
		})
		if err != nil {
			_ = os.Remove(dstPath)
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleFileByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/files/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	id, ok := parseID(parts[0])
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	if len(parts) == 2 && parts[1] == "shares" {
		srv.handleFileShares(w, r, id)
		return
	}
	if len(parts) == 2 && parts[1] == "raw" && r.Method == http.MethodGet {
		f, err := srv.store.getFile(id)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		diskPath := filepath.Join(srv.store.uploadsDir, filepath.Base(f.StoredName))
		w.Header().Set("Content-Type", f.MimeType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=604800, immutable")
		safeDisp := strings.NewReplacer(`"`, "", "\r", "", "\n", "", `\`, "").Replace(f.OrigName)
		if (strings.HasPrefix(f.MimeType, "image/") || strings.HasPrefix(f.MimeType, "video/") || strings.HasPrefix(f.MimeType, "audio/")) && r.URL.Query().Get("dl") != "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeDisp))
		} else {
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeDisp))
		}
		http.ServeFile(w, r, diskPath)
		return
	}
	if len(parts) == 1 && (r.Method == http.MethodPatch || r.Method == http.MethodPut) {
		var body struct {
			Folder   *string `json:"folder"`
			Notes    *string `json:"notes"`
			OrigName *string `json:"orig_name"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		updated, err := srv.store.updateFileMeta(id, body.Folder, body.Notes, body.OrigName)
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, updated)
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if err := srv.store.deleteFile(id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeErr(w, http.StatusNotFound, "not found")
				return
			}
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
}

// Search

func (srv *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"clips": []Clip{}, "notes": []Note{}, "people": []Person{},
			"tasks": []Task{}, "interactions": []Interaction{}, "gifts": []Gift{},
			"money": []MoneyTx{}, "qr_codes": []QRItem{}, "bookmarks": []Bookmark{},
			"files": []FileItem{},
		})
		return
	}
	tok := authTokenFromCtx(r)
	clips := []Clip{}
	if tok == nil || tok.hasScope("clips:read") {
		clips, _ = srv.store.listClips(q, "", 25)
		if tok != nil && !tok.hasScope("secrets:read") {
			for i := range clips {
				if clips[i].IsSecret || clips[i].Kind == "secret" {
					clips[i].Content = ""
				}
			}
		}
	}
	notes := []Note{}
	if tok == nil || tok.hasScope("notes:read") {
		notes, _ = srv.store.listNotes(q, "", "", 25)
	}
	people := []Person{}
	logs := []Interaction{}
	gifts := []Gift{}
	ql := strings.ToLower(q)
	if tok == nil || tok.hasScope("people:read") {
		people, _ = srv.store.listPeople(q, "")
		allLogs, _ := srv.store.listInteractions(0, 200)
		for _, it := range allLogs {
			if strings.Contains(strings.ToLower(it.Summary), ql) || strings.Contains(strings.ToLower(it.PersonName), ql) {
				logs = append(logs, it)
				if len(logs) >= 20 {
					break
				}
			}
		}
		allGifts, _ := srv.store.listGifts(0)
		for _, g := range allGifts {
			if strings.Contains(strings.ToLower(g.Name), ql) || strings.Contains(strings.ToLower(g.Notes), ql) {
				gifts = append(gifts, g)
				if len(gifts) >= 20 {
					break
				}
			}
		}
	}
	tasks := []Task{}
	if tok == nil || tok.hasScope("tasks:read") {
		tasks, _ = srv.store.listTasks("all", q, 0)
	}
	money := []MoneyTx{}
	if tok == nil || tok.hasScope("money:read") {
		money, _ = srv.store.listMoneyTx("", "", "", "", q, 25)
	}
	qrs := []QRItem{}
	bms := []Bookmark{}
	matchedFiles := []FileItem{}
	if tok == nil || tok.hasScope("full") {
		qrs, _ = srv.store.listQRCodes("", "all", q, 25)
		bms, _ = srv.store.listBookmarks("all", q, 25)
		allFiles, _ := srv.store.listFiles("", 0)
		for _, f := range allFiles {
			if strings.Contains(strings.ToLower(f.OrigName), ql) || strings.Contains(strings.ToLower(f.Notes), ql) {
				matchedFiles = append(matchedFiles, f)
				if len(matchedFiles) >= 20 {
					break
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"clips":        clips,
		"notes":        notes,
		"people":       people,
		"tasks":        tasks,
		"interactions": logs,
		"gifts":        gifts,
		"money":        money,
		"qr_codes":     qrs,
		"bookmarks":    bms,
		"files":        matchedFiles,
	})
}

// Settings, Health, Backups, Export

func (srv *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, srv.store.publicSettings())
	case http.MethodPut:
		if tok := authTokenFromCtx(r); tok != nil && !tok.hasScope("full") {
			writeErr(w, http.StatusForbidden, "token missing required scope: full")
			return
		}
		var req map[string]string
		if err := decodeBody(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		allowed := map[string]bool{
			"currency": true, "owner": true, "monthly_budget": true,
			"chat_bg_file_id": true, "chat_bg_dim": true, "chat_bg_public": true,
			"onboarding_done": true, "limit_provider": true, "limit_window_hours": true,
		}
		bgChanged := false
		for k, v := range req {
			if !allowed[k] {
				continue
			}
			val := strings.TrimSpace(v)
			if k == "chat_bg_file_id" || k == "chat_bg_dim" || k == "chat_bg_public" {
				bgChanged = true
			}
			if k == "chat_bg_file_id" && val != "" {
				fid, err := strconv.ParseInt(val, 10, 64)
				if err != nil || fid <= 0 {
					writeErr(w, http.StatusBadRequest, "invalid chat_bg_file_id")
					return
				}
				f, err := srv.store.getFile(fid)
				if err != nil || !strings.HasPrefix(strings.ToLower(f.MimeType), "image/") {
					writeErr(w, http.StatusBadRequest, "chat background must be an existing image file")
					return
				}
				val = strconv.FormatInt(fid, 10)
			}
			if k == "chat_bg_dim" {
				d, err := strconv.ParseFloat(val, 64)
				if err != nil {
					d = 0.65
				}
				if d < 0 {
					d = 0
				}
				if d > 0.95 {
					d = 0.95
				}
				val = fmt.Sprintf("%.2f", d)
			}
			if k == "chat_bg_public" {
				if val == "1" || strings.EqualFold(val, "true") {
					val = "1"
				} else {
					val = "0"
				}
			}
			if err := srv.store.setSetting(k, val); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		if bgChanged {
			liveChat.publish(ChatEvent{Type: "bg_updated", RoomID: 0})
		}
		writeJSON(w, http.StatusOK, srv.store.publicSettings())
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func readSelfRSSKB() int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(ln, "VmRSS:") {
			fields := strings.Fields(ln)
			if len(fields) >= 2 {
				v, _ := strconv.ParseInt(fields[1], 10, 64)
				return v
			}
		}
	}
	return 0
}

func (srv *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	var dbSize int64
	if st, err := os.Stat(srv.store.dbPath); err == nil {
		dbSize = st.Size()
	}
	backups, _ := srv.store.listBackups()
	stats, _ := srv.store.stats()
	dataDir := filepath.Dir(srv.store.dbPath)
	hdd := diskUsage(dataDir)
	limitBytes := srv.store.storageLimitBytes
	usedBytes := srv.store.usedStorageBytes()
	var freeBytes int64
	if limitBytes > 0 {
		freeBytes = limitBytes - usedBytes
		if freeBytes < 0 {
			freeBytes = 0
		}
		// Quota-enforced instance: report quota instead of host disk size/path.
		hdd = DiskUsage{
			Path:       "",
			TotalBytes: uint64(limitBytes),
			UsedBytes:  uint64(usedBytes),
			FreeBytes:  uint64(freeBytes),
		}
	}
	sys := SystemInfo{StorageAlerts: []string{}, Services: []ServiceState{}}
	if limitBytes == 0 || envEnabled("PORTAL_ENABLE_STB_TOOLS") {
		sys = readSystemInfo(dataDir)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             portalVersion,
		"uptime_sec":          int64(time.Since(srv.startedAt).Seconds()),
		"rss_kb":              readSelfRSSKB(),
		"go_alloc_kb":         ms.Alloc / 1024,
		"go_sys_kb":           ms.Sys / 1024,
		"goroutines":          runtime.NumGoroutine(),
		"db_bytes":            dbSize,
		"uploads_bytes":       dirSizeBytes(srv.store.uploadsDir),
		"backups_bytes":       dirSizeBytes(srv.store.backupsDir),
		"max_upload_mb":       maxUploadBytes / (1 << 20),
		"storage_limit_bytes": limitBytes,
		"storage_used_bytes":  usedBytes,
		"storage_free_bytes":  freeBytes,
		"hdd":                 hdd,
		"system":              sys,
		"backups":             backups,
		"stats":               stats,
		"apk_url":             strings.TrimSpace(os.Getenv("PORTAL_APK_URL")),
		"apk_version":         strings.TrimSpace(os.Getenv("PORTAL_APK_VERSION")),
	})
}

func (srv *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, _ := srv.store.listBackups()
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		info, err := srv.store.createBackup(14)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, info)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/backups/")
	p, ok := srv.store.safeBackupPath(name)
	if !ok {
		writeErr(w, http.StatusNotFound, "backup not found")
		return
	}
	w.Header().Set("Content-Type", "application/x-sqlite3")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeFile(w, r, p)
}

func (srv *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	clips, _ := srv.store.listClips("", "", 500)
	notes, _ := srv.store.listNotes("", "", "", 500)
	people, _ := srv.store.listPeople("", "")
	logs, _ := srv.store.listInteractions(0, 500)
	gifts, _ := srv.store.listGifts(0)
	debts, _ := srv.store.listDebts(0, false)
	dates, _ := srv.store.listImportantDates(0)
	tasks, _ := srv.store.listTasks("all", "", 0)
	habits, _ := srv.store.listHabits(true)
	files, _ := srv.store.listFiles("", 0)
	money, _ := srv.store.listMoneyTx("", "", "", "", "", 1000)
	qrs, _ := srv.store.listQRCodes("", "all", "", 500)
	subs, _ := srv.store.listSubscriptions(true)
	bms, _ := srv.store.listBookmarks("all", "", 500)
	limits, _ := srv.store.getLimits(time.Now(), false)
	limitEvents, _ := srv.store.listLimitEvents(200)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="portal-export-`+todayStr()+`.json"`)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"version":       portalVersion,
		"exported_at":   nowISO(),
		"settings":      srv.store.publicSettings(),
		"clips":         clips,
		"notes":         notes,
		"people":        people,
		"interactions":  logs,
		"gifts":         gifts,
		"debts":         debts,
		"dates":         dates,
		"tasks":         tasks,
		"habits":        habits,
		"files":         files,
		"money":         money,
		"qr_codes":      qrs,
		"subscriptions": subs,
		"bookmarks":     bms,
		"limits":        limits,
		"limit_events":  limitEvents,
	})
}
