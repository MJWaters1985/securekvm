// SPDX-License-Identifier: GPL-2.0-only

package auth

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"
)

func withUptime(a *Auth, d time.Duration) { a.uptime = func() time.Duration { return d } }

func TestSetupWindow(t *testing.T) {
	a, _ := newAuth(t, "")
	withUptime(a, time.Minute)
	if got := a.SetupRemaining(); got != SetupWindow-time.Minute {
		t.Fatalf("remaining %v", got)
	}
	withUptime(a, SetupWindow)
	if a.SetupRemaining() != 0 {
		t.Fatal("window still open at its end")
	}
	if _, err := a.Setup("correct horse battery"); !errors.Is(err, ErrSetupClosed) {
		t.Fatalf("after the window: %v", err)
	}
	if a.PasswordSet() {
		t.Fatal("password set after the window")
	}
}

func TestSetupCreatesPasswordAndSession(t *testing.T) {
	a, _ := newAuth(t, "")
	withUptime(a, time.Minute)
	if _, err := a.Setup("short"); err == nil {
		t.Fatal("accepted a short password")
	}
	tok, err := a.Setup("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid(tok) {
		t.Fatal("setup session not valid")
	}
	if a.SetupRemaining() != 0 {
		t.Fatal("window open after setup")
	}
	if st, err := os.Stat(a.path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("password file: %v %v", st, err)
	}
	if _, err := a.Login("1.2.3.4", "correct horse battery", ""); err != nil {
		t.Fatalf("login after setup: %v", err)
	}
	if _, err := a.Setup("another long password"); !errors.Is(err, ErrAlreadySet) {
		t.Fatalf("second setup: %v", err)
	}
}

func TestSetupNeverOverwritesFile(t *testing.T) {
	a, _ := newAuth(t, "")
	withUptime(a, time.Minute)
	// Set over SSH while skvmd runs: the file exists, memory doesn't know.
	if err := SetPassword(a.path, "password from ssh"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Setup("password from web"); !errors.Is(err, ErrAlreadySet) {
		t.Fatalf("setup over an existing file: %v", err)
	}
	b, _ := Load(a.path)
	if _, err := b.Login("1.2.3.4", "password from ssh", ""); err != nil {
		t.Fatalf("ssh password lost: %v", err)
	}
}

func TestSetupFirstWins(t *testing.T) {
	a, _ := newAuth(t, "")
	withUptime(a, time.Minute)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.Setup("correct horse battery"); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d setups succeeded, want 1", ok)
	}
}
