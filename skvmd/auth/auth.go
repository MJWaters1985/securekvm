// SPDX-License-Identifier: GPL-2.0-only

// Package auth handles the single admin password and browser sessions.
//
// There is no default password. For SetupWindow after the device starts,
// while no password exists, the web page lets the first visitor create it
// (Setup); after that, or once the window has passed, it can only be set
// over SSH or the serial console (`skvmd passwd`). Passwords are stored as bcrypt hashes. Failed
// logins are throttled per client address and globally.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sys/unix"
)

const (
	bcryptCost  = 12
	MinPassword = 12
	maxPassword = 72 // bcrypt limit

	absoluteTimeout = 12 * time.Hour
	maxSessions     = 16

	freeFailures  = 5                // per address before back-off starts
	maxBackoff    = 15 * time.Minute // per address
	globalPerMin  = 20               // failed attempts per minute, all addresses
	failureMemory = time.Hour
)

// SetupWindow is how long after the device starts the web page offers to
// create the admin password, while none exists.
const SetupWindow = 15 * time.Minute

var (
	ErrSetupClosed = errors.New("the setup window has closed; restart the device to reopen it for 15 minutes")
	ErrAlreadySet  = errors.New("the admin password has already been set")
	ErrNoPassword  = errors.New("no password set; run 'skvmd passwd' over SSH")
	ErrBadLogin    = errors.New("wrong password")
	ErrThrottled   = errors.New("too many failed attempts; try again later")
)

type session struct {
	created, seen time.Time
	idled         bool // needs a new login
}

type failState struct {
	count int
	until time.Time
	last  time.Time
}

// Auth is safe for concurrent use.
type Auth struct {
	path string

	mu         sync.Mutex
	idle       time.Duration
	hash       []byte
	sessions   map[string]*session
	fails      map[string]*failState
	globalFail []time.Time
	lastStep   int64 // last accepted TOTP time step (codes cannot be reused)
	now        func() time.Time
	uptime     func() time.Duration // time since the device started
}

// Load reads the password hash (if any) from path.
func Load(path string) (*Auth, error) {
	a := &Auth{path: path, sessions: map[string]*session{}, fails: map[string]*failState{}, now: time.Now, uptime: bootUptime}
	a.idle = loadIdle(a.idlePath())
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		a.hash = []byte(strings.TrimSpace(string(b)))
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, err
	}
	return a, nil
}

// PasswordSet reports whether web login is possible.
func (a *Auth) PasswordSet() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.hash) > 0
}

// bootUptime is the time since the device started, including any time
// suspended (CLOCK_BOOTTIME), so restarting skvmd does not reopen setup.
func bootUptime() time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return SetupWindow // unknown: treat setup as closed
	}
	return time.Duration(ts.Nano())
}

// SetupRemaining is how much of the setup window is left: zero once a
// password exists or the window has passed.
func (a *Auth) SetupRemaining() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.hash) > 0 {
		return 0
	}
	if left := SetupWindow - a.uptime(); left > 0 {
		return left
	}
	return 0
}

// Setup creates the first admin password during the setup window and
// returns a session for the browser that did it. Only the first caller
// succeeds: the password file is created exclusively, so a password set
// over SSH meanwhile is never overwritten.
func (a *Auth) Setup(pw string) (string, error) {
	if err := ValidatePassword(pw); err != nil {
		return "", err
	}
	if a.SetupRemaining() == 0 {
		if a.PasswordSet() {
			return "", ErrAlreadySet
		}
		return "", ErrSetupClosed
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.hash) > 0 {
		return "", ErrAlreadySet
	}
	if err := createSecretFile(a.path, append(h, '\n')); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", ErrAlreadySet
		}
		return "", err
	}
	a.hash = h
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	now := a.now()
	a.sessions[tok] = &session{created: now, seen: now}
	return tok, nil
}

// ValidatePassword enforces length limits for new passwords.
func ValidatePassword(pw string) error {
	if len(pw) < MinPassword {
		return errors.New("password must be at least 12 characters")
	}
	if len(pw) > maxPassword {
		return errors.New("password must be at most 72 bytes")
	}
	return nil
}

// SetPassword writes a new bcrypt hash to path atomically (mode 0600).
func SetPassword(path, pw string) error {
	if err := ValidatePassword(pw); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		return err
	}
	return writeSecretFile(path, append(h, '\n'))
}

// writeSecretFile replaces path atomically with a 0600 file.
func writeSecretFile(path string, b []byte) error {
	return putSecretFile(path, b, false)
}

// createSecretFile writes a 0600 file at path, failing with os.ErrExist if
// one is already there.
func createSecretFile(path string, b []byte) error {
	return putSecretFile(path, b, true)
}

func putSecretFile(path string, b []byte, exclusive bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".secret-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if exclusive {
		return os.Link(tmp.Name(), path) // atomic, and never replaces
	}
	return os.Rename(tmp.Name(), path)
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Login checks pw (and, if TOTP is enabled, code) for client addr and
// returns a new session token. A wrong password and a wrong or missing code
// give the same error, so a failure does not reveal which part was wrong.
func (a *Auth) Login(addr, pw, code string) (string, error) {
	if err := a.Verify(addr, pw, code); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	a.expireLocked(now)
	if len(a.sessions) >= maxSessions {
		a.dropOldestLocked()
	}
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	a.sessions[tok] = &session{created: now, seen: now}
	return tok, nil
}

// Verify checks the credentials without starting a session. Sensitive
// changes (password, two-factor) call it again, so a stolen session
// cookie alone cannot take over the device. Failures count towards the
// same throttling as logins.
func (a *Auth) Verify(addr, pw, code string) error {
	secret, err := a.totpSecret()
	if err != nil {
		return err // fail closed
	}
	a.mu.Lock()
	if len(a.hash) == 0 {
		a.mu.Unlock()
		return ErrNoPassword
	}
	now := a.now()
	if secret != "" && now.Before(earliestPlausible) {
		a.mu.Unlock()
		return ErrClockNotSet
	}
	if a.throttledLocked(addr, now) {
		a.mu.Unlock()
		return ErrThrottled
	}
	hash := a.hash
	a.mu.Unlock()

	// bcrypt is slow on purpose; do not hold the lock while comparing.
	okPw := len(pw) <= maxPassword && bcrypt.CompareHashAndPassword(hash, []byte(pw)) == nil

	a.mu.Lock()
	defer a.mu.Unlock()
	now = a.now()
	ok := okPw
	var step int64 = -1
	if secret != "" {
		step = totpMatch(secret, code, now)
		ok = ok && step > a.lastStep
	}
	if !ok {
		a.recordFailLocked(addr, now)
		return ErrBadLogin
	}
	if step >= 0 {
		a.lastStep = step
	}
	delete(a.fails, addr)
	return nil
}

// ChangePassword verifies the current credentials, stores newPw and ends
// every other session (keep stays logged in).
func (a *Auth) ChangePassword(addr, current, code, newPw, keep string) error {
	if err := ValidatePassword(newPw); err != nil {
		return err
	}
	if err := a.Verify(addr, current, code); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(newPw), bcryptCost)
	if err != nil {
		return err
	}
	if err := writeSecretFile(a.path, append(h, '\n')); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hash = h
	for k := range a.sessions {
		if k != keep {
			delete(a.sessions, k)
		}
	}
	return nil
}

// Dir is the state directory holding the password and TOTP secret.
func (a *Auth) Dir() string { return filepath.Dir(a.path) }

// Valid reports whether tok is a live session. Asking is not activity: what
// pages ask for by themselves must not keep a session from idling out. See
// Touch.
func (a *Auth) Valid(tok string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.findLocked(tok)
	return s != nil && !s.idled
}

// Touch counts something a person did in a live session.
func (a *Auth) Touch(tok string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.findLocked(tok); s != nil && !s.idled {
		s.seen = a.now()
	}
}

// Attached reports whether what a session left running may go on: a disk
// image read from its browser. That survives idling out, which needs a new
// login for everything else, but not a logout, a password change or the
// session's longest time.
func (a *Auth) Attached(tok string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.findLocked(tok) != nil
}

// Remaining is how long a live session has if nobody does anything.
func (a *Auth) Remaining(tok string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.findLocked(tok)
	if s == nil || s.idled {
		return 0
	}
	now := a.now()
	return min(a.idle-now.Sub(s.seen), absoluteTimeout-now.Sub(s.created))
}

// findLocked is the session with this token, also one that idled out.
func (a *Auth) findLocked(tok string) *session {
	if len(tok) != 64 {
		return nil
	}
	a.expireLocked(a.now())
	// Constant-time match against every token (there are at most 16).
	var found *session
	for k, s := range a.sessions {
		if subtle.ConstantTimeCompare([]byte(k), []byte(tok)) == 1 {
			found = s
		}
	}
	return found
}

// IdleChoices are the idle times to choose from, in minutes. The longest is
// a session's longest time, whatever is done in it.
var IdleChoices = []int{5, 10, 15, 30, 60, 120, 240, 720}

const defaultIdle = 30

func (a *Auth) idlePath() string { return filepath.Join(a.Dir(), "session-idle") }

// IdleMinutes is after how long without activity a session ends.
func (a *Auth) IdleMinutes() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return int(a.idle / time.Minute)
}

// SetIdleMinutes saves the idle time. It holds for open sessions too.
func (a *Auth) SetIdleMinutes(n int) error {
	if !slices.Contains(IdleChoices, n) {
		return errors.New("choose one of the offered times")
	}
	if err := writeSecretFile(a.idlePath(), []byte(strconv.Itoa(n)+"\n")); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.expireLocked(a.now()) // what has already idled out stays that way
	a.idle = time.Duration(n) * time.Minute
	return nil
}

// loadIdle reads the setting; the default if it is unset or damaged.
func loadIdle(path string) time.Duration {
	b, err := os.ReadFile(path)
	n, cerr := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || cerr != nil || !slices.Contains(IdleChoices, n) {
		n = defaultIdle
	}
	return time.Duration(n) * time.Minute
}

// Logout ends a session.
func (a *Auth) Logout(tok string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, tok)
}

// LogoutAll ends every session (used after a password change).
func (a *Auth) LogoutAll() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions = map[string]*session{}
}

func (a *Auth) expireLocked(now time.Time) {
	for k, s := range a.sessions {
		if now.Sub(s.created) > absoluteTimeout {
			delete(a.sessions, k)
		} else if now.Sub(s.seen) > a.idle {
			s.idled = true // for good: see Attached
		}
	}
}

// dropOldestLocked makes room: a session that idled out goes before one in use.
func (a *Auth) dropOldestLocked() {
	var oldest string
	var o *session
	for k, s := range a.sessions {
		if o == nil || s.idled && !o.idled || s.idled == o.idled && s.created.Before(o.created) {
			oldest, o = k, s
		}
	}
	delete(a.sessions, oldest)
}

func (a *Auth) throttledLocked(addr string, now time.Time) bool {
	recent := a.globalFail[:0]
	for _, t := range a.globalFail {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	a.globalFail = recent
	if len(a.globalFail) >= globalPerMin {
		return true
	}
	f := a.fails[addr]
	return f != nil && now.Before(f.until)
}

func (a *Auth) recordFailLocked(addr string, now time.Time) {
	a.globalFail = append(a.globalFail, now)
	for k, f := range a.fails {
		if now.Sub(f.last) > failureMemory {
			delete(a.fails, k)
		}
	}
	f := a.fails[addr]
	if f == nil {
		f = &failState{}
		a.fails[addr] = f
	}
	f.count++
	f.last = now
	if f.count > freeFailures {
		d := time.Second << uint(min(f.count-freeFailures-1, 10))
		if d > maxBackoff {
			d = maxBackoff
		}
		f.until = now.Add(d)
	}
}
