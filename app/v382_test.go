package main

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestCleanFolderPath(t *testing.T) {
	cases := map[string]string{
		"":                        "",
		"  Work / 2026 \\ Tax  ":  "Work/2026/Tax",
		"../../etc/passwd":        "etc/passwd",
		"///Receipts//June///":    "Receipts/June",
		"./notes/.":               "notes",
	}
	for in, want := range cases {
		if got := cleanFolderPath(in); got != want {
			t.Fatalf("cleanFolderPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFileUploadFolderAndPatchMove(t *testing.T) {
	srv, _ := newTestServer(t, "pass123")
	mux := http.NewServeMux()
	mux.HandleFunc("/api/auth/login", srv.handleLogin)
	mux.HandleFunc("/api/files", srv.requireAuth(srv.handleFiles))
	mux.HandleFunc("/api/files/", srv.requireAuth(srv.handleFileByID))
	cookie := loginCookie(t, mux, "pass123")

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("entity_type", "inbox")
	_ = mw.WriteField("folder", " Work / ../Receipts ")
	fw, _ := mw.CreateFormFile("file", "invoice.txt")
	_, _ = fw.Write([]byte("hello receipt"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("upload failed: %d %s", rr.Code, rr.Body.String())
	}
	var uploaded FileItem
	_ = json.Unmarshal(rr.Body.Bytes(), &uploaded)
	if uploaded.Folder != "Work/Receipts" {
		t.Fatalf("expected sanitized folder Work/Receipts, got %q", uploaded.Folder)
	}

	// Move + rename + edit note via PATCH
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/files/"+strconv.FormatInt(uploaded.ID, 10),
		strings.NewReader(`{"folder":"Taxes/2026","notes":"Q4 receipt","orig_name":"q4-invoice.txt"}`))
	patchReq.AddCookie(cookie)
	patchRR := httptest.NewRecorder()
	mux.ServeHTTP(patchRR, patchReq)
	if patchRR.Code != http.StatusOK {
		t.Fatalf("patch failed: %d %s", patchRR.Code, patchRR.Body.String())
	}
	var updated FileItem
	_ = json.Unmarshal(patchRR.Body.Bytes(), &updated)
	if updated.Folder != "Taxes/2026" || updated.Notes != "Q4 receipt" || updated.OrigName != "q4-invoice.txt" {
		t.Fatalf("unexpected updated file: %+v", updated)
	}

	// Clearing folder reverts to default (empty string)
	clrReq := httptest.NewRequest(http.MethodPatch, "/api/files/"+strconv.FormatInt(uploaded.ID, 10),
		strings.NewReader(`{"folder":""}`))
	clrReq.AddCookie(cookie)
	clrRR := httptest.NewRecorder()
	mux.ServeHTTP(clrRR, clrReq)
	if clrRR.Code != http.StatusOK {
		t.Fatalf("clear folder failed: %d %s", clrRR.Code, clrRR.Body.String())
	}
	var cleared FileItem
	_ = json.Unmarshal(clrRR.Body.Bytes(), &cleared)
	if cleared.Folder != "" || cleared.OrigName != "q4-invoice.txt" {
		t.Fatalf("expected cleared folder while keeping orig_name, got %+v", cleared)
	}
}
