// SPDX-License-Identifier: GPL-2.0-only

package auth

import (
	"encoding/base32"
	"path/filepath"
	"testing"
	"time"
)

// RFC 6238 Appendix B, SHA1 key "12345678901234567890": T=59 gives 94287082
// (8 digits), so the 6-digit code is the last six: 287082.
func TestRFC6238Vector(t *testing.T) {
	key := []byte("12345678901234567890")
	if got := hotp(key, 59/30); got != "287082" {
		t.Fatalf("got %s want 287082", got)
	}
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(key)
	if totpMatch(secret, "287082", time.Unix(59, 0)) != 1 {
		t.Fatal("totpMatch rejected the RFC vector")
	}
	if totpMatch(secret, "287083", time.Unix(59, 0)) != -1 {
		t.Fatal("wrong code accepted")
	}
}

func TestLoginWithTOTP(t *testing.T) {
	a, now := newAuth(t, "correct horse battery")
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := SetTOTP(filepath.Dir(a.path), secret); err != nil {
		t.Fatal(err)
	}
	if !a.TOTPEnabled() {
		t.Fatal("TOTP not enabled after SetTOTP")
	}
	key, _ := b32.DecodeString(secret)
	code := hotp(key, uint64(now.Unix()/totpStep))

	if _, err := a.Login("1.2.3.4", "correct horse battery", ""); err != ErrBadLogin {
		t.Fatalf("missing code: %v", err)
	}
	if _, err := a.Login("1.2.3.4", "wrong password!!", code); err != ErrBadLogin {
		t.Fatalf("wrong password with right code: %v", err)
	}
	if _, err := a.Login("1.2.3.4", "correct horse battery", code); err != nil {
		t.Fatalf("right password and code: %v", err)
	}
	if _, err := a.Login("1.2.3.4", "correct horse battery", code); err != ErrBadLogin {
		t.Fatalf("reused code accepted: %v", err)
	}
	*now = now.Add(totpStep * time.Second)
	next := hotp(key, uint64(now.Unix()/totpStep))
	if _, err := a.Login("1.2.3.4", "correct horse battery", next); err != nil {
		t.Fatalf("next code: %v", err)
	}

	*now = time.Unix(0, 0) // clock never set
	if _, err := a.Login("1.2.3.4", "correct horse battery", next); err != ErrClockNotSet {
		t.Fatalf("unset clock: %v", err)
	}

	if err := SetTOTP(filepath.Dir(a.path), ""); err != nil {
		t.Fatal(err)
	}
	if a.TOTPEnabled() {
		t.Fatal("TOTP still enabled after removal")
	}
}

func TestTOTPURI(t *testing.T) {
	u := TOTPURI("JBSWY3DPEHPK3PXP", "admin@kvm")
	want := "otpauth://totp/securekvm:admin@kvm?algorithm=SHA1&digits=6&issuer=securekvm&period=30&secret=JBSWY3DPEHPK3PXP"
	if u != want {
		t.Fatalf("got %s", u)
	}
}
