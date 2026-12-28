package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestStorageQuotaAndHostToolGating(t *testing.T) {
	srv, h := newTestServer(t, "ownerpass")
	cookie := loginCookie(t, h, "ownerpass")

	// 1. Storage quota blocks files exceeding limit
	srv.store.storageLimitBytes = 100
	if _, err := srv.store.addFileRecord(FileItem{
		OrigName: "ok.bin", StoredName: "ok_q.bin", MimeType: "application/octet-stream", SizeBytes: 60, EntityType: "inbox",
	}); err != nil {
		t.Fatalf("expected 60B within 100B quota, got %v", err)
	}
	if _, err := srv.store.addFileRecord(FileItem{
		OrigName: "over.bin", StoredName: "over_q.bin", MimeType: "application/octet-stream", SizeBytes: 50, EntityType: "inbox",
	}); err == nil {
		t.Fatalf("expected quota error for 60+50 > 100 bytes")
	}

	// 1b. /api/health reports quota and hides host filesystem path & host system internals when quota is set
	t.Setenv("PORTAL_ENABLE_STB_TOOLS", "0")
	rec := doJSON(h, http.MethodGet, "/api/health", nil, cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("health status: %d", rec.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if int64(health["storage_limit_bytes"].(float64)) != 100 || int64(health["storage_used_bytes"].(float64)) != 60 || int64(health["storage_free_bytes"].(float64)) != 40 {
		t.Fatalf("unexpected quota fields: %+v", health)
	}
	hdd := health["hdd"].(map[string]any)
	if hdd["path"] != "" || int64(hdd["total_bytes"].(float64)) != 100 || int64(hdd["used_bytes"].(float64)) != 60 {
		t.Fatalf("expected quota-masked hdd in health, got %+v", hdd)
	}
	sys := health["system"].(map[string]any)
	if sys["kernel"] != "" || int64(sys["mem_total_kb"].(float64)) != 0 || len(sys["services"].([]any)) != 0 {
		t.Fatalf("expected empty host system info under quota, got %+v", sys)
	}

	// 2. Host shell tools default OFF
	t.Setenv("PORTAL_ENABLE_STB_TOOLS", "0")
	st, err := runExitMode("status", 0)
	if err != nil || st.Installed {
		t.Fatalf("expected exit VPN disabled when PORTAL_ENABLE_STB_TOOLS=0, got %+v err=%v", st, err)
	}
	t.Setenv("PORTAL_ENABLE_RCLONE", "0")
	rc := srv.store.rcloneStatus()
	if rc.Installed {
		t.Fatalf("expected rclone disabled when PORTAL_ENABLE_RCLONE=0")
	}
	if _, err := srv.store.runRcloneBackupSync(); err == nil {
		t.Fatalf("expected rclone sync refused when PORTAL_ENABLE_RCLONE=0")
	}
}
