// SPDX-License-Identifier: GPL-2.0-only

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// TOTP per RFC 6238: HMAC-SHA1, 30 s steps, 6 digits (what every
// authenticator app supports). One step of clock skew is accepted either way.
const (
	totpStep   = 30
	totpDigits = 6
	totpSkew   = 1
)

var (
	ErrCodeRequired = errors.New("authenticator code required")
	ErrClockNotSet  = errors.New("the KVM's clock is not synchronised yet; try again in a minute")
	// earliestPlausible guards against a clock that has not been set since boot.
	earliestPlausible = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit secret, base32 encoded.
func NewTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

// TOTPURI is the otpauth:// URI authenticator apps import.
func TOTPURI(secret, account string) string {
	v := url.Values{}
	v.Set("secret", secret)
	v.Set("issuer", "securekvm")
	v.Set("algorithm", "SHA1")
	v.Set("digits", fmt.Sprint(totpDigits))
	v.Set("period", fmt.Sprint(totpStep))
	return "otpauth://totp/" + url.PathEscape("securekvm:"+account) + "?" + v.Encode()
}

func hotp(key []byte, counter uint64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < totpDigits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", totpDigits, v%mod)
}

// totpMatch returns the matching time step for code at now, or -1.
func totpMatch(secret, code string, now time.Time) int64 {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(code) != totpDigits {
		return -1
	}
	step := now.Unix() / totpStep
	match := int64(-1)
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		if subtle.ConstantTimeCompare([]byte(hotp(key, uint64(step+d))), []byte(code)) == 1 {
			match = step + d
		}
	}
	return match
}

// VerifyTOTP checks a code against a secret at the current time (used when
// enrolling, before the secret is saved).
func VerifyTOTP(secret, code string) bool {
	return totpMatch(secret, code, time.Now()) >= 0
}

// totpPath is the secret file next to the password file.
func (a *Auth) totpPath() string { return filepath.Join(filepath.Dir(a.path), "totp") }

// totpSecret reads the secret on every login, so enabling or disabling TOTP
// over SSH takes effect without restarting skvmd. "" means disabled.
func (a *Auth) totpSecret() (string, error) {
	b, err := os.ReadFile(a.totpPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// TOTPEnabled reports whether logins need an authenticator code.
func (a *Auth) TOTPEnabled() bool {
	s, err := a.totpSecret()
	return err != nil || s != "" // fail closed if the file is unreadable
}

// SetTOTP saves (or with secret "" removes) the TOTP secret in dir.
func SetTOTP(dir, secret string) error {
	p := filepath.Join(dir, "totp")
	if secret == "" {
		err := os.Remove(p)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if _, err := b32.DecodeString(secret); err != nil {
		return errors.New("invalid secret")
	}
	return writeSecretFile(p, []byte(secret+"\n"))
}
