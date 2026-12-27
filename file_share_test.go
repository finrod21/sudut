package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestFileShareEmbedAndLimits(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")
	srv.publicURL = "https://portal.example.com"

	// 1. Rejects >20 MB file for public share
	bigFile, err := srv.store.addFileRecord(FileItem{
		OrigName: "huge.zip", StoredName: "huge_none.zip", MimeType: "application/zip", SizeBytes: 21 << 20, EntityType: "inbox",
	})
	if err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/files/"+strconv.FormatInt(bigFile.ID, 10)+"/shares", strings.NewReader(`{}`))
	srv.handleFileByID(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >20 MB share, got %d %s", rr.Code, rr.Body.String())
	}

	// 2. Small text file share with passcode + max_downloads=1
	content := "hello embed world"
	stored := "embed_test.txt"
	if err := os.WriteFile(filepath.Join(srv.store.uploadsDir, stored), []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
	smallFile, err := srv.store.addFileRecord(FileItem{
		OrigName: "hello.txt", StoredName: stored, MimeType: "text/plain; charset=utf-8", SizeBytes: int64(len(content)), EntityType: "inbox",
	})
	if err != nil {
		t.Fatal(err)
	}

	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/files/"+strconv.FormatInt(smallFile.ID, 10)+"/shares",
		strings.NewReader(`{"label":"Note","password":"pw","expires_hours":24,"max_downloads":1}`))
	srv.handleFileByID(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create file share failed: %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		Share FileShare `json:"share"`
		Token string    `json:"token"`
		URL   string    `json:"url"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	if created.URL != "https://portal.example.com/r/f/"+created.Token {
		t.Fatalf("unexpected url: %s", created.URL)
	}

	// Viewer HTML renders
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/r/f/"+created.Token, nil)
	srv.handlePublicChatPage(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Shared File") {
		t.Fatalf("expected 200 viewer page, got %d", rr.Code)
	}

	// Raw blocked before unlock
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/f/"+created.Token+"/raw", nil)
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before unlock, got %d", rr.Code)
	}

	// Unlock succeeds
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/public/chat/f/"+created.Token+"/unlock", strings.NewReader(`{"password":"pw"}`))
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("unlock failed: %d", rr.Code)
	}
	cookies := rr.Result().Cookies()

	// Inline raw preview does NOT consume download quota
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/f/"+created.Token+"/raw", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != content {
		t.Fatalf("unexpected inline raw: %d %q", rr.Code, rr.Body.String())
	}

	// Download consumes quota (1/1)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/public/chat/f/"+created.Token+"/raw?dl=1", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	srv.handlePublicChatAPI(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download failed: %d %s", rr.Code, rr.Header().Get("Content-Disposition"))
	}

	// Second access returns 404 (exhausted)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/r/f/"+created.Token, nil)
	srv.handlePublicChatPage(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after download limit, got %d", rr.Code)
	}
}
