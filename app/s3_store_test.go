package main

import (
	"bytes"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestS3EncryptedMediaStoreRangeAndMigrate(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}

	fakeS3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			http.Error(w, "missing sigv4", http.StatusForbidden)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects[key] = b
			w.WriteHeader(http.StatusOK)
		case http.MethodHead:
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			b, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rng := r.Header.Get("Range")
			if strings.HasPrefix(rng, "bytes=") {
				parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
				start, _ := strconv.Atoi(parts[0])
				end, _ := strconv.Atoi(parts[1])
				if end >= len(b) {
					end = len(b) - 1
				}
				w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(b[start : end+1])
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			_, _ = w.Write(b)
		case http.MethodDelete:
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer fakeS3.Close()

	resetS3ConfigForTest()
	defer resetS3ConfigForTest()
	t.Setenv("PORTAL_VAULT_KEY", "test-s3-vault-key-v420")
	t.Setenv("PORTAL_S3_ENDPOINT", fakeS3.URL)
	t.Setenv("PORTAL_S3_BUCKET", "sudut-test")
	t.Setenv("PORTAL_S3_PREFIX", "tenants/demo/uploads")
	t.Setenv("PORTAL_S3_ACCESS_KEY", "AKTEST")
	t.Setenv("PORTAL_S3_SECRET_KEY", "SKTEST")

	dir := t.TempDir()
	plain := make([]byte, 200*1024+77)
	_, _ = rand.Read(plain)
	copy(plain[0:18], []byte("TOP-SECRET-HEADER!"))

	// 1. Streaming upload encrypts, PUTs to S3, and removes local copy
	dst := filepath.Join(dir, "video.mp4")
	n, _, err := saveUploadedStream(dst, bytes.NewReader(plain), int64(len(plain)+1024), nil)
	if err != nil || n != int64(len(plain)) {
		t.Fatalf("saveUploadedStream s3 failed: n=%d err=%v", n, err)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("expected local file to be removed after S3 upload")
	}
	rawObj := objects["sudut-test/tenants/demo/uploads/video.mp4"]
	if !bytes.HasPrefix(rawObj, mediaEncMagic) || bytes.Contains(rawObj, []byte("TOP-SECRET-HEADER!")) {
		t.Fatal("S3 object is not SUDENC1 encrypted or leaked plaintext!")
	}

	// 2. Full GET + cross-chunk Range seek straight from S3
	rr := httptest.NewRecorder()
	serveMediaFile(rr, httptest.NewRequest(http.MethodGet, "/raw", nil), dst)
	if rr.Code != http.StatusOK || !bytes.Equal(rr.Body.Bytes(), plain) {
		t.Fatalf("full S3 serve failed: code=%d len=%d", rr.Code, rr.Body.Len())
	}
	reqRng := httptest.NewRequest(http.MethodGet, "/raw", nil)
	reqRng.Header.Set("Range", "bytes=65500-140000")
	rrRng := httptest.NewRecorder()
	serveMediaFile(rrRng, reqRng, dst)
	if rrRng.Code != http.StatusPartialContent || !bytes.Equal(rrRng.Body.Bytes(), plain[65500:140001]) {
		t.Fatalf("S3 Range serve failed: code=%d len=%d", rrRng.Code, rrRng.Body.Len())
	}

	// 3. Migrate existing local plaintext file -> encrypted & uploaded -> deleted locally
	leg := filepath.Join(dir, "legacy.jpg")
	legData := []byte("legacy-photo-bytes-secret-999")
	_ = os.WriteFile(leg, legData, 0o640)
	up, skip, err := migrateUploadsToS3(dir, true)
	if err != nil || up != 1 || skip != 0 {
		t.Fatalf("migrateUploadsToS3 failed: up=%d skip=%d err=%v", up, skip, err)
	}
	if _, err := os.Stat(leg); !os.IsNotExist(err) {
		t.Fatal("expected legacy file removed after verified S3 migrate")
	}
	rawLeg := objects["sudut-test/tenants/demo/uploads/legacy.jpg"]
	if !bytes.HasPrefix(rawLeg, mediaEncMagic) || bytes.Contains(rawLeg, legData) {
		t.Fatal("migrated S3 object is not encrypted!")
	}

	// 4. removeUploadedBlob cleans S3 objects on rollback (e.g. quota exceeded)
	removeUploadedBlob(dst)
	if _, exists := objects["sudut-test/tenants/demo/uploads/video.mp4"]; exists {
		t.Fatal("expected removeUploadedBlob to delete S3 object")
	}

	// 5. Refuse S3 upload when PORTAL_VAULT_KEY is unset (no naked S3 uploads!)
	t.Setenv("PORTAL_VAULT_KEY", "")
	_, _, err = saveUploadedStream(filepath.Join(dir, "nope.bin"), bytes.NewReader([]byte("naked")), 1024, nil)
	if err == nil {
		t.Fatal("expected S3 upload without PORTAL_VAULT_KEY to be rejected")
	}
}
