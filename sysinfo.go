package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type ServiceState struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

type SystemInfo struct {
	Kernel        string         `json:"kernel"`
	Arch          string         `json:"arch"`
	SysUptimeSec  int64          `json:"sys_uptime_sec"`
	LoadAvg       string         `json:"load_avg"`
	CPUTempC      *float64       `json:"cpu_temp_c,omitempty"`
	MemTotalKB    int64          `json:"mem_total_kb"`
	MemAvailKB    int64          `json:"mem_avail_kb"`
	MountReadOnly bool           `json:"mount_read_only"`
	StorageAlerts []string       `json:"storage_alerts"`
	Services      []ServiceState `json:"services"`
}

func readSystemInfo(dataDir string) SystemInfo {
	si := SystemInfo{
		Arch:          runtime.GOARCH,
		StorageAlerts: []string{},
		Services:      []ServiceState{},
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		si.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			if f, err := strconv.ParseFloat(fields[0], 64); err == nil {
				si.SysUptimeSec = int64(f)
			}
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) >= 3 {
			si.LoadAvg = strings.Join(fields[:3], " ")
		}
	}
	if matches, err := filepath.Glob("/sys/class/thermal/thermal_zone*/temp"); err == nil {
		for _, p := range matches {
			if b, err := os.ReadFile(p); err == nil {
				if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil && v > 0 {
					c := v / 1000.0
					if c < 150 {
						si.CPUTempC = &c
						break
					}
				}
			}
		}
	}
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, ln := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(ln, "MemTotal:") {
				fields := strings.Fields(ln)
				if len(fields) >= 2 {
					si.MemTotalKB, _ = strconv.ParseInt(fields[1], 10, 64)
				}
			} else if strings.HasPrefix(ln, "MemAvailable:") {
				fields := strings.Fields(ln)
				if len(fields) >= 2 {
					si.MemAvailKB, _ = strconv.ParseInt(fields[1], 10, 64)
				}
			}
		}
	}

	// Check if data mount turned read-only (critical SD/USB/ext4 warning)
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		bestLen := -1
		bestOpts := ""
		for _, ln := range strings.Split(string(b), "\n") {
			fields := strings.Fields(ln)
			if len(fields) < 4 {
				continue
			}
			mp := fields[1]
			if strings.HasPrefix(dataDir, mp) && len(mp) > bestLen {
				bestLen = len(mp)
				bestOpts = fields[3]
			}
		}
		for _, opt := range strings.Split(bestOpts, ",") {
			if opt == "ro" {
				si.MountReadOnly = true
				si.StorageAlerts = append(si.StorageAlerts, "Data mount is READ-ONLY!")
			}
		}
	}

	// Scan /proc/<pid>/comm (pure Go, zero exec) for core STB services
	running := map[string]bool{}
	if entries, err := os.ReadDir("/proc"); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if len(name) == 0 || name[0] < '0' || name[0] > '9' {
				continue
			}
			if comm, err := os.ReadFile(filepath.Join("/proc", name, "comm")); err == nil {
				running[strings.TrimSpace(string(comm))] = true
			}
		}
	}
	for _, svc := range []string{"portal", "netbird", "smbd", "rclone", "dockerd", "containerd"} {
		si.Services = append(si.Services, ServiceState{Name: svc, Running: running[svc]})
	}

	// Lightweight dmesg scan for recent USB disconnect / ext4 / I/O errors (opt-in host tool)
	if envEnabled("PORTAL_ENABLE_STB_TOOLS") {
		if _, err := exec.LookPath("dmesg"); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "dmesg").Output(); err == nil {
				for _, ln := range strings.Split(string(out), "\n") {
					low := strings.ToLower(ln)
					if strings.Contains(low, "usb ") && strings.Contains(low, "disconnect") ||
						strings.Contains(low, "ext4-fs error") ||
						strings.Contains(low, "buffer i/o error") ||
						strings.Contains(low, "i/o error, dev") {
						s := strings.TrimSpace(ln)
						if len(s) > 140 {
							s = s[:140]
						}
						si.StorageAlerts = append(si.StorageAlerts, s)
					}
				}
				if len(si.StorageAlerts) > 5 {
					si.StorageAlerts = si.StorageAlerts[len(si.StorageAlerts)-5:]
				}
			}
		}
	}

	return si
}
