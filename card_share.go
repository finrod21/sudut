package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type WishlistItem struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	PriceHint  string `json:"price_hint"`
	Notes      string `json:"notes"`
	Reserved   bool   `json:"reserved"`
	ReservedBy string `json:"reserved_by,omitempty"`
	ReservedAt string `json:"reserved_at,omitempty"`
	CreatedAt  string `json:"created_at"`
}

type CardShare struct {
	ID           int64  `json:"id"`
	DisplayName  string `json:"display_name"`
	Bio          string `json:"bio"`
	Birthday     string `json:"birthday"`
	Likes        string `json:"likes"`
	Dislikes     string `json:"dislikes"`
	Allergies    string `json:"allergies"`
	ShowWishlist bool   `json:"show_wishlist"`
	HideReserver bool   `json:"hide_reserver"`
	HasPass      bool   `json:"has_pass"`
	ExpiresAt    string `json:"expires_at"`
	Expired      bool   `json:"expired"`
	Revoked      bool   `json:"revoked"`
	CreatedAt    string `json:"created_at"`
}

type cardShareRecord struct {
	CardShare
	TokenHash string
	PassHash  string
}

var (
	cardSessMu sync.Mutex
	cardSess   = map[string]guestSession{}
)

const cardCookiePrefix = "portal_cshare_"

func revokeCardSessions(id int64) {
	cardSessMu.Lock()
	for k, v := range cardSess {
		if v.ShareID == id {
			delete(cardSess, k)
		}
	}
	cardSessMu.Unlock()
}

func isCardUnlocked(r *http.Request, sh cardShareRecord) bool {
	if sh.PassHash == "" {
		return true
	}
	c, err := r.Cookie(cardCookiePrefix + strconv.FormatInt(sh.ID, 10))
	if err != nil || c.Value == "" {
		return false
	}
	cardSessMu.Lock()
	gs, ok := cardSess[c.Value]
	if ok && time.Now().After(gs.ExpiresAt) {
		delete(cardSess, c.Value)
		ok = false
	}
	cardSessMu.Unlock()
	return ok && gs.ShareID == sh.ID
}

func (s *Store) listWishlist(maskReserver bool) ([]WishlistItem, error) {
	rows, err := s.db.Query(`SELECT id, title, url, price_hint, notes, reserved_by, reserved_at, created_at FROM wishlist_items ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WishlistItem{}
	for rows.Next() {
		var w WishlistItem
		var rby string
		if err := rows.Scan(&w.ID, &w.Title, &w.URL, &w.PriceHint, &w.Notes, &rby, &w.ReservedAt, &w.CreatedAt); err != nil {
			return nil, err
		}
		w.Reserved = rby != ""
		if !maskReserver {
			w.ReservedBy = rby
		} else if w.Reserved {
			w.ReservedBy = "Reserved"
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) listCardShares() ([]CardShare, error) {
	rows, err := s.db.Query(`SELECT id, display_name, bio, birthday, likes, dislikes, allergies, show_wishlist, hide_reserver, pass_hash, expires_at, revoked, created_at FROM card_shares ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CardShare{}
	for rows.Next() {
		var c CardShare
		var sw, hr, rev int
		var ph string
		if err := rows.Scan(&c.ID, &c.DisplayName, &c.Bio, &c.Birthday, &c.Likes, &c.Dislikes, &c.Allergies, &sw, &hr, &ph, &c.ExpiresAt, &rev, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.ShowWishlist = sw == 1
		c.HideReserver = hr == 1
		c.HasPass = ph != ""
		c.Revoked = rev == 1
		c.Expired = shareExpired(c.ExpiresAt)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) lookupActiveCardShare(rawToken string) (cardShareRecord, error) {
	var rec cardShareRecord
	if len(rawToken) < 16 {
		return rec, sql.ErrNoRows
	}
	h := hashShareToken(rawToken)
	var sw, hr, rev int
	err := s.db.QueryRow(`SELECT id, token_hash, display_name, bio, birthday, likes, dislikes, allergies, show_wishlist, hide_reserver, pass_hash, expires_at, revoked, created_at FROM card_shares WHERE token_hash = ?`, h).
		Scan(&rec.ID, &rec.TokenHash, &rec.DisplayName, &rec.Bio, &rec.Birthday, &rec.Likes, &rec.Dislikes, &rec.Allergies, &sw, &hr, &rec.PassHash, &rec.ExpiresAt, &rev, &rec.CreatedAt)
	if err != nil {
		return rec, err
	}
	rec.ShowWishlist = sw == 1
	rec.HideReserver = hr == 1
	rec.HasPass = rec.PassHash != ""
	rec.Revoked = rev == 1
	rec.Expired = shareExpired(rec.ExpiresAt)
	if rec.Revoked || rec.Expired {
		return rec, sql.ErrNoRows
	}
	return rec, nil
}

// Owner wishlist handlers
func (srv *Server) handleWishlist(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		hideSurprise := false
		var cnt int
		_ = srv.store.db.QueryRow(`SELECT COUNT(*) FROM card_shares WHERE revoked = 0 AND hide_reserver = 1`).Scan(&cnt)
		if cnt > 0 {
			hideSurprise = true
		}
		items, err := srv.store.listWishlist(hideSurprise)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			Title     string `json:"title"`
			URL       string `json:"url"`
			PriceHint string `json:"price_hint"`
			Notes     string `json:"notes"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		title := cleanField(body.Title, 120)
		if title == "" {
			writeErr(w, http.StatusBadRequest, "title is required")
			return
		}
		ts := nowISO()
		res, err := srv.store.db.Exec(
			`INSERT INTO wishlist_items (title, url, price_hint, notes, reserved_by, reserved_at, created_at) VALUES (?, ?, ?, ?, '', '', ?)`,
			title, cleanField(body.URL, 300), cleanField(body.PriceHint, 60), cleanField(body.Notes, 240), ts,
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		id, _ := res.LastInsertId()
		writeJSON(w, http.StatusCreated, WishlistItem{ID: id, Title: title, URL: cleanField(body.URL, 300), PriceHint: cleanField(body.PriceHint, 60), Notes: cleanField(body.Notes, 240), CreatedAt: ts})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleWishlistByID(w http.ResponseWriter, r *http.Request) {
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/wishlist/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	switch r.Method {
	case http.MethodDelete:
		res, err := srv.store.db.Exec(`DELETE FROM wishlist_items WHERE id = ?`, id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case http.MethodPatch:
		var body struct {
			Unreserve bool `json:"unreserve"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if body.Unreserve {
			_, _ = srv.store.db.Exec(`UPDATE wishlist_items SET reserved_by = '', reserved_at = '' WHERE id = ?`, id)
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// Owner card share handlers
func (srv *Server) handleCardShares(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := srv.store.listCardShares()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, items)
	case http.MethodPost:
		var body struct {
			DisplayName  string `json:"display_name"`
			Bio          string `json:"bio"`
			Birthday     string `json:"birthday"`
			Likes        string `json:"likes"`
			Dislikes     string `json:"dislikes"`
			Allergies    string `json:"allergies"`
			ShowWishlist *bool  `json:"show_wishlist"`
			HideReserver *bool  `json:"hide_reserver"`
			Password     string `json:"password"`
			ExpiresHours int    `json:"expires_hours"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		disp := cleanField(body.DisplayName, 60)
		if disp == "" {
			disp, _ = srv.store.getSetting("owner")
			if disp == "" {
				disp = "Friend"
			}
		}
		bday := cleanField(body.Birthday, 10)
		if bday != "" {
			if _, err := time.Parse("2006-01-02", bday); err != nil {
				writeErr(w, http.StatusBadRequest, "birthday must be YYYY-MM-DD")
				return
			}
		}
		sw, hr := 1, 1
		if body.ShowWishlist != nil && !*body.ShowWishlist {
			sw = 0
		}
		if body.HideReserver != nil && !*body.HideReserver {
			hr = 0
		}
		var passHash string
		if pw := strings.TrimSpace(body.Password); pw != "" {
			h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			passHash = string(h)
		}
		expAt := ""
		if body.ExpiresHours > 0 {
			expAt = time.Now().Add(time.Duration(body.ExpiresHours) * time.Hour).Format(time.RFC3339)
		}
		rawBuf := make([]byte, 24)
		if _, err := rand.Read(rawBuf); err != nil {
			writeErr(w, http.StatusInternalServerError, "rng failed")
			return
		}
		rawToken := hex.EncodeToString(rawBuf)
		ts := nowISO()
		res, err := srv.store.db.Exec(
			`INSERT INTO card_shares (token_hash, display_name, bio, birthday, likes, dislikes, allergies, show_wishlist, hide_reserver, pass_hash, expires_at, revoked, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
			hashShareToken(rawToken), disp, cleanField(body.Bio, 280), bday, cleanField(body.Likes, 240), cleanField(body.Dislikes, 240), cleanField(body.Allergies, 180), sw, hr, passHash, expAt, ts,
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		id, _ := res.LastInsertId()
		urlPath := "/r/card/" + rawToken
		fullURL := ""
		if srv.publicURL != "" {
			fullURL = srv.publicURL + urlPath
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"card": CardShare{
				ID: id, DisplayName: disp, Bio: cleanField(body.Bio, 280), Birthday: bday,
				Likes: cleanField(body.Likes, 240), Dislikes: cleanField(body.Dislikes, 240), Allergies: cleanField(body.Allergies, 180),
				ShowWishlist: sw == 1, HideReserver: hr == 1, HasPass: passHash != "", ExpiresAt: expAt, CreatedAt: ts,
			},
			"token": rawToken, "url_path": urlPath, "url": fullURL, "public_url": srv.publicURL,
		})
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (srv *Server) handleCardShareByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	idStr := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/card-shares/"), "/")
	id, ok := parseID(idStr)
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	res, err := srv.store.db.Exec(`UPDATE card_shares SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	revokeCardSessions(id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Public card handlers
func (srv *Server) handlePublicCardPage(w http.ResponseWriter, r *http.Request) {
	tok := strings.Trim(strings.TrimPrefix(r.URL.Path, "/r/card/"), "/")
	if tok == "" || strings.Contains(tok, "/") {
		http.NotFound(w, r)
		return
	}
	if _, err := srv.store.lookupActiveCardShare(tok); err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<!doctype html><html><body style='background:#0d1117;color:#c9d1d9;font-family:sans-serif;display:grid;place-items:center;height:100vh;margin:0'><div style='text-align:center'><h2>Card unavailable</h2><p>This shared card has expired or been revoked.</p></div></body></html>")
		return
	}
	data, err := webFS.ReadFile("web/share_card.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (srv *Server) handlePublicCardAPI(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/public/chat/card/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	rawToken, action := parts[0], parts[1]
	sh, err := srv.store.lookupActiveCardShare(rawToken)
	if err != nil {
		writeErr(w, http.StatusNotFound, "card expired or revoked")
		return
	}
	switch action {
	case "info":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		unlocked := isCardUnlocked(r, sh)
		resp := map[string]any{
			"display_name": sh.DisplayName,
			"needs_pass":   sh.HasPass,
			"unlocked":     unlocked,
		}
		if unlocked {
			resp["bio"] = sh.Bio
			resp["birthday"] = sh.Birthday
			resp["likes"] = sh.Likes
			resp["dislikes"] = sh.Dislikes
			resp["allergies"] = sh.Allergies
			resp["show_wishlist"] = sh.ShowWishlist
			if sh.ShowWishlist {
				items, _ := srv.store.listWishlist(true) // never leak who reserved to other guests
				resp["wishlist"] = items
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case "unlock":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ip := srv.clientIP(r)
		if srv.rateLimited(ip) {
			writeErr(w, http.StatusTooManyRequests, "too many attempts, wait 5 minutes")
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if sh.PassHash != "" && bcrypt.CompareHashAndPassword([]byte(sh.PassHash), []byte(body.Password)) != nil {
			srv.recordFailure(ip)
			writeErr(w, http.StatusUnauthorized, "wrong passcode")
			return
		}
		tok, err := newGuestCookieToken()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "rng failed")
			return
		}
		exp := time.Now().Add(7 * 24 * time.Hour)
		cardSessMu.Lock()
		cardSess[tok] = guestSession{ShareID: sh.ID, ExpiresAt: exp}
		cardSessMu.Unlock()
		http.SetCookie(w, &http.Cookie{
			Name: cardCookiePrefix + strconv.FormatInt(sh.ID, 10), Value: tok, Path: "/",
			HttpOnly: true, SameSite: http.SameSiteLaxMode, Expires: exp,
		})
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case "reserve":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !isCardUnlocked(r, sh) {
			writeErr(w, http.StatusUnauthorized, "passcode required")
			return
		}
		if !sh.ShowWishlist {
			writeErr(w, http.StatusForbidden, "wishlist not shared")
			return
		}
		var body struct {
			ItemID int64  `json:"item_id"`
			Name   string `json:"name"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		by := cleanGuestName(body.Name)
		if by == "" {
			by = "Someone"
		}
		res, err := srv.store.db.Exec(
			`UPDATE wishlist_items SET reserved_by = ?, reserved_at = ? WHERE id = ? AND reserved_by = ''`,
			by, nowISO(), body.ItemID,
		)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			writeErr(w, http.StatusConflict, "already reserved or not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		writeErr(w, http.StatusNotFound, "not found")
	}
}
