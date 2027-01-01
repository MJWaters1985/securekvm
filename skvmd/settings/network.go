// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Network settings live in /data/network.conf as KEY=value lines, read by
// /etc/init.d/S40network (which validates them again and never sources the
// file). No file means DHCP with the default hostname.
const (
	netConf     = "/data/network.conf"
	netTrial    = "/run/securekvm/network.trial"
	netScript   = "/etc/init.d/S40network"
	maxDNS      = 3
	DefaultHost = "securekvm"
	// TrialTimeout is how long a changed address has to be confirmed
	// before the previous settings come back.
	TrialTimeout = 120 * time.Second
)

var netIface = sync.OnceValue(func() string { return BoardIface(System().Board) })

// NetInterface is the network interface with the device's address.
func NetInterface() string { return netIface() }

// Network is the IPv4 configuration of the network interface.
type Network struct {
	Hostname string   `json:"hostname"`
	Mode     string   `json:"mode"`              // "dhcp" or "static"
	Address  string   `json:"address,omitempty"` // static: a.b.c.d/len
	Gateway  string   `json:"gateway,omitempty"` // static, optional
	DNS      []string `json:"dns"`               // static: required; DHCP: overrides the server's
}

var labelRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Validate normalises n and checks it. Errors are written for the user.
func (n *Network) Validate() error {
	n.Hostname = strings.TrimSpace(n.Hostname)
	if n.Hostname == "" {
		n.Hostname = DefaultHost
	}
	if !labelRE.MatchString(n.Hostname) {
		return errors.New("hostname: letters, digits and hyphens only (up to 63, no dots)")
	}
	var dns []string
	for _, d := range n.DNS {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		a, err := netip.ParseAddr(d)
		if err != nil || !a.Is4() || a.IsUnspecified() || a.IsMulticast() {
			return fmt.Errorf("DNS server %q: enter an IPv4 address", d)
		}
		dns = append(dns, a.String())
	}
	if len(dns) > maxDNS {
		return fmt.Errorf("at most %d DNS servers", maxDNS)
	}
	n.DNS = dns
	switch n.Mode {
	case "dhcp":
		n.Address, n.Gateway = "", ""
		return nil
	case "static":
	default:
		return errors.New("mode must be dhcp or static")
	}
	p, err := netip.ParsePrefix(strings.TrimSpace(n.Address))
	if err != nil || !p.Addr().Is4() {
		return errors.New("address: enter IPv4 address/prefix length, e.g. 192.0.2.10/24")
	}
	a := p.Addr()
	if p.Bits() < 8 || p.Bits() > 30 {
		return errors.New("address: prefix length must be between 8 and 30")
	}
	if !a.IsGlobalUnicast() && !a.IsPrivate() {
		return errors.New("address: not a usable unicast address")
	}
	if a == p.Masked().Addr() || a == broadcast(p) {
		return errors.New("address: that is the network or broadcast address of the subnet")
	}
	n.Address = p.String()
	if g := strings.TrimSpace(n.Gateway); g != "" {
		ga, err := netip.ParseAddr(g)
		if err != nil || !ga.Is4() {
			return errors.New("gateway: enter an IPv4 address")
		}
		if !p.Masked().Contains(ga) || ga == a || ga == p.Masked().Addr() || ga == broadcast(p) {
			return errors.New("gateway: must be another host address in the same subnet")
		}
		n.Gateway = ga.String()
	} else {
		n.Gateway = ""
	}
	if len(n.DNS) == 0 {
		return errors.New("DNS: a static address needs at least one DNS server")
	}
	return nil
}

func broadcast(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	host := uint32(1)<<(32-p.Bits()) - 1
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= host
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

func (n Network) encode() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "HOSTNAME=%s\nMODE=%s\n", n.Hostname, n.Mode)
	if n.Mode == "static" {
		fmt.Fprintf(&b, "ADDRESS=%s\n", n.Address)
		if n.Gateway != "" {
			fmt.Fprintf(&b, "GATEWAY=%s\n", n.Gateway)
		}
	}
	if len(n.DNS) > 0 {
		fmt.Fprintf(&b, "DNS=%s\n", strings.Join(n.DNS, " "))
	}
	return []byte(b.String())
}

func decodeNetwork(path string) Network {
	n := Network{Hostname: DefaultHost, Mode: "dhcp"}
	f, err := os.Open(path)
	if err != nil {
		return n
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "HOSTNAME":
			n.Hostname = v
		case "MODE":
			n.Mode = v
		case "ADDRESS":
			n.Address = v
		case "GATEWAY":
			n.Gateway = v
		case "DNS":
			n.DNS = strings.Fields(v)
		}
	}
	if n.Validate() != nil {
		return Network{Hostname: DefaultHost, Mode: "dhcp"}
	}
	return n
}

// NetStatus is what the interface is actually using right now.
type NetStatus struct {
	MAC       string   `json:"mac"`
	Addresses []string `json:"addresses"`
	Gateway   string   `json:"gateway"`
	DNS       []string `json:"dns"`
	Hostname  string   `json:"hostname"`
	Link      bool     `json:"link"`
}

// CurrentStatus reads the live state of the interface.
func CurrentStatus() NetStatus {
	st := NetStatus{}
	st.Hostname, _ = os.Hostname()
	if ifc, err := net.InterfaceByName(netIface()); err == nil {
		st.MAC = ifc.HardwareAddr.String()
		st.Link = ifc.Flags&net.FlagRunning != 0
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				ones, _ := ipn.Mask.Size()
				st.Addresses = append(st.Addresses, fmt.Sprintf("%s/%d", ipn.IP, ones))
			}
		}
	}
	st.Gateway = defaultGateway("/proc/net/route")
	if f, err := os.Open("/etc/resolv.conf"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fs := strings.Fields(sc.Text())
			if len(fs) >= 2 && fs[0] == "nameserver" {
				st.DNS = append(st.DNS, fs[1])
			}
		}
		f.Close()
	}
	return st
}

func defaultGateway(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 3 && fs[1] == "00000000" && fs[2] != "00000000" {
			var g uint32
			if _, err := fmt.Sscanf(fs[2], "%x", &g); err == nil {
				// little-endian in /proc
				return netip.AddrFrom4([4]byte{byte(g), byte(g >> 8), byte(g >> 16), byte(g >> 24)}).String()
			}
		}
	}
	return ""
}

// NetworkManager applies changes: a hostname-only change at once; an
// address change on trial, reverted after TrialTimeout unless confirmed
// (from the new address), so a mistake cannot lock the owner out.
type NetworkManager struct {
	mu       sync.Mutex
	pending  *Network
	deadline time.Time
	timer    *time.Timer
	onRevert func(reason string)

	// running: one network script at a time. Taken before mu.
	running sync.Mutex

	// for tests
	confPath, trialPath string
	run                 func(args ...string) error
	setHostname         func(string) error
}

func NewNetworkManager(onRevert func(reason string)) *NetworkManager {
	return &NetworkManager{
		onRevert: onRevert, confPath: netConf, trialPath: netTrial,
		run: func(args ...string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, netScript, args...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		setHostname: func(h string) error { return exec.Command(netScript, "hostname").Run() },
	}
}

// RecoverStaleTrial undoes a trial left behind by a restart of skvmd.
func (m *NetworkManager) RecoverStaleTrial() bool {
	if _, err := os.Stat(m.trialPath); err != nil {
		return false
	}
	_ = os.Remove(m.trialPath)
	_ = m.run("restart")
	return true
}

// Renew asks the DHCP server of a Wi-Fi network just joined for an address.
func (m *NetworkManager) Renew() error { return m.run("renew") }

// Saved returns the stored configuration.
func (m *NetworkManager) Saved() Network { return decodeNetwork(m.confPath) }

// Pending returns the configuration on trial and its deadline, if any.
func (m *NetworkManager) Pending() (*Network, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		return nil, time.Time{}
	}
	p := *m.pending
	return &p, m.deadline
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Apply validates n. It returns trial=true when the address settings
// changed and must be confirmed within TrialTimeout.
func (m *NetworkManager) Apply(n Network) (trial bool, err error) {
	if err := n.Validate(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending != nil {
		return false, errors.New("a network change is waiting for confirmation; confirm or revert it first")
	}
	cur := decodeNetwork(m.confPath)
	onlyName := cur.Mode == n.Mode && cur.Address == n.Address && cur.Gateway == n.Gateway &&
		strings.Join(cur.DNS, " ") == strings.Join(n.DNS, " ")
	if onlyName {
		if err := writeAtomic(m.confPath, n.encode(), 0o644); err != nil {
			return false, err
		}
		return false, m.setHostname(n.Hostname)
	}
	if err := os.MkdirAll(dirOf(m.trialPath), 0o700); err != nil {
		return false, err
	}
	if err := writeAtomic(m.trialPath, n.encode(), 0o644); err != nil {
		return false, err
	}
	p := n
	m.pending = &p
	m.deadline = time.Now().Add(TrialTimeout)
	m.timer = time.AfterFunc(TrialTimeout, func() { m.revert("not confirmed in time") })
	// Apply after the HTTP response has gone out on the old address.
	go func() {
		time.Sleep(500 * time.Millisecond)
		m.running.Lock()
		m.mu.Lock()
		still := m.pending == &p
		m.mu.Unlock()
		var err error
		if still { // not reverted already
			err = m.run("restart", m.trialPath)
		}
		m.running.Unlock()
		if err != nil {
			m.revert("could not apply: " + err.Error())
		}
	}()
	return true, nil
}

func dirOf(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

// Confirm keeps the settings on trial.
func (m *NetworkManager) Confirm() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		return errors.New("nothing to confirm")
	}
	if err := writeAtomic(m.confPath, m.pending.encode(), 0o644); err != nil {
		return err
	}
	m.timer.Stop()
	m.pending = nil
	_ = os.Remove(m.trialPath)
	return nil
}

// Revert goes back to the saved settings now.
func (m *NetworkManager) Revert() error {
	if !m.revert("reverted by user") {
		return errors.New("nothing to revert")
	}
	return nil
}

func (m *NetworkManager) revert(reason string) bool {
	m.mu.Lock()
	if m.pending == nil {
		m.mu.Unlock()
		return false
	}
	m.timer.Stop()
	m.pending = nil
	_ = os.Remove(m.trialPath)
	m.mu.Unlock()
	m.running.Lock() // the change may still be on its way
	m.mu.Lock()
	again := m.pending != nil // another change has begun: it applies itself
	m.mu.Unlock()
	if !again {
		_ = m.run("restart")
	}
	m.running.Unlock()
	if m.onRevert != nil {
		m.onRevert(reason)
	}
	return true
}
