package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestMediaCryptoChunkedEncryptRangeAndMigrate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PORTAL_VAULT_KEY", "unit-test-vault-key-v410")

	// 1. Multi-chunk random binary (> 3 chunks, 210 KiB) with a recognizable marker
	plain := make([]byte, 210*1024+137)
	if _, err := rand.Read(plain); err != nil {
		t.Fatalf("rand: %v", err)
	}
	copy(plain[0:16], []byte("PNG-SECRET-HEAD!"))
	copy(plain[100000:100020], []byte("MID-PAYLOAD-MARKER!!"))

	dst := filepath.Join(dir, "sample.bin")
	h := sha256.New()
	n, _, err := saveUploadedStream(dst, bytes.NewReader(plain), int64(len(plain)+1024), h)
	if err != nil {
		t.Fatalf("saveUploadedStream: %v", err)
	}
	if n != int64(len(plain)) {
		t.Fatalf("expected written=%d, got %d", len(plain), n)
	}
	wantSHA := sha256.Sum256(plain)
	if hex.EncodeToString(h.Sum(nil)) != hex.EncodeToString(wantSHA[:]) {
		t.Fatal("plaintext SHA-256 mismatch during streaming encrypt")
	}

	// Verify disk file is encrypted (no naked plaintext!)
	rawDisk, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read rawDisk: %v", err)
	}
	if !bytes.HasPrefix(rawDisk, mediaEncMagic) {
		t.Fatal("expected SUDENC1 magic header on disk")
	}
	if bytes.Contains(rawDisk, []byte("PNG-SECRET-HEAD!")) || bytes.Contains(rawDisk, []byte("MID-PAYLOAD-MARKER!!")) {
		t.Fatal("plaintext marker leaked to disk!")
	}

	// 2. Full GET via serveMediaFile
	rr := httptest.NewRecorder()
	serveMediaFile(rr, httptest.NewRequest(http.MethodGet, "/raw", nil), dst)
	if rr.Code != http.StatusOK || !bytes.Equal(rr.Body.Bytes(), plain) {
		t.Fatalf("full serve mismatch: code=%d len=%d want=%d", rr.Code, rr.Body.Len(), len(plain))
	}

	// 3. Cross-chunk HTTP Range request (bytes 65500..140000 spans chunks 0, 1, 2!)
	reqRange := httptest.NewRequest(http.MethodGet, "/raw", nil)
	reqRange.Header.Set("Range", "bytes=65500-140000")
	rrRange := httptest.NewRecorder()
	serveMediaFile(rrRange, reqRange, dst)
	if rrRange.Code != http.StatusPartialContent || !bytes.Equal(rrRange.Body.Bytes(), plain[65500:140001]) {
		t.Fatalf("range serve mismatch: code=%d len=%d want=%d", rrRange.Code, rrRange.Body.Len(), 140001-65500)
	}

	// 4. openMediaReadSeeker (used by peer relay) returns exact plaintext
	rs, _, err := openMediaReadSeeker(dst)
	if err != nil {
		t.Fatalf("openMediaReadSeeker: %v", err)
	}
	gotRS, _ := io.ReadAll(rs)
	_ = rs.Close()
	if !bytes.Equal(gotRS, plain) {
		t.Fatal("openMediaReadSeeker mismatch")
	}

	// 5. Tamper with 1 ciphertext byte -> GCM auth failure
	tampered := filepath.Join(dir, "tampered.bin")
	tb := append([]byte(nil), rawDisk...)
	tb[mediaEncHeaderSize+10] ^= 0xff
	_ = os.WriteFile(tampered, tb, 0o640)
	rrBad := httptest.NewRecorder()
	serveMediaFile(rrBad, httptest.NewRequest(http.MethodGet, "/raw", nil), tampered)
	if rrBad.Code == http.StatusOK {
		t.Fatal("expected tampered ciphertext to fail authentication")
	}

	// 6. Legacy plaintext file stays readable & migrates idempotently
	legacy := filepath.Join(dir, "legacy.txt")
	legacyData := []byte("legacy-unencrypted-hello-world")
	_ = os.WriteFile(legacy, legacyData, 0o640)
	rrLeg := httptest.NewRecorder()
	serveMediaFile(rrLeg, httptest.NewRequest(http.MethodGet, "/raw", nil), legacy)
	if rrLeg.Code != http.StatusOK || !bytes.Equal(rrLeg.Body.Bytes(), legacyData) {
		t.Fatalf("legacy plaintext serve failed: %d %q", rrLeg.Code, rrLeg.Body.String())
	}

	enc, skip, err := encryptExistingUploads(dir)
	if err != nil {
		t.Fatalf("encryptExistingUploads #1: %v", err)
	}
	if enc != 1 || skip != 2 {
		t.Fatalf("expected enc=1 skip=2, got enc=%d skip=%d", enc, skip)
	}
	enc2, skip2, err := encryptExistingUploads(dir)
	if err != nil {
		t.Fatalf("encryptExistingUploads #2: %v", err)
	}
	if enc2 != 0 || skip2 != 3 {
		t.Fatalf("expected enc2=0 skip2=3, got enc=%d skip=%d", enc2, skip2)
	}
	rrLeg2 := httptest.NewRecorder()
	serveMediaFile(rrLeg2, httptest.NewRequest(http.MethodGet, "/raw", nil), legacy)
	if rrLeg2.Code != http.StatusOK || !bytes.Equal(rrLeg2.Body.Bytes(), legacyData) {
		t.Fatalf("migrated legacy serve failed: %d %q", rrLeg2.Code, rrLeg2.Body.String())
	}

	// 7. Wrong key cleanly fails AND strips immutable Cache-Control so browsers never stick on 500
	t.Setenv("PORTAL_VAULT_KEY", "wrong-key")
	rrWrong := httptest.NewRecorder()
	rrWrong.Header().Set("Cache-Control", "private, max-age=604800, immutable")
	rrWrong.Header().Set("Content-Disposition", `inline; filename="x.png"`)
	serveMediaFile(rrWrong, httptest.NewRequest(http.MethodGet, "/raw", nil), dst)
	if rrWrong.Code == http.StatusOK {
		t.Fatal("expected wrong vault key to fail")
	}
	if gotCC := rrWrong.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on error, got %q", gotCC)
	}
	if gotCD := rrWrong.Header().Get("Content-Disposition"); gotCD != "" {
		t.Fatalf("expected empty Content-Disposition on error, got %q", gotCD)
	}
}
