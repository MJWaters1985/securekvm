// SPDX-License-Identifier: GPL-2.0-only

package wifi

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConfNothingInjected(t *testing.T) {
	c := Config{SSID: []byte("a\"\n}\nnetwork={"), Security: WPA2, Password: "x\"}#secret1", Country: "US"}
	b, err := supplicantConf(&c, "/run/w")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Count(s, "network={") != 1 || strings.Contains(s, `"`) || strings.Contains(s, "secret1") {
		t.Errorf("name or password not encoded:\n%s", s)
	}
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l != "}" && !strings.Contains(l, "=") {
			t.Errorf("unexpected line %q", l)
		}
	}
}

func TestPSK(t *testing.T) {
	// IEEE 802.11-2012 M.4.2, test case 1.
	c := Config{SSID: []byte("IEEE"), Security: WPA2, Password: "password"}
	b, _ := supplicantConf(&c, "/run/w")
	if !strings.Contains(string(b), "psk=f42c6fc52df0ebef9ebb4b90b38a5f902e83fe1b135a70e23aed762e9710a12e\n") {
		t.Errorf("wrong key:\n%s", b)
	}
}

func TestWPA3Only(t *testing.T) {
	c := Config{SSID: []byte("n"), Security: WPA3, Password: "password"}
	b, _ := supplicantConf(&c, "/run/w")
	if s := string(b); strings.Contains(s, "PSK") || strings.Contains(s, "psk=") || !strings.Contains(s, "ieee80211w=2") {
		t.Errorf("WPA3 network could be joined with WPA2:\n%s", s)
	}
}

func TestValidate(t *testing.T) {
	for _, c := range []Config{
		{Security: Open},
		{SSID: make([]byte, 33), Security: Open},
		{SSID: []byte("n"), Security: WPA2, Password: "short"},
		{SSID: []byte("n"), Security: WPA2, Password: strings.Repeat("a", 64)},
		{SSID: []byte("n"), Security: WPA2, Password: "line\nbreak"},
		{SSID: []byte("n"), Security: Unsupported},
		{SSID: []byte("n"), Security: Open, Country: "us\n"},
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%+v accepted", c)
		} else if c.Password != "" && strings.Contains(err.Error(), c.Password) {
			t.Error("the error shows the password")
		}
	}
}

func TestSecurity(t *testing.T) {
	for flags, want := range map[string]Security{
		"[ESS]":                Open,
		"[WPA2-PSK-CCMP][ESS]": WPA2,
		"[WPA-PSK-TKIP][WPA2-PSK-CCMP+TKIP][ESS]":  Unsupported,
		"[WPA2-PSK+SAE-CCMP][ESS]":                 WPA2,
		"[WPA2-SAE-CCMP][ESS]":                     WPA3,
		"[RSN-SAE-CCMP][ESS]":                      WPA3,
		"[RSN-OWE-CCMP][ESS]":                      OWE,
		"[WPA2-EAP-CCMP][ESS]":                     Unsupported,
		"[WPA-PSK-TKIP][ESS]":                      Unsupported,
		"[WEP][ESS]":                               Unsupported,
		"[WPA2-PSK-CCMP-preauth][WPS][ESS][UTF-8]": WPA2,
	} {
		if got := security(flags); got != want {
			t.Errorf("%s: %s, want %s", flags, got, want)
		}
	}
}

const results = "bssid / frequency / signal level / flags / ssid\n" +
	"02:00:00:00:00:01\t2412\t-70\t[WPA2-PSK-CCMP][ESS]\tHome\n" +
	"02:00:00:00:00:02\t5180\t-50\t[WPA2-PSK-CCMP][ESS]\tHome\n" +
	"02:00:00:00:00:03\t5180\t-40\t[ESS]\tCaf\\xc3\\xa9\n" +
	"02:00:00:00:00:04\t5180\t-40\t[ESS]\t\n" +
	"02:00:00:00:00:05\t5180\t-40\t[ESS]\t\\x00\\x00\n" +
	"02:00:00:00:00:06\t5180\t-90\t[ESS]\tbad\\x0a\\e[2J\n" +
	"garbage\n"

func TestParseScan(t *testing.T) {
	l := parseScan(results)
	var names []string
	for _, n := range l {
		names = append(names, Name(n.SSID))
	}
	if got := strings.Join(names, "|"); got != "Café|Home|bad??[2J" {
		t.Errorf("%q", got)
	}
	if l[1].Signal != -50 {
		t.Errorf("Home: %d", l[1].Signal)
	}
	if Name([]byte("a\u202eb\xff")) != "a?b?" {
		t.Errorf("%q", Name([]byte("a\u202eb\xff")))
	}
}

func FuzzParse(f *testing.F) {
	f.Add(results)
	f.Add("x\n\t\t1\t\t\\x")
	f.Fuzz(func(t *testing.T, s string) {
		for _, n := range parseScan(s) {
			if len(n.SSID) == 0 || len(n.SSID) > 32 {
				t.Fatal("bad length")
			}
			Name(n.SSID)
		}
	})
}

// fake is a wpa_supplicant that knows one network and its password.
type fake struct {
	mu       sync.Mutex
	conf     string
	good     string // the conf line of the right password
	commands []string
	state    string
	disabled bool
}

func start(t *testing.T, good string) (*Manager, *fake) {
	dir, err := os.MkdirTemp("", "wifi") // short: socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	m := &Manager{Iface: "wlan0", CtrlDir: dir, Dir: dir, ActiveConf: filepath.Join(dir, "conf"),
		Saved: filepath.Join(dir, "saved"), JoinTimeout: 300 * time.Millisecond, poll: 5 * time.Millisecond}
	c, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "wlan0"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	k := &fake{good: good, state: "DISCONNECTED"}
	go func() {
		b := make([]byte, 4096)
		for {
			n, from, err := c.ReadFromUnix(b)
			if err != nil {
				return
			}
			c.WriteToUnix([]byte(k.answer(string(b[:n]), m.ActiveConf)), from)
		}
	}()
	return m, k
}

func (k *fake) answer(cmd, conf string) string {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.commands = append(k.commands, cmd)
	switch cmd {
	case "RECONFIGURE":
		b, _ := os.ReadFile(conf)
		k.conf = string(b)
		k.state, k.disabled = "SCANNING", false
		if strings.Contains(k.conf, "ssid=486f6d65\n") {
			if strings.Contains(k.conf, k.good) {
				k.state = "COMPLETED"
			} else {
				k.disabled = true
			}
		}
		return "OK\n"
	case "STATUS":
		return "wpa_state=" + k.state + "\nssid=Home\n"
	case "LIST_NETWORKS":
		if k.disabled {
			return "network id / ssid / bssid / flags\n0\tHome\tany\t[TEMP-DISABLED]\n"
		}
		return "network id / ssid / bssid / flags\n"
	case "SCAN":
		return "FAIL-BUSY\n"
	case "SCAN_RESULTS":
		return results
	}
	return "UNKNOWN COMMAND\n"
}

func TestJoin(t *testing.T) {
	ctx := context.Background()
	m, k := start(t, "sae_password=636f72726563742031") // "correct 1"
	if l, err := m.Scan(ctx); err != nil || len(l) != 3 {
		t.Fatal(l, err)
	}
	home := Config{SSID: []byte("Home"), Security: WPA2, Password: "correct 1"}
	if err := m.Join(ctx, home); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(m.Saved); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal("saved settings:", fi, err)
	}
	// A wrong password or a missing network brings the old one back.
	bad := home
	bad.Password = "incorrect"
	if err := m.Join(ctx, bad); !errors.Is(err, ErrPassword) {
		t.Errorf("wrong password: %v", err)
	}
	if err := m.Join(ctx, Config{SSID: []byte("Gone"), Security: Open}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing network: %v", err)
	}
	if c, err := Load(m.Saved); err != nil || c.Password != "correct 1" {
		t.Error("the saved network changed:", err)
	}
	k.mu.Lock()
	if k.state != "COMPLETED" {
		t.Error("the old network did not come back")
	}
	k.mu.Unlock()
	if left, _ := filepath.Glob(filepath.Join(m.CtrlDir, "skvmd-*")); len(left) > 0 {
		t.Error("sockets left behind:", left)
	}
}

func TestDamagedSettings(t *testing.T) {
	m, _ := start(t, "")
	os.WriteFile(m.Saved, []byte("{"), 0o600)
	if err := m.WriteActive(); err == nil {
		t.Error("damage not reported")
	}
	if b, err := os.ReadFile(m.ActiveConf); err != nil || strings.Contains(string(b), "network=") {
		t.Errorf("%v\n%s", err, b)
	}
}
