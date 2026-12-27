package main

import (
	"context"
	"database/sql"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Bookmark struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Tags        string `json:"tags"`
	Read        bool   `json:"read"`
	Pinned      bool   `json:"pinned"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

var (
	reTitleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reMetaDesc = regexp.MustCompile(`(?is)<meta[^>]+name=["']description["'][^>]+content=["']([^"']*)["']`)
	reMetaAlt  = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']*)["'][^>]+name=["']description["']`)
	reSpaces   = regexp.MustCompile(`\s+`)
)

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	// Block CGNAT / Tailscale / NetBird range 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

// fetchPageMeta safely fetches <title> and meta description with SSRF blocking, 5s timeout, 512 KB cap.
func fetchPageMeta(rawURL string) (title, desc string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", fmt.Errorf("invalid http(s) url")
	}

	dialer := &net.Dialer{Timeout: 4 * time.Second}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil || len(ips) == 0 {
					return nil, fmt.Errorf("dns lookup failed")
				}
				for _, ipAddr := range ips {
					if isBlockedIP(ipAddr.IP) {
						return nil, fmt.Errorf("blocked private or internal address")
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return fmt.Errorf("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("blocked redirect scheme")
			}
			return nil
		},
	}

	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", "Portal-Bookmark-Fetcher/2.3")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("http %d", resp.StatusCode)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", "", err
	}
	page := string(bodyBytes)
	if m := reTitleTag.FindStringSubmatch(page); len(m) > 1 {
		title = strings.TrimSpace(reSpaces.ReplaceAllString(html.UnescapeString(m[1]), " "))
		if len(title) > 180 {
			title = title[:180]
		}
	}
	if m := reMetaDesc.FindStringSubmatch(page); len(m) > 1 {
		desc = strings.TrimSpace(reSpaces.ReplaceAllString(html.UnescapeString(m[1]), " "))
	} else if m := reMetaAlt.FindStringSubmatch(page); len(m) > 1 {
		desc = strings.TrimSpace(reSpaces.ReplaceAllString(html.UnescapeString(m[1]), " "))
	}
	if len(desc) > 280 {
		desc = desc[:280]
	}
	return title, desc, nil
}

func (s *Store) listBookmarks(status, query string, limit int) ([]Bookmark, error) {
	if limit <= 0 || limit > 500 {
		limit = 300
	}
	var clauses []string
	var args []any
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "unread":
		clauses = append(clauses, "read = 0")
	case "read":
		clauses = append(clauses, "read = 1")
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + q + "%"
		clauses = append(clauses, "(title LIKE ? OR url LIKE ? OR description LIKE ? OR tags LIKE ?)")
		args = append(args, like, like, like, like)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}
	args = append(args, limit)
	rows, err := s.db.Query(fmt.Sprintf(`
		SELECT id, url, title, description, tags, read, pinned, created_at, updated_at
		FROM bookmarks %s
		ORDER BY pinned DESC, read ASC, updated_at DESC, id DESC
		LIMIT ?`, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bookmark{}
	for rows.Next() {
		var b Bookmark
		var rd, pin int
		if err := rows.Scan(&b.ID, &b.URL, &b.Title, &b.Description, &b.Tags, &rd, &pin, &b.CreatedAt, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.Read = rd != 0
		b.Pinned = pin != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) createBookmark(b Bookmark) (Bookmark, error) {
	now := nowISO()
	b.URL = strings.TrimSpace(b.URL)
	b.Title = strings.TrimSpace(b.Title)
	if b.Title == "" {
		if u, err := url.Parse(b.URL); err == nil && u.Host != "" {
			b.Title = u.Host
		} else {
			b.Title = b.URL
		}
	}
	res, err := s.db.Exec(
		`INSERT INTO bookmarks (url, title, description, tags, read, pinned, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		b.URL, b.Title, strings.TrimSpace(b.Description), strings.TrimSpace(b.Tags), boolInt(b.Read), boolInt(b.Pinned), now, now,
	)
	if err != nil {
		return b, err
	}
	b.ID, _ = res.LastInsertId()
	b.CreatedAt = now
	b.UpdatedAt = now
	return b, nil
}

func (s *Store) updateBookmark(id int64, b Bookmark) (Bookmark, error) {
	now := nowISO()
	res, err := s.db.Exec(
		`UPDATE bookmarks SET url=?, title=?, description=?, tags=?, read=?, pinned=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(b.URL), strings.TrimSpace(b.Title), strings.TrimSpace(b.Description), strings.TrimSpace(b.Tags),
		boolInt(b.Read), boolInt(b.Pinned), now, id,
	)
	if err != nil {
		return b, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return b, sql.ErrNoRows
	}
	b.ID = id
	b.UpdatedAt = now
	return b, nil
}

func (s *Store) deleteBookmark(id int64) error {
	_, err := s.db.Exec(`DELETE FROM bookmarks WHERE id=?`, id)
	return err
}
