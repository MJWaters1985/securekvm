// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNetworkValidate(t *testing.T) {
	ok := []Network{
		{Mode: "dhcp"},
		{Hostname: "office-kvm", Mode: "dhcp", DNS: []string{"192.0.2.53"}},
		{Mode: "static", Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}},
		{Mode: "static", Address: "10.1.2.3/8", DNS: []string{"10.0.0.1"}},
	}
	for _, n := range ok {
		if err := n.Validate(); err != nil {
			t.Errorf("%+v: %v", n, err)
		}
	}
	bad := []Network{
		{Hostname: "has.dot", Mode: "dhcp"},
		{Hostname: "bad_name", Mode: "dhcp"},
		{Hostname: "x;reboot", Mode: "dhcp"},
		{Mode: "bridge"},
		{Mode: "static", Address: "192.0.2.10", DNS: []string{"192.0.2.53"}},     // no prefix
		{Mode: "static", Address: "192.0.2.0/24", DNS: []string{"192.0.2.53"}},   // network address
		{Mode: "static", Address: "192.0.2.255/24", DNS: []string{"192.0.2.53"}}, // broadcast
		{Mode: "static", Address: "127.0.0.2/8", DNS: []string{"192.0.2.53"}},    // loopback
		{Mode: "static", Address: "192.0.2.10/31", DNS: []string{"192.0.2.53"}},  // prefix
		{Mode: "static", Address: "192.0.2.10/24", Gateway: "198.51.100.1", DNS: []string{"192.0.2.53"}},
		{Mode: "static", Address: "192.0.2.10/24", Gateway: "192.0.2.10", DNS: []string{"192.0.2.53"}},
		{Mode: "static", Address: "192.0.2.10/24"},                                // no DNS
		{Mode: "dhcp", DNS: []string{"1.1.1.1", "1.0.0.1", "9.9.9.9", "8.8.8.8"}}, // too many
		{Mode: "dhcp", DNS: []string{"2001:db8::1"}},
		{Mode: "dhcp", DNS: []string{"1.1.1.1\nMODE=static"}},
	}
	for _, n := range bad {
		if err := n.Validate(); err == nil {
			t.Errorf("%+v accepted", n)
		}
	}
}

func TestEncodeDecode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "network.conf")
	n := Network{Hostname: "office-kvm", Mode: "static", Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53", "192.0.2.54"}}
	if err := n.Validate(); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p, n.encode(), 0o644)
	got := decodeNetwork(p)
	if got.Address != n.Address || got.Gateway != n.Gateway || strings.Join(got.DNS, ",") != "192.0.2.53,192.0.2.54" || got.Hostname != "office-kvm" {
		t.Fatalf("%+v", got)
	}
	os.WriteFile(p, []byte("MODE=static\nADDRESS=garbage\n"), 0o644)
	if got := decodeNetwork(p); got.Mode != "dhcp" {
		t.Fatalf("invalid file not ignored: %+v", got)
	}
}

func testManager(t *testing.T) (*NetworkManager, *[]string, *sync.Mutex) {
	dir := t.TempDir()
	var calls []string
	var mu sync.Mutex
	m := NewNetworkManager(nil)
	m.confPath = filepath.Join(dir, "network.conf")
	m.trialPath = filepath.Join(dir, "run", "network.trial")
	m.run = func(args ...string) error {
		mu.Lock()
		calls = append(calls, strings.Join(args, " "))
		mu.Unlock()
		return nil
	}
	m.setHostname = func(string) error { mu.Lock(); calls = append(calls, "hostname"); mu.Unlock(); return nil }
	return m, &calls, &mu
}

func TestTrialConfirm(t *testing.T) {
	m, calls, mu := testManager(t)
	trial, err := m.Apply(Network{Mode: "static", Address: "192.0.2.10/24", Gateway: "192.0.2.1", DNS: []string{"192.0.2.53"}})
	if err != nil || !trial {
		t.Fatalf("%v %v", trial, err)
	}
	if _, err := m.Apply(Network{Mode: "dhcp"}); err == nil {
		t.Fatal("second change accepted during trial")
	}
	time.Sleep(700 * time.Millisecond)
	if err := m.Confirm(); err != nil {
		t.Fatal(err)
	}
	if m.Saved().Address != "192.0.2.10/24" {
		t.Fatal("not saved")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*calls) != 1 || !strings.HasPrefix((*calls)[0], "restart ") {
		t.Fatalf("calls %v", *calls)
	}
}

func TestTrialRevertAndHostnameOnly(t *testing.T) {
	m, calls, mu := testManager(t)
	var reason string
	m.onRevert = func(r string) { reason = r }
	if _, err := m.Apply(Network{Mode: "static", Address: "192.0.2.10/24", DNS: []string{"192.0.2.53"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.Revert(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond) // the delayed apply must not run after a revert
	if m.Saved().Mode != "dhcp" || reason == "" {
		t.Fatalf("saved %+v reason %q", m.Saved(), reason)
	}
	trial, err := m.Apply(Network{Hostname: "office-kvm", Mode: "dhcp"})
	if err != nil || trial {
		t.Fatalf("hostname-only: %v %v", trial, err)
	}
	if m.Saved().Hostname != "office-kvm" {
		t.Fatal("hostname not saved")
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(*calls, "|") != "restart|hostname" {
		t.Fatalf("calls %v", *calls)
	}
}
