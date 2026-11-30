// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bufio"
	"context"
	"encoding/csv"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// SyncStatus summarises chrony's view of the clock.
type SyncStatus struct {
	Synced  bool    `json:"synced"`
	Source  string  `json:"source,omitempty"`
	Stratum int     `json:"stratum,omitempty"`
	Offset  float64 `json:"offset"` // seconds
	Leap    string  `json:"leap,omitempty"`
}

// TimeSync asks chronyd (over its local socket) how it is doing.
func TimeSync() SyncStatus {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "chronyc", "-n", "-c", "tracking").Output()
	if err != nil {
		return SyncStatus{Leap: "chronyd not answering"}
	}
	return parseTracking(string(out))
}

func parseTracking(s string) SyncStatus {
	rec, err := csv.NewReader(strings.NewReader(s)).Read()
	if err != nil || len(rec) < 14 {
		return SyncStatus{Leap: "unknown"}
	}
	st := SyncStatus{Source: rec[1], Leap: rec[len(rec)-1]}
	st.Stratum, _ = strconv.Atoi(rec[2])
	st.Offset, _ = strconv.ParseFloat(rec[4], 64)
	st.Synced = st.Leap != "Not synchronised" && st.Stratum > 0 && st.Stratum < 16
	if !st.Synced {
		st.Source = ""
	}
	return st
}

// SystemInfo is read-only information for the System section.
type SystemInfo struct {
	Board   string  `json:"board"`
	Version string  `json:"version"`
	Kernel  string  `json:"kernel"`
	Uptime  float64 `json:"uptime"`
}

func System() SystemInfo {
	si := SystemInfo{}
	if f, err := os.Open("/etc/securekvm-release"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, _ := strings.Cut(sc.Text(), "=")
			switch k {
			case "SECUREKVM_BOARD":
				si.Board = v
			case "SECUREKVM_VERSION":
				si.Version = v
			}
		}
		f.Close()
	}
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		si.Kernel = strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		si.Uptime, _ = strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	}
	return si
}
