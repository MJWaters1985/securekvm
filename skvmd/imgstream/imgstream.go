// SPDX-License-Identifier: GPL-2.0-only

// Package imgstream presents a disk image that stays on the viewer's
// computer: the browser answers requests for parts of the file, and the
// kernel's network block device (NBD) turns them into a read-only disk for
// the USB mass-storage function. Nothing is stored on the KVM.
//
// The web service (unprivileged) holds the browser connection, checks every
// answer, keeps a small cache and speaks NBD to the kernel. The root helper
// only connects the kernel to it (Export).
package imgstream

import (
	"container/list"
	"errors"
	"sync"
	"time"
)

const (
	// ChunkSize is the size of one request to the browser. Measured over
	// Wi-Fi: larger chunks make scattered reads (a starting installer) slow.
	ChunkSize  = 64 << 10
	cacheSize  = 512 // chunks: 32 MiB
	readAhead  = 32  // chunks
	aheadAfter = 4   // reads in a row before reading ahead

	// Grace is how long a read waits for a browser that is silent or gone.
	// The managed computer gives up by itself after about 30 s and resets
	// USB, so this stays well below.
	Grace = 20 * time.Second

	// MaxSize bounds the size a browser may claim.
	MaxSize = 1 << 40
	// MinSize: the smallest CD the USB function accepts is 300 sectors.
	MinSize = 300 * 2048
)

// Ejected is the Close reason when the image was taken away: the browser
// must not connect again.
const Ejected = "ejected"

var (
	ErrGone    = errors.New("the image is no longer available")
	errAnswer  = errors.New("unexpected answer from the browser")
	errReplace = errors.New("replaced by a new connection")
)

// Conn is a connection to the browser that has the image.
type Conn interface {
	// Request asks for n bytes at off; the answer carries id.
	Request(id uint32, off int64, n int) error
	// Answer waits for the next answer. Empty data: the browser could not
	// read that part. data is valid until the next call.
	Answer() (id uint32, data []byte, err error)
	Close(reason string)
}

type chunk struct {
	off  int64
	size int
	data []byte
	err  error
	done chan struct{}
	el   *list.Element
}

func (c *chunk) finished() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Source reads an image through whichever connection is current. It is safe
// for concurrent use.
type Source struct {
	size  int64
	grace time.Duration

	mu      sync.Mutex
	conn    Conn
	chunks  map[int64]*chunk
	lru     *list.List
	pending map[uint32]*chunk
	id      uint32
	last    int64 // offset of the last chunk read
	row     int   // chunks read one after another
	heard   time.Time
	lost    time.Time // when the connection went, zero while there is one
	closed  bool
	fetched int64
}

// NewSource makes a source of size bytes with no connection yet.
func NewSource(size int64) *Source {
	return &Source{size: size, grace: Grace, chunks: map[int64]*chunk{}, lru: list.New(),
		pending: map[uint32]*chunk{}, last: -1, lost: time.Now()}
}

// Size is the size of the image.
func (s *Source) Size() int64 { return s.size }

// Fetched is the number of bytes received from the browser.
func (s *Source) Fetched() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fetched
}

// Connected reports whether a browser is connected now.
func (s *Source) Connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn != nil
}

// chunkLocked returns the chunk at off, asking for it if needed.
func (s *Source) chunkLocked(off int64) *chunk {
	if c := s.chunks[off]; c != nil {
		s.lru.MoveToFront(c.el)
		return c
	}
	for e := s.lru.Back(); e != nil && s.lru.Len() >= cacheSize; {
		prev := e.Prev()
		if c := e.Value.(*chunk); c.finished() {
			delete(s.chunks, c.off)
			s.lru.Remove(e)
		}
		e = prev
	}
	c := &chunk{off: off, size: int(min(ChunkSize, s.size-off)), done: make(chan struct{})}
	c.el = s.lru.PushFront(c)
	s.chunks[off] = c
	if s.closed {
		s.failLocked(c, ErrGone)
		return c
	}
	for s.id++; s.pending[s.id] != nil; s.id++ {
	}
	if len(s.pending) == 0 {
		s.heard = time.Now() // the wait for an answer starts now
	}
	s.pending[s.id] = c
	if s.conn != nil {
		s.requestLocked(s.conn, s.id, c)
	}
	return c
}

// requestLocked sends a request. A connection that fails is noticed by its
// reader (Serve), which leaves the request open for the next connection.
func (s *Source) requestLocked(conn Conn, id uint32, c *chunk) {
	if err := conn.Request(id, c.off, c.size); err != nil {
		go conn.Close("send failed")
	}
}

func (s *Source) failLocked(c *chunk, err error) {
	c.err = err
	close(c.done)
	delete(s.chunks, c.off)
	s.lru.Remove(c.el)
}

// ReadAt fills p from off. Reads outside the image fail.
func (s *Source) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off > s.size || int64(len(p)) > s.size-off {
		return 0, errors.New("read outside the image")
	}
	n := 0
	for n < len(p) {
		at := off + int64(n)
		base := at - at%ChunkSize
		s.mu.Lock()
		c := s.chunkLocked(base)
		switch base {
		case s.last:
		case s.last + ChunkSize:
			s.row++
		default:
			s.row = 0
		}
		s.last = base
		if s.row >= aheadAfter {
			for i := int64(1); i <= readAhead; i++ {
				if o := base + i*ChunkSize; o < s.size {
					s.chunkLocked(o)
				}
			}
			s.lru.MoveToFront(c.el)
		}
		s.mu.Unlock()
		<-c.done
		if c.err != nil {
			return n, c.err
		}
		n += copy(p[n:], c.data[at-base:])
	}
	return n, nil
}

// Serve takes answers from conn until it fails, and returns why. Requests
// still open are asked again on the next connection. A connection that is
// already there is closed first.
func (s *Source) Serve(conn Conn) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		conn.Close(Ejected)
		return ErrGone
	}
	if s.conn != nil {
		go s.conn.Close(errReplace.Error())
	}
	s.conn, s.lost, s.heard = conn, time.Time{}, time.Now()
	for id, c := range s.pending {
		s.requestLocked(conn, id, c)
	}
	s.mu.Unlock()

	err := s.answers(conn)
	conn.Close("ended")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != conn {
		return errReplace
	}
	s.conn, s.lost = nil, time.Now()
	if len(s.pending) > 0 && s.heard.Before(s.lost) {
		s.lost = s.heard // reads have been waiting since then
	}
	return err
}

func (s *Source) answers(conn Conn) error {
	for {
		id, data, err := conn.Answer()
		if err != nil {
			return err
		}
		s.mu.Lock()
		if s.conn != conn {
			s.mu.Unlock()
			return errReplace
		}
		c := s.pending[id]
		if c == nil || (len(data) != 0 && len(data) != c.size) {
			s.mu.Unlock()
			return errAnswer
		}
		delete(s.pending, id)
		s.heard = time.Now()
		if len(data) == 0 {
			s.failLocked(c, errors.New("the browser could not read the file"))
		} else {
			c.data = append(make([]byte, 0, len(data)), data...)
			s.fetched += int64(len(data))
			close(c.done)
		}
		s.mu.Unlock()
	}
}

// Check closes a connection that has been silent too long with requests
// open, and reports whether the image has been gone for longer than the
// grace time. Call it about every second.
func (s *Source) Check(now time.Time) (gone bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		if len(s.pending) > 0 && now.Sub(s.heard) > s.grace {
			go s.conn.Close("no answer")
		}
		return false
	}
	return now.Sub(s.lost) > s.grace
}

// Close fails every open and later read and closes the connection.
func (s *Source) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for id, c := range s.pending {
		delete(s.pending, id)
		s.failLocked(c, ErrGone)
	}
	if s.conn != nil {
		go s.conn.Close(Ejected)
	}
}
