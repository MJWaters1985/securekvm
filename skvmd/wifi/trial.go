// SPDX-License-Identifier: GPL-2.0-only

package wifi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// TrialTime is how long a network joined from the web page has to be
// confirmed (over that network) before the previous one comes back, so that
// a mistake cannot lock out an owner who is not at the device.
const TrialTime = 2 * time.Minute

type trial struct {
	c        Config
	joining  bool // false: joined, waiting to be confirmed
	deadline time.Time
	timer    *time.Timer
}

// State is what the web page shows. It never holds a password.
type State struct {
	Connected bool      `json:"connected"`
	Name      string    `json:"name,omitempty"` // the network in use
	Bars      int       `json:"bars,omitempty"`
	Saved     string    `json:"saved,omitempty"`
	Country   string    `json:"country,omitempty"`
	Joining   string    `json:"joining,omitempty"`
	Trial     string    `json:"trial,omitempty"` // joined, to be confirmed by Deadline
	Deadline  time.Time `json:"deadline,omitzero"`
	Error     string    `json:"error,omitempty"` // of the last change
}

// State reports the connection, the saved network and a change on trial.
func (m *Manager) State(ctx context.Context) State {
	var s State
	if st, err := m.Status(ctx); err != nil {
		s.Error = err.Error()
	} else if st.Connected {
		s.Connected, s.Name = true, Name(st.SSID)
		if sig, ok := m.signal(ctx); ok {
			s.Bars = Network{Signal: sig}.Bars()
		}
	}
	if c, err := Load(m.Saved); err != nil {
		s.Error = err.Error()
	} else if c != nil {
		s.Saved, s.Country = Name(c.SSID), c.Country
	}
	m.tmu.Lock()
	defer m.tmu.Unlock()
	if m.lastErr != "" {
		s.Error = m.lastErr
	}
	if t := m.trial; t != nil && t.joining {
		s.Joining = Name(t.c.SSID)
	} else if t != nil {
		s.Trial, s.Deadline = Name(t.c.SSID), t.deadline
	}
	return s
}

// OnTrial reports a joined network that waits to be confirmed.
func (m *Manager) OnTrial() (deadline time.Time, ok bool) {
	m.tmu.Lock()
	defer m.tmu.Unlock()
	if m.trial == nil || m.trial.joining {
		return time.Time{}, false
	}
	return m.trial.deadline, true
}

// Try joins c in the background, after delay (the web page's answer goes out
// over the old network first). It is saved by Keep; if joining fails or Keep
// doesn't come within TrialTime, the network used before comes back.
func (m *Manager) Try(c Config, delay time.Duration) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if !m.mu.TryLock() {
		return ErrBusy
	}
	m.tmu.Lock()
	defer m.tmu.Unlock()
	if m.trial != nil {
		m.mu.Unlock()
		return errors.New("a Wi-Fi change is waiting for confirmation; keep it or go back first")
	}
	t := &trial{c: c, joining: true}
	m.trial, m.lastErr = t, ""
	go func() {
		defer m.mu.Unlock()
		time.Sleep(delay)
		err := m.try(context.Background(), &t.c)
		if err != nil {
			err = m.goBack(err)
		}
		m.renew()
		m.tmu.Lock()
		if err != nil {
			m.trial, m.lastErr = nil, err.Error()
		} else {
			t.joining = false
			t.deadline = time.Now().Add(m.trialTime())
			t.timer = time.AfterFunc(m.trialTime(), func() { m.revert(t, "not confirmed in time") })
		}
		m.tmu.Unlock()
		if err != nil {
			m.event("wifi_failed", Name(t.c.SSID)+": "+err.Error())
		}
	}()
	return nil
}

// Keep saves the network on trial.
func (m *Manager) Keep() error {
	m.tmu.Lock()
	defer m.tmu.Unlock()
	if m.trial == nil || m.trial.joining {
		return errors.New("nothing to confirm")
	}
	if err := m.save(m.trial.c); err != nil {
		return err
	}
	m.trial.timer.Stop()
	m.trial = nil
	return nil
}

// Revert goes back to the saved network now.
func (m *Manager) Revert() error {
	m.tmu.Lock()
	t := m.trial
	m.tmu.Unlock()
	if t == nil || !m.revert(t, "reverted by user") {
		return errors.New("nothing to revert")
	}
	return nil
}

func (m *Manager) revert(t *trial, reason string) bool {
	m.tmu.Lock()
	if m.trial != t || t.joining {
		m.tmu.Unlock()
		return false
	}
	t.timer.Stop()
	m.trial = nil
	m.tmu.Unlock()
	go func() { // waits for a scan to end; the web page's answer goes out
		time.Sleep(m.revertDelay())
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.goBack(nil); err != nil {
			m.tmu.Lock()
			m.lastErr = err.Error()
			m.tmu.Unlock()
		}
		m.renew()
		m.event("wifi_reverted", Name(t.c.SSID)+": "+reason)
	}()
	return true
}

// Recover undoes a trial left behind by a restart of privd: whatever is
// active and not saved goes. It reports whether there was one.
func (m *Manager) Recover(ctx context.Context) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	active, err := os.ReadFile(m.ActiveConf)
	if err != nil {
		return false // the Wi-Fi service was never set up
	}
	c, _ := Load(m.Saved)
	want, err := supplicantConf(c, m.CtrlDir)
	if err != nil || bytes.Equal(active, want) {
		return false
	}
	_ = m.use(ctx, c)
	m.renew()
	return true
}

func (m *Manager) save(c Config) error {
	b, err := json.Marshal(c)
	if err == nil {
		err = writeFile(m.Saved, b, 0)
	}
	if err != nil {
		return errors.New("connected, but the settings could not be saved")
	}
	return nil
}

func (m *Manager) renew() {
	if m.Renew != nil {
		m.Renew()
	}
}

func (m *Manager) event(name, detail string) {
	if m.Event != nil {
		m.Event(name, detail)
	}
}

func (m *Manager) trialTime() time.Duration {
	if m.trialFor != 0 {
		return m.trialFor
	}
	return TrialTime
}

func (m *Manager) revertDelay() time.Duration {
	if m.trialFor != 0 { // tests
		return 0
	}
	return 500 * time.Millisecond
}
