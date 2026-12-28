package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"sync"
	"time"
)

var exitVPNMu sync.Mutex

type ExitVPNStatus struct {
	Installed      bool   `json:"installed"`
	Mode           string `json:"mode"`
	WgUp           bool   `json:"wg_up"`
	WgHandshakeAge int    `json:"wg_handshake_age"`
	XrayRunning    bool   `json:"xray_running"`
	ExitIP         string `json:"exit_ip"`
}

func runExitMode(arg string, timeout time.Duration) (ExitVPNStatus, error) {
	if !envEnabled("PORTAL_ENABLE_STB_TOOLS") {
		return ExitVPNStatus{Installed: false}, nil
	}
	bin := "/usr/sbin/exit-mode"
	if _, err := exec.LookPath(bin); err != nil {
		return ExitVPNStatus{Installed: false}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, arg).Output()
	if err != nil {
		return ExitVPNStatus{Installed: true}, err
	}
	var st ExitVPNStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return ExitVPNStatus{Installed: true}, err
	}
	st.Installed = true
	return st, nil
}

func (s *Server) handleExitVPN(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		arg := "status"
		timeout := 4 * time.Second
		if r.URL.Query().Get("probe") == "1" {
			arg = "probe"
			timeout = 8 * time.Second
		}
		st, err := runExitMode(arg, timeout)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)

	case http.MethodPost:
		var body struct {
			Mode string `json:"mode"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if body.Mode != "wg" && body.Mode != "vless" && body.Mode != "off" {
			writeErr(w, http.StatusBadRequest, "mode must be wg, vless, or off")
			return
		}
		if !exitVPNMu.TryLock() {
			writeErr(w, http.StatusConflict, "exit VPN switch already in progress")
			return
		}
		defer exitVPNMu.Unlock()

		st, err := runExitMode(body.Mode, 15*time.Second)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, st)

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
