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

func TestAliveDoesNotRefresh(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	tok, err := a.Login("1.2.3.4", "correct horse battery", "")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Alive(tok) || a.Alive("") || a.Alive(tok[:63]+"x") {
		t.Fatal("Alive wrong for live, empty or altered token")
	}
	// Checking an open stream every few seconds must not keep the session
	// from idling out.
	for i := 0; i < 31; i++ {
		*now = now.Add(time.Minute)
		a.Alive(tok)
	}
	if a.Alive(tok) {
		t.Fatal("Alive kept the session from idling out")
	}
	tok, _ = a.Login("1.2.3.4", "correct horse battery", "")
	a.Logout(tok)
	if a.Alive(tok) {
		t.Fatal("alive after logout")
	}
	tok, _ = a.Login("1.2.3.4", "correct horse battery", "")
	for i := 0; i < 13; i++ { // active use, past the absolute limit
		*now = now.Add(time.Hour - time.Minute)
		a.Valid(tok)
	}
	if a.Alive(tok) {
		t.Fatal("alive past the absolute timeout")
	}
}
