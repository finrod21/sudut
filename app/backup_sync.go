package main

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	rcloneMu     sync.Mutex
	reSafeRemote = regexp.MustCompile(`^[A-Za-z0-9._-]+:[A-Za-z0-9._/@-]*$`)
)

type RcloneStatus struct {
	Installed   bool     `json:"installed"`
	Remotes     []string `json:"remotes"`
	Remote      string   `json:"remote"`
	SyncUploads bool     `json:"sync_uploads"`
	AutoSync    bool     `json:"auto_sync"`
	LastSync    string   `json:"last_sync"`
	LastStatus  string   `json:"last_status"`
	Running     bool     `json:"running"`
}

func (s *Store) rcloneStatus() RcloneStatus {
	st := RcloneStatus{
		Remotes: []string{},
	}
	if !envEnabled("PORTAL_ENABLE_RCLONE") {
		return st
	}
	if _, err := exec.LookPath("rclone"); err == nil {
		st.Installed = true
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "rclone", "listremotes").Output(); err == nil {
			for _, ln := range strings.Split(string(out), "\n") {
				ln = strings.TrimSpace(ln)
				if ln != "" {
					st.Remotes = append(st.Remotes, ln)
				}
			}
		}
	}
	st.Remote, _ = s.getSetting("rclone_remote")
	up, _ := s.getSetting("rclone_sync_uploads")
	st.SyncUploads = up == "1"
	auto, _ := s.getSetting("rclone_auto_sync")
	st.AutoSync = auto == "1"
	st.LastSync, _ = s.getSetting("rclone_last_sync")
	st.LastStatus, _ = s.getSetting("rclone_last_status")
	st.Running = !rcloneMu.TryLock()
	if !st.Running {
		rcloneMu.Unlock()
	}
	return st
}

func (s *Store) runRcloneBackupSync() (string, error) {
	if !envEnabled("PORTAL_ENABLE_RCLONE") {
		return "", fmt.Errorf("rclone backup sync is disabled (set PORTAL_ENABLE_RCLONE=1)")
	}
	if _, err := exec.LookPath("rclone"); err != nil {
		return "", fmt.Errorf("rclone not installed")
	}
	remote, _ := s.getSetting("rclone_remote")
	remote = strings.TrimRight(strings.TrimSpace(remote), "/")
	if remote == "" {
		return "", fmt.Errorf("no rclone remote configured in Settings")
	}
	if !reSafeRemote.MatchString(remote) {
		return "", fmt.Errorf("invalid rclone remote format (expected e.g. gdrive-crypt:portal)")
	}
	if !rcloneMu.TryLock() {
		return "", fmt.Errorf("backup sync already running")
	}
	defer rcloneMu.Unlock()

	// Fresh snapshot first
	if _, err := s.createBackup(14); err != nil {
		_ = s.setSetting("rclone_last_status", "snapshot error: "+err.Error())
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// Copy backups/
	cmd := exec.CommandContext(ctx, "rclone", "copy", s.backupsDir, remote+"/backups", "--fast-list", "--transfers=2")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 240 {
			msg = msg[len(msg)-240:]
		}
		errMsg := fmt.Sprintf("backups sync failed: %v %s", err, msg)
		_ = s.setSetting("rclone_last_status", errMsg)
		_ = s.setSetting("rclone_last_sync", nowISO())
		return "", fmt.Errorf("%s", errMsg)
	}

	summary := "ok (backups)"
	up, _ := s.getSetting("rclone_sync_uploads")
	if up == "1" {
		ucmd := exec.CommandContext(ctx, "rclone", "copy", s.uploadsDir, remote+"/uploads", "--fast-list", "--transfers=2")
		uout, uerr := ucmd.CombinedOutput()
		if uerr != nil {
			msg := strings.TrimSpace(string(uout))
			if len(msg) > 240 {
				msg = msg[len(msg)-240:]
			}
			errMsg := fmt.Sprintf("uploads sync failed: %v %s", uerr, msg)
			_ = s.setSetting("rclone_last_status", errMsg)
			_ = s.setSetting("rclone_last_sync", nowISO())
			return "", fmt.Errorf("%s", errMsg)
		}
		summary = "ok (backups + uploads)"
	}
	_ = s.setSetting("rclone_last_sync", nowISO())
	_ = s.setSetting("rclone_last_status", summary)
	return summary, nil
}
