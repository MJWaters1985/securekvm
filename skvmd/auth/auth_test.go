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
