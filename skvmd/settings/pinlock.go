// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// PIN lock (RM4PE, skvmd/pinlock): the PIN's hash and the idle time in
// /data/pin-lock.json, and the wrong tries since the last right one in
// /data/pin-fails, so that a restart doesn't give more tries.
var (
	pinLockFile  = "/data/pin-lock.json"
	pinFailsFile = "/data/pin-fails"
	// frontPINFile held the front display's PIN before there was a lock
	// (builds up to v0.1.2-48).
	frontPINFile = "/data/front-pin.json"
)

// frontPINTimeout is the idle time of a lock that takes over that PIN.
const frontPINTimeout = 5

// PINLock is the lock's setting.
type PINLock struct {
	Hash    string `json:"hash,omitempty"` // "" while the lock is off
	Timeout int    `json:"timeout"`        // minutes without a touch until it locks; 0 = never
}

// On reports whether there is a lock.
func (p PINLock) On() bool { return p.Hash != "" }

const (
	MinPIN        = 4
	MaxPIN        = 8
	MaxPINTimeout = 60 // minutes
	// The PIN is short, so its hash protects it little; what does is that
	// only root can read it. The cost keeps a check well under a second.
	pinCost = 10
	// unreadable stands for a PIN that can't be checked: no PIN fits it.
	unreadable = "unreadable"
)

// LoadPINLock reads the setting. A file that is there but can't be read
// counts as a lock that no PIN opens (a settings reset does), not as none.
func LoadPINLock() (PINLock, error) {
	b, err := os.ReadFile(pinLockFile)
	var p PINLock
	if errors.Is(err, os.ErrNotExist) {
		// An update must not leave a device open that had a PIN. The file
		// stays, for a return to the older version; from the first change
		// on, pinLockFile is what counts.
		b, err = os.ReadFile(frontPINFile)
		if errors.Is(err, os.ErrNotExist) {
			return PINLock{}, nil
		}
		p.Timeout = frontPINTimeout
	}
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err == nil {
		err = CheckPINTimeout(p.Timeout)
	}
	if err != nil {
		return PINLock{Hash: unreadable}, fmt.Errorf("the saved PIN: %w", err)
	}
	return p, nil
}

// SavePINLock writes the setting.
func SavePINLock(p PINLock) error {
	if err := CheckPINTimeout(p.Timeout); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeAtomic(pinLockFile, append(b, '\n'), 0o600)
}

// CheckPINTimeout checks an idle time in minutes.
func CheckPINTimeout(min int) error {
	if min < 0 || min > MaxPINTimeout {
		return fmt.Errorf("the idle time must be 0 to %d minutes", MaxPINTimeout)
	}
	return nil
}

// CheckPIN checks a new PIN.
func CheckPIN(pin string) error {
	if len(pin) < MinPIN || len(pin) > MaxPIN || strings.Trim(pin, "0123456789") != "" {
		return fmt.Errorf("the PIN must have %d to %d digits", MinPIN, MaxPIN)
	}
	same, up, down := true, true, true
	for i := 1; i < len(pin); i++ {
		d := int(pin[i]) - int(pin[i-1])
		same, up, down = same && d == 0, up && d == 1, down && d == -1
	}
	if same || up || down {
		return errors.New("this PIN is too easy to guess: use one that isn't a single repeated digit or a row like 1234")
	}
	return nil
}

// HashPIN checks a new PIN and returns its hash.
func HashPIN(pin string) (string, error) {
	if err := CheckPIN(pin); err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pin), pinCost)
	return string(h), err
}

// PINMatches compares a PIN with a hash.
func PINMatches(hash, pin string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pin)) == nil
}

// PINFails is the saved number of wrong tries.
func PINFails() int {
	b, err := os.ReadFile(pinFailsFile)
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// SavePINFails saves it.
func SavePINFails(n int) error {
	if n == 0 {
		if err := os.Remove(pinFailsFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeAtomic(pinFailsFile, []byte(strconv.Itoa(n)+"\n"), 0o600)
}

// SetLocalPorts turns the RM4PE's USB ports for a keyboard and mouse
// plugged into the KVM itself, and its output for a monitor, on or off
// (kernel/drivers/misc/gsv2705.c). Without the monitor output there is no
// capture either. It tries both even if one fails.
func SetLocalPorts(usb, monitor bool) error {
	d := switchDir()
	if d == "" {
		return errors.New("this device has no port switch")
	}
	var errs []error
	for _, f := range []struct {
		name string
		on   bool
	}{{"local_usb", usb}, {"local_monitor", monitor}} {
		v := "0"
		if f.on {
			v = "1"
		}
		errs = append(errs, os.WriteFile(filepath.Join(d, f.name), []byte(v), 0))
	}
	return errors.Join(errs...)
}
