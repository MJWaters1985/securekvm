// SPDX-License-Identifier: GPL-2.0-only

package auth

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newAuth(t *testing.T, pw string) (*Auth, *time.Time) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "password")
	if pw != "" {
		if err := SetPassword(p, pw); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("password file mode %v, want 0600", st.Mode().Perm())
		}
	}
	a, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	a.now = func() time.Time { return now }
	return a, &now
}

func TestNoPasswordMeansNoLogin(t *testing.T) {
	a, _ := newAuth(t, "")
	if a.PasswordSet() {
		t.Fatal("PasswordSet with no file")
	}
	if _, err := a.Login("1.2.3.4", "anything-at-all", ""); err != ErrNoPassword {
		t.Fatalf("got %v, want ErrNoPassword", err)
	}
}

func TestShortPasswordRejected(t *testing.T) {
	if err := SetPassword(filepath.Join(t.TempDir(), "p"), "short"); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestLoginSessionLifecycle(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	if _, err := a.Login("1.2.3.4", "wrong password!!", ""); err != ErrBadLogin {
		t.Fatalf("wrong password: %v", err)
	}
	tok, err := a.Login("1.2.3.4", "correct horse battery", "")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid(tok) {
		t.Fatal("fresh session invalid")
	}
	if a.Valid(tok[:63]+"0") && tok[63] != '0' {
		t.Fatal("altered token accepted")
	}
	*now = now.Add(29 * time.Minute)
	if !a.Valid(tok) {
		t.Fatal("session expired before idle timeout")
	}
	*now = now.Add(31 * time.Minute)
	if a.Valid(tok) {
		t.Fatal("session survived idle timeout")
	}
	tok, _ = a.Login("1.2.3.4", "correct horse battery", "")
	a.Logout(tok)
	if a.Valid(tok) {
		t.Fatal("session survived logout")
	}
}

func TestThrottlePerAddress(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	for i := 0; i < freeFailures+1; i++ {
		if _, err := a.Login("5.6.7.8", "wrong password!!", ""); err != ErrBadLogin {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.Login("5.6.7.8", "correct horse battery", ""); err != ErrThrottled {
		t.Fatalf("expected throttle, got %v", err)
	}
	// Other addresses are unaffected.
	if _, err := a.Login("9.9.9.9", "correct horse battery", ""); err != nil {
		t.Fatalf("other address: %v", err)
	}
	*now = now.Add(2 * time.Second)
	if _, err := a.Login("5.6.7.8", "correct horse battery", ""); err != nil {
		t.Fatalf("after back-off: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	a, _ := newAuth(t, "correct horse battery")
	keep, err := a.Login("1.2.3.4", "correct horse battery", "")
	if err != nil {
		t.Fatal(err)
	}
	other, _ := a.Login("5.6.7.8", "correct horse battery", "")
	if err := a.ChangePassword("1.2.3.4", "wrong password!!", "", "new password here", keep); err != ErrBadLogin {
		t.Fatalf("wrong current password: %v", err)
	}
	if err := a.ChangePassword("1.2.3.4", "correct horse battery", "", "short", keep); err == nil {
		t.Fatal("short new password accepted")
	}
	if err := a.ChangePassword("1.2.3.4", "correct horse battery", "", "new password here", keep); err != nil {
		t.Fatal(err)
	}
	if !a.Valid(keep) || a.Valid(other) {
		t.Fatal("sessions not handled: caller must stay, others must end")
	}
	if _, err := a.Login("1.2.3.4", "correct horse battery", ""); err != ErrBadLogin {
		t.Fatal("old password still works")
	}
	b, err := Load(a.path) // persisted
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Login("1.2.3.4", "new password here", ""); err != nil {
		t.Fatalf("new password after reload: %v", err)
	}
}

func TestIdle(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	login := func() string {
		t.Helper()
		tok, err := a.Login("1.2.3.4", "correct horse battery", "")
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	tok := login()
	if !a.Valid(tok) || a.Valid("") || a.Valid(tok[:63]+"x") {
		t.Fatal("Valid wrong for live, empty or altered token")
	}
	// What a page asks every few seconds must not keep the session alive.
	for i := 0; i < 31; i++ {
		if left := a.Remaining(tok); left != time.Duration(30-i)*time.Minute {
			t.Fatalf("%v left after %d minutes", left, i)
		}
		*now = now.Add(time.Minute)
		a.Valid(tok)
	}
	if a.Valid(tok) || a.Remaining(tok) != 0 {
		t.Fatal("asking kept the session from idling out")
	}
	// It stays out, but an image it attached goes on.
	a.Touch(tok)
	if a.Valid(tok) {
		t.Fatal("activity brought an idled session back")
	}
	if err := a.SetIdleMinutes(720); err != nil || a.Valid(tok) {
		t.Fatal("a longer idle time brought an idled session back", err)
	}
	if !a.Attached(tok) {
		t.Fatal("an attached image ended with the idle time")
	}
	*now = now.Add(12 * time.Hour)
	if a.Attached(tok) {
		t.Fatal("an attached image outlived the longest session")
	}
	tok = login()
	a.Logout(tok)
	if a.Valid(tok) || a.Attached(tok) {
		t.Fatal("alive after logout")
	}
	tok = login()
	if err := a.ChangePassword("1.2.3.4", "correct horse battery", "", "another long password", ""); err != nil {
		t.Fatal(err)
	}
	if a.Valid(tok) || a.Attached(tok) {
		t.Fatal("alive after a password change")
	}
}

func TestLongestSession(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	tok, _ := a.Login("1.2.3.4", "correct horse battery", "")
	for i := 0; i < 25; i++ { // active use, past the longest time
		*now = now.Add(29 * time.Minute)
		a.Touch(tok)
		if live := a.Valid(tok); live != (i < 24) {
			t.Fatalf("after %d minutes: %v", (i+1)*29, live)
		}
	}
}

func TestIdleSetting(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	if a.IdleMinutes() != 30 {
		t.Fatalf("default %d", a.IdleMinutes())
	}
	for _, n := range []int{-1, 0, 1, 31, 721, 1 << 30} {
		if a.SetIdleMinutes(n) == nil {
			t.Errorf("%d accepted", n)
		}
	}
	tok, _ := a.Login("1.2.3.4", "correct horse battery", "")
	*now = now.Add(6 * time.Minute)
	if err := a.SetIdleMinutes(5); err != nil {
		t.Fatal(err)
	}
	if a.Valid(tok) {
		t.Error("a shorter time doesn't hold for an open session")
	}
	b, err := Load(a.path)
	if err != nil || b.IdleMinutes() != 5 {
		t.Fatalf("not saved: %d, %v", b.IdleMinutes(), err)
	}
	for _, bad := range []string{"", "x", "0", "7", "-30"} {
		if err := os.WriteFile(a.idlePath(), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, _ := Load(a.path); b.IdleMinutes() != 30 {
			t.Errorf("%q: %d minutes", bad, b.IdleMinutes())
		}
	}
}

func TestDropOldest(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	login := func() string {
		t.Helper()
		tok, err := a.Login("1.2.3.4", "correct horse battery", "")
		if err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
		return tok
	}
	used := login() // the oldest, but in use
	var idle []string
	for len(idle) < maxSessions-1 {
		idle = append(idle, login())
	}
	*now = now.Add(29 * time.Minute)
	a.Touch(used)
	*now = now.Add(29 * time.Minute)
	last := login()
	if !a.Valid(used) || !a.Valid(last) {
		t.Fatal("a session in use was dropped before one that idled out")
	}
	if a.Attached(idle[0]) || !a.Attached(idle[1]) {
		t.Fatal("not the oldest idle session was dropped")
	}
}
