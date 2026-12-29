// SPDX-License-Identifier: GPL-2.0-only

package imgstream

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Gadget is the USB side, done by the root helper.
type Gadget interface {
	// Stream opens the kernel's end of the block device.
	Stream(size int64, cdrom bool) (io.ReadWriteCloser, error)
	// Present shows it to the managed computer; Detach takes it away.
	Present() error
	Detach() error
}

var (
	ErrBusy     = errors.New("another image is attached; detach it first")
	ErrNoResume = errors.New("this image is no longer attached")
	ErrSize     = errors.New("this file is too small or too large for a disk image")
)

// Image is what the browser says about the file.
type Image struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"` // ms since 1970, as File.lastModified
	CDROM    bool   `json:"-"`
}

// Status is shown on the web page.
type Status struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CDROM     bool   `json:"cdrom"`
	Fetched   int64  `json:"fetched"`
	Connected bool   `json:"connected"` // the browser with the file is there
	Mine      bool   `json:"mine"`      // attached by the login that asks
}

// Session is one attached image.
type Session struct {
	ID    string
	image Image
	owner string // login session
	addr  string
	src   *Source
	nbd   io.ReadWriteCloser
	start time.Time
}

// Manager holds the one image that can be attached at a time.
type Manager struct {
	Gadget Gadget
	Alive  func(token string) bool          // is this login still valid
	Event  func(event, addr, detail string) // audit log
	Logf   func(format string, args ...any)

	op  sync.Mutex // one attach or detach at a time
	mu  sync.Mutex
	cur *Session
}

// Run ends the image when its browser or its login is gone. It never returns.
func (m *Manager) Run() {
	for now := range time.Tick(time.Second) {
		m.check(now)
	}
}

func (m *Manager) check(now time.Time) {
	m.mu.Lock()
	s, owner := m.cur, ""
	if s != nil {
		owner = s.owner
	}
	m.mu.Unlock()
	switch {
	case s == nil:
	case !m.Alive(owner) && m.ownedBy(s, owner):
		m.end(s, "login ended")
	case s.src.Check(now):
		m.end(s, "the browser is gone")
	}
}

// CheckSessions ends the image at once if its login is no longer valid.
func (m *Manager) CheckSessions() {
	m.mu.Lock()
	s, owner := m.cur, ""
	if s != nil {
		owner = s.owner
	}
	m.mu.Unlock()
	if s != nil && !m.Alive(owner) && m.ownedBy(s, owner) {
		go m.end(s, "login ended")
	}
}

// Open prepares an image for a login. The caller then runs Serve on its
// connection and Present at the same time: the kernel and the managed
// computer start reading at once.
func (m *Manager) Open(owner, addr string, img Image) (*Session, error) {
	if img.Size < MinSize || img.Size > MaxSize {
		return nil, ErrSize
	}
	m.op.Lock()
	defer m.op.Unlock()
	m.mu.Lock()
	busy := m.cur != nil
	m.mu.Unlock()
	if busy {
		return nil, ErrBusy
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	nbd, err := m.Gadget.Stream(img.Size, img.CDROM)
	if err != nil {
		return nil, err
	}
	s := &Session{ID: hex.EncodeToString(id[:]), image: img, owner: owner, addr: addr,
		src: NewSource(img.Size), nbd: nbd, start: time.Now()}
	m.mu.Lock()
	m.cur = s
	m.mu.Unlock()
	go func() {
		err := ServeNBD(nbd, s.src)
		if err != nil && m.current(s) {
			m.Logf("image stream: %v", err)
		}
		m.end(s, "the USB drive ended")
	}()
	return s, nil
}

// Present shows the image to the managed computer.
func (m *Manager) Present(s *Session) error {
	m.op.Lock()
	if !m.current(s) {
		m.op.Unlock()
		return ErrNoResume
	}
	err := m.Gadget.Present()
	m.op.Unlock()
	if err != nil {
		return err // the caller tells the browser, then calls Abort
	}
	kind := "USB disk"
	if s.image.CDROM {
		kind = "CD-ROM"
	}
	m.Event("media_attached", s.addr, fmt.Sprintf("%s (%d bytes, from the browser) as %s (read-only)",
		s.image.Name, s.image.Size, kind))
	return nil
}

// Abort ends an image that could not be shown.
func (m *Manager) Abort(s *Session) { m.end(s, "could not be attached") }

// ownedBy: still, and not given to another login meanwhile (Adopt).
func (m *Manager) ownedBy(s *Session, owner string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return s.owner == owner
}

func (m *Manager) current(s *Session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur == s
}

// Adopt gives an image attached by one login to another of the same browser.
func (m *Manager) Adopt(from, to string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cur != nil && same(m.cur.owner, from) {
		m.cur.owner = to
	}
}

// Resume finds the image a browser had attached before its connection was
// interrupted. Login and file must be the same.
func (m *Manager) Resume(owner, id string, img Image) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.cur
	if s == nil || !same(s.ID, id) || !same(s.owner, owner) || s.image != img {
		return nil, ErrNoResume
	}
	return s, nil
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// Serve takes the browser's answers until the connection ends.
func (s *Session) Serve(c Conn) error { return s.src.Serve(c) }

// Eject takes the image away, whoever attached it; "" if there is none.
func (m *Manager) Eject() (name string, err error) {
	m.mu.Lock()
	s := m.cur
	m.mu.Unlock()
	if s == nil {
		return "", nil
	}
	return s.image.Name, m.end(s, "")
}

// end takes the image away. why is "" when a person asked for it (the caller
// logs that).
func (m *Manager) end(s *Session, why string) error {
	// First, so that a read the USB function is waiting for cannot hold up
	// the rest.
	s.src.Close()
	m.op.Lock()
	defer m.op.Unlock()
	if !m.current(s) {
		return nil
	}
	err := m.Gadget.Detach()
	if err != nil {
		m.Logf("image stream: detach: %v", err)
	}
	s.nbd.Close() // the helper cleans up what is left
	m.mu.Lock()
	m.cur = nil
	m.mu.Unlock()
	if why != "" {
		m.Event("media_detached", s.addr, s.image.Name+": "+why)
	}
	m.Logf("image stream: ended after %s, %d bytes read", time.Since(s.start).Round(time.Second), s.src.Fetched())
	return err
}

// Status is nil when nothing is attached.
func (m *Manager) Status(owner string) *Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.cur
	if s == nil {
		return nil
	}
	return &Status{Name: s.image.Name, Size: s.image.Size, CDROM: s.image.CDROM,
		Fetched: s.src.Fetched(), Connected: s.src.Connected(), Mine: same(s.owner, owner)}
}
