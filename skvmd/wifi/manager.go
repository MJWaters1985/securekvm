// SPDX-License-Identifier: GPL-2.0-only

package wifi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"skvmd/sandbox"
)

// Errors Join and Scan return, written for the user.
var (
	ErrPassword = errors.New("wrong password")
	ErrNotFound = errors.New("could not connect to the network")
	ErrBusy     = errors.New("another Wi-Fi change is running")
)

// Manager talks to wpa_supplicant, which runs with ActiveConf (in /run) as
// its configuration. A network is saved only after it was joined.
type Manager struct {
	Iface      string // "wlan0"
	CtrlDir    string // "/run/wpa_supplicant", its own
	Dir        string // "/run/wifi", ours: the service can only read in it
	ActiveConf string // "/run/wifi/wpa_supplicant.conf"
	Saved      string // "/data/wifi.json"
	// The user and group wpa_supplicant runs as (User); 0: ours (tests).
	UID, GID int

	JoinTimeout time.Duration // 0: 30 s
	poll        time.Duration // 0: 500 ms (tests)

	// Renew gets a new address after the network changed; Event is for the
	// audit log. Both may be nil.
	Renew func()
	Event func(name, detail string)

	mu sync.Mutex // held while the connection is being changed or scanning

	tmu      sync.Mutex // guards the rest; taken after mu
	trial    *trial
	lastErr  string
	trialFor time.Duration // 0: TrialTime (tests)
}

// New is the manager for the device's own files (S39wifi: the same).
func New(iface string) *Manager {
	m := &Manager{Iface: iface, CtrlDir: "/run/wpa_supplicant", Dir: "/run/wifi",
		ActiveConf: "/run/wifi/wpa_supplicant.conf", Saved: "/data/wifi.json"}
	if uid, gid, err := sandbox.Lookup(User); err == nil {
		m.UID, m.GID = uid, gid
	}
	return m
}

var sockets atomic.Uint64

// command sends one request and returns the answer.
func (m *Manager) command(ctx context.Context, cmd string) (string, error) {
	// Datagram sockets answer to the sender's address, so ours needs one.
	local := filepath.Join(m.Dir, fmt.Sprintf("skvmd-%d-%d", os.Getpid(), sockets.Add(1)))
	os.Remove(local)
	c, err := net.DialUnix("unixgram", &net.UnixAddr{Name: local, Net: "unixgram"},
		&net.UnixAddr{Name: filepath.Join(m.CtrlDir, m.Iface), Net: "unixgram"})
	if err != nil {
		return "", errors.New("the Wi-Fi service is not running")
	}
	defer os.Remove(local)
	defer c.Close()
	if m.UID != 0 { // or it can't answer
		if err := os.Lchown(local, m.UID, m.GID); err != nil {
			return "", err
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	if _, err := c.Write([]byte(cmd)); err != nil {
		return "", errors.New("the Wi-Fi service does not answer")
	}
	buf := make([]byte, 64<<10)
	n, err := c.Read(buf)
	if err != nil {
		return "", errors.New("the Wi-Fi service does not answer")
	}
	return string(buf[:n]), nil
}

func (m *Manager) ok(ctx context.Context, cmd string) error {
	r, err := m.command(ctx, cmd)
	if err == nil && strings.TrimSpace(r) != "OK" {
		err = fmt.Errorf("the Wi-Fi service refused: %s", strings.TrimSpace(r))
	}
	return err
}

func (m *Manager) wait(ctx context.Context) error {
	p := m.poll
	if p == 0 {
		p = 500 * time.Millisecond
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(p):
		return nil
	}
}

// Scan looks for networks for a few seconds.
func (m *Manager) Scan(ctx context.Context) ([]Network, error) {
	if !m.mu.TryLock() {
		return nil, ErrBusy
	}
	defer m.mu.Unlock()
	r, err := m.command(ctx, "SCAN")
	if err != nil {
		return nil, err
	}
	// FAIL-BUSY: a scan is running already; its results will do.
	if r = strings.TrimSpace(r); r != "OK" && r != "FAIL-BUSY" {
		return nil, fmt.Errorf("the scan failed: %s", r)
	}
	for range 8 {
		if err := m.wait(ctx); err != nil {
			return nil, err
		}
	}
	if r, err = m.command(ctx, "SCAN_RESULTS"); err != nil {
		return nil, err
	}
	return parseScan(r), nil
}

// Status is the connection's state.
type Status struct {
	Connected bool
	SSID      []byte
}

// Status asks what the device is connected to.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	r, err := m.command(ctx, "STATUS")
	if err != nil {
		return Status{}, err
	}
	var s Status
	for _, l := range strings.Split(r, "\n") {
		k, v, _ := strings.Cut(l, "=")
		switch k {
		case "wpa_state":
			s.Connected = v == "COMPLETED"
		case "ssid":
			s.SSID, _ = unescape(v)
		}
	}
	return s, nil
}

// signal is the connection's strength in dBm.
func (m *Manager) signal(ctx context.Context) (int, bool) {
	r, err := m.command(ctx, "SIGNAL_POLL")
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(r, "\n") {
		if v, ok := strings.CutPrefix(l, "RSSI="); ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			return n, err == nil && n < 0
		}
	}
	return 0, false
}

// use makes c (nil: none) the network wpa_supplicant works with.
func (m *Manager) use(ctx context.Context, c *Config) error {
	b, err := supplicantConf(c, m.CtrlDir)
	if err != nil {
		return err
	}
	if err := writeFile(m.ActiveConf, b, m.GID); err != nil {
		return err
	}
	return m.ok(ctx, "RECONFIGURE")
}

// User is the account wpa_supplicant runs under. What it reads comes from
// the air, from anyone nearby, so it must not be root.
const User = "wifi"

// Prepare makes the directories in /run and writes the configuration, before
// wpa_supplicant starts. The error may be only about the saved network.
func (m *Manager) Prepare() error {
	for _, d := range []struct {
		path     string
		mode     os.FileMode
		uid, gid int
	}{{m.Dir, 0o710, 0, m.GID}, {m.CtrlDir, 0o700, m.UID, m.GID}} {
		if err := os.MkdirAll(d.path, 0o700); err != nil {
			return err
		}
		if err := os.Lchown(d.path, d.uid, d.gid); err != nil {
			return err
		}
		if err := os.Chmod(d.path, d.mode); err != nil {
			return err
		}
	}
	return m.WriteActive()
}

// WriteActive writes wpa_supplicant's configuration from the saved network,
// before it starts. Damaged settings mean no network, so that the owner can
// set one up on the screen.
func (m *Manager) WriteActive() error {
	c, loadErr := Load(m.Saved)
	b, err := supplicantConf(c, m.CtrlDir)
	if err != nil {
		return err
	}
	return errors.Join(loadErr, writeFile(m.ActiveConf, b, m.GID))
}

// Join connects to c and saves it, for the owner at the device: it takes the
// place of a network on trial. If it fails, the saved network comes back.
func (m *Manager) Join(ctx context.Context, c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if !m.mu.TryLock() {
		return ErrBusy
	}
	defer m.mu.Unlock()
	m.tmu.Lock()
	if m.trial != nil { // not joining: that holds mu
		m.trial.timer.Stop()
		m.trial = nil
	}
	m.lastErr = ""
	m.tmu.Unlock()
	if c.Country == "" { // the screen doesn't ask for it
		if old, _ := Load(m.Saved); old != nil {
			c.Country = old.Country
		}
	}
	err := m.try(ctx, &c)
	if err == nil {
		err = m.save(c)
	}
	if err != nil {
		err = m.goBack(err)
	}
	m.renew()
	return err
}

// goBack makes the saved network the active one again and returns err, with
// the reason added if that failed too. The caller holds mu.
func (m *Manager) goBack(err error) error {
	old, _ := Load(m.Saved)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if rerr := m.use(ctx, old); rerr != nil {
		return errors.Join(err, fmt.Errorf("going back to the saved network failed: %w", rerr))
	}
	return err
}

func (m *Manager) try(ctx context.Context, c *Config) error {
	t := m.JoinTimeout
	if t == 0 {
		t = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, t)
	defer cancel()
	if err := m.use(ctx, c); err != nil {
		return err
	}
	for {
		if m.wait(ctx) != nil {
			return ErrNotFound
		}
		// After a failed login the network is set aside for a while.
		if r, err := m.command(ctx, "LIST_NETWORKS"); err == nil &&
			strings.Contains(r, "[TEMP-DISABLED]") && c.Security.NeedsPassword() {
			return ErrPassword
		}
		if s, err := m.Status(ctx); err == nil && s.Connected && bytes.Equal(s.SSID, c.SSID) {
			return nil
		}
	}
}
