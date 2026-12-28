package main

import (
	"testing"
)

func TestStorageQuotaAndHostToolGating(t *testing.T) {
	srv, _ := newTestServer(t, "ownerpass")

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
