// SPDX-License-Identifier: GPL-2.0-only

// Package audit keeps a persistent, append-only record of security-relevant
// events (logins, sessions, input, settings and credential changes) as JSON
// lines in <data>/audit.log, rotated to audit.log.1 at 1 MiB.
package audit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxSize = 1 << 20

// earliestPlausible: a wall clock before this has not been set since boot
// (skvmd starts before NTP has synced).
var earliestPlausible = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Entry is one audit record.
type Entry struct {
	Time   time.Time `json:"time"`
	Event  string    `json:"event"`
	Addr   string    `json:"addr,omitempty"`
	Detail string    `json:"detail,omitempty"`
	// Uptime (seconds since boot) is set instead of a meaningful Time when
	// the event happened before the clock was synchronised.
	Uptime float64 `json:"uptime,omitempty"`
}

// Log is safe for concurrent use within one process; other processes (the
// SSH commands) append with O_APPEND, which keeps short lines intact.
type Log struct {
	mu     sync.Mutex
	path   string
	sys    *log.Logger
	now    func() time.Time
	uptime func() float64
}

// Open uses <dir>/audit.log. sys, if non-nil, also receives every event.
func Open(dir string, sys *log.Logger) *Log {
	return &Log{path: filepath.Join(dir, "audit.log"), sys: sys, now: time.Now, uptime: procUptime}
}

func procUptime() float64 {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	return f
}

// Record appends an event. Failures are reported to the system log only:
// auditing must never stop the KVM from working.
func (l *Log) Record(event, addr, detail string) {
	e := Entry{Time: l.now().UTC(), Event: event, Addr: addr, Detail: detail}
	if e.Time.Before(earliestPlausible) {
		e.Uptime = l.uptime()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	b = append(b, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sys != nil {
		l.sys.Printf("audit: %s addr=%s %s", event, addr, detail)
	}
	if st, err := os.Stat(l.path); err == nil && st.Size()+int64(len(b)) > maxSize {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		if l.sys != nil {
			l.sys.Printf("audit: %v", err)
		}
		return
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil && l.sys != nil {
		l.sys.Printf("audit: %v", err)
	}
}

// Recent returns up to n newest entries, newest first.
func (l *Log) Recent(n int) []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var lines [][]byte
	for _, p := range []string{l.path + ".1", l.path} {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 64<<10), 64<<10)
		for sc.Scan() {
			lines = append(lines, append([]byte(nil), sc.Bytes()...))
		}
	}
	out := make([]Entry, 0, n)
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		var e Entry
		if json.Unmarshal(lines[i], &e) == nil {
			out = append(out, e)
		}
	}
	return out
}
