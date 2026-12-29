// SPDX-License-Identifier: GPL-2.0-only

package wifi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type eventLog struct {
	mu sync.Mutex
	l  []string
}

func (e *eventLog) add(n, d string) { e.mu.Lock(); e.l = append(e.l, n+" "+d); e.mu.Unlock() }
func (e *eventLog) String() string  { e.mu.Lock(); defer e.mu.Unlock(); return strings.Join(e.l, "\n") }

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}

func (k *fake) active(s string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.Contains(k.conf, s)
}

const goodLine = "sae_password=636f72726563742031" // "correct 1"

var homeNet = Config{SSID: []byte("Home"), Security: WPA2, Password: "correct 1"}

func TestTrialKept(t *testing.T) {
	ctx := context.Background()
	m, _ := start(t, goodLine)
	m.trialFor = time.Minute
	renewed := make(chan bool, 9)
	m.Renew = func() { renewed <- true }
	if err := m.Keep(); err == nil {
		t.Error("kept nothing")
	}
	if err := m.Try(homeNet, 0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "joined", func() bool { _, ok := m.OnTrial(); return ok })
	<-renewed
	if c, _ := Load(m.Saved); c != nil {
		t.Error("saved before it was confirmed")
	}
	if err := m.Try(homeNet, 0); err == nil {
		t.Error("a second change while one is on trial")
	}
	s := m.State(ctx)
	if !s.Connected || s.Trial != "Home" || s.Saved != "" {
		t.Errorf("%+v", s)
	}
	if b, _ := json.Marshal(s); strings.Contains(string(b), "correct") {
		t.Error("the state holds the password")
	}
	if err := m.Keep(); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(m.Saved); c == nil || c.Password != "correct 1" {
		t.Error("not saved")
	}
	if s := m.State(ctx); s.Trial != "" || s.Saved != "Home" {
		t.Errorf("%+v", s)
	}
	if m.Recover(ctx) {
		t.Error("Recover undid a saved network")
	}
}

func TestTrialUndone(t *testing.T) {
	ctx := context.Background()
	for _, how := range []string{"timeout", "revert", "failed", "restart", "device"} {
		t.Run(how, func(t *testing.T) {
			m, k := start(t, goodLine)
			ev := &eventLog{}
			m.Event = ev.add
			m.trialFor = time.Minute
			if how == "timeout" {
				m.trialFor = 50 * time.Millisecond
			}
			old := Config{SSID: []byte("Old"), Security: Open}
			if err := m.save(old); err != nil {
				t.Fatal(err)
			}
			c := homeNet
			if how == "failed" {
				c.Password = "incorrect"
			}
			if err := m.Try(c, 0); err != nil {
				t.Fatal(err)
			}
			if how != "failed" && how != "timeout" {
				eventually(t, "joined", func() bool { _, ok := m.OnTrial(); return ok })
			}
			switch how {
			case "revert":
				if err := m.Revert(); err != nil {
					t.Fatal(err)
				}
				if m.Revert() == nil {
					t.Error("reverted twice")
				}
			case "restart": // privd starts again and knows nothing of the trial
				m2 := &Manager{Iface: m.Iface, CtrlDir: m.CtrlDir, Dir: m.Dir, ActiveConf: m.ActiveConf, Saved: m.Saved}
				if !m2.Recover(ctx) {
					t.Error("trial not found")
				}
			case "device": // the owner at the device chooses a network
				if err := m.Join(ctx, homeNet); err != nil {
					t.Fatal(err)
				}
				if _, ok := m.OnTrial(); ok {
					t.Error("still on trial")
				}
				if c, _ := Load(m.Saved); c == nil || string(c.SSID) != "Home" {
					t.Error("not saved")
				}
				return
			}
			eventually(t, "old network back", func() bool { return k.active("ssid=4f6c64\n") })
			if c, _ := Load(m.Saved); c == nil || string(c.SSID) != "Old" {
				t.Error("the saved network changed")
			}
			want := map[string]string{"timeout": "wifi_reverted Home: not confirmed in time",
				"revert": "wifi_reverted Home: reverted by user", "failed": "wifi_failed Home: wrong password"}[how]
			eventually(t, want, func() bool { return ev.String() == want })
			if how == "failed" {
				if s := m.State(ctx); s.Error != "wrong password" || s.Joining != "" {
					t.Errorf("%+v", s)
				}
			}
		})
	}
}

func TestBusyWhileJoining(t *testing.T) {
	m, _ := start(t, goodLine)
	if err := m.Try(homeNet, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := m.Join(context.Background(), homeNet); !errors.Is(err, ErrBusy) {
		t.Error(err)
	}
	if s := m.State(context.Background()); s.Joining != "Home" {
		t.Errorf("%+v", s)
	}
	eventually(t, "joined", func() bool { _, ok := m.OnTrial(); return ok })
}

func TestCountryKept(t *testing.T) {
	m, _ := start(t, goodLine)
	c := homeNet
	c.Country = "DE"
	if err := m.save(c); err != nil {
		t.Fatal(err)
	}
	if err := m.Join(context.Background(), homeNet); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(m.Saved); c.Country != "DE" {
		t.Error("country lost")
	}
}
