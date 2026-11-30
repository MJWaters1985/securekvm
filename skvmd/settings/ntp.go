// SPDX-License-Identifier: GPL-2.0-only

// Package settings manages user-changeable device settings (NTP servers).
package settings

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// NTP settings live in /data/ntp-servers ("host [nts]" per line), read by
// /etc/init.d/S48timesources. No file means the NTS defaults in
// /etc/securekvm/ntp-default.sources.
const (
	ntpFile       = "/data/ntp-servers"
	ntpDefaults   = "/etc/securekvm/ntp-default.sources"
	maxNTPServers = 8
)

type NTPServer struct {
	Host string `json:"host"`
	NTS  bool   `json:"nts"`
}

var hostnameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

func ValidHost(h string) bool {
	if net.ParseIP(h) != nil {
		return true
	}
	return len(h) <= 253 && hostnameRE.MatchString(h)
}

func parseServers(path string, prefix string) []NTPServer {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []NTPServer
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if prefix != "" {
			if fields[0] != prefix || len(fields) < 2 {
				continue
			}
			fields = fields[1:]
		}
		s := NTPServer{Host: fields[0]}
		for _, f := range fields[1:] {
			if f == "nts" {
				s.NTS = true
			}
		}
		if ValidHost(s.Host) {
			out = append(out, s)
		}
	}
	return out
}

// NTP returns whether custom servers are set, the custom list, and
// the built-in defaults.
func NTP() (custom bool, servers, defaults []NTPServer) {
	defaults = parseServers(ntpDefaults, "server")
	if _, err := os.Stat(ntpFile); err == nil {
		return true, parseServers(ntpFile, ""), defaults
	}
	return false, nil, defaults
}

// SetNTP validates and saves servers (empty list = back to defaults)
// and restarts time sync.
func SetNTP(servers []NTPServer) error {
	if len(servers) > maxNTPServers {
		return fmt.Errorf("at most %d servers", maxNTPServers)
	}
	var b strings.Builder
	for _, s := range servers {
		s.Host = strings.TrimSpace(s.Host)
		if !ValidHost(s.Host) {
			return fmt.Errorf("invalid server %q", s.Host)
		}
		b.WriteString(s.Host)
		if s.NTS {
			b.WriteString(" nts")
		}
		b.WriteByte('\n')
	}
	if len(servers) == 0 {
		if err := os.Remove(ntpFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		tmp := ntpFile + ".tmp"
		if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, ntpFile); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, script := range []string{"/etc/init.d/S48timesources", "/etc/init.d/S49chronyd"} {
		if out, err := exec.CommandContext(ctx, script, "restart").CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %v: %s", script, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}
