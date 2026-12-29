// SPDX-License-Identifier: GPL-2.0-only

package imgstream

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"net"
	"sync"
	"testing"
	"time"
)

type req struct {
	id  uint32
	off int64
	n   int
}

// fakeBrowser answers from img; mute drops requests.
type fakeBrowser struct {
	img  []byte
	reqs chan req
	done chan struct{}
	once sync.Once
	mute bool
	bad  func(id uint32, b []byte) (uint32, []byte)
	why  string
}

func newBrowser(img []byte) *fakeBrowser {
	return &fakeBrowser{img: img, reqs: make(chan req, 10000), done: make(chan struct{})}
}

func (f *fakeBrowser) Request(id uint32, off int64, n int) error {
	select {
	case <-f.done:
		return io.ErrClosedPipe
	default:
	}
	if !f.mute {
		f.reqs <- req{id, off, n}
	}
	return nil
}

func (f *fakeBrowser) Answer() (uint32, []byte, error) {
	select {
	case <-f.done:
		return 0, nil, io.EOF
	case r := <-f.reqs:
		b := f.img[r.off : r.off+int64(r.n)]
		if f.bad != nil {
			id, d := f.bad(r.id, b)
			return id, d, nil
		}
		return r.id, b, nil
	}
}

func (f *fakeBrowser) Close(why string) { f.once.Do(func() { f.why = why; close(f.done) }) }

func image(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

func TestReads(t *testing.T) {
	img := image(5<<20 + 777) // the last chunk is short
	s := NewSource(int64(len(img)))
	b := newBrowser(img)
	go s.Serve(b)
	defer s.Close()
	r := rand.New(rand.NewSource(2))
	var wg sync.WaitGroup
	for range 200 {
		off := r.Intn(len(img))
		n := min(r.Intn(300_000), len(img)-off)
		wg.Go(func() {
			p := make([]byte, n)
			if _, err := s.ReadAt(p, int64(off)); err != nil || !bytes.Equal(p, img[off:off+n]) {
				t.Errorf("read %d at %d: %v", n, off, err)
			}
		})
	}
	wg.Wait()
	for _, c := range []struct{ off, n int64 }{{-1, 1}, {int64(len(img)), 1}, {int64(len(img)) - 1, 2}, {1 << 62, 1}} {
		if _, err := s.ReadAt(make([]byte, c.n), c.off); err == nil {
			t.Errorf("read %d at %d outside the image succeeded", c.n, c.off)
		}
	}
}

func TestCacheIsBounded(t *testing.T) {
	img := image(ChunkSize * (cacheSize + 100))
	s := NewSource(int64(len(img)))
	go s.Serve(newBrowser(img))
	defer s.Close()
	if _, err := s.ReadAt(make([]byte, len(img)), 0); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lru.Len() != len(s.chunks) || s.lru.Len() > cacheSize+readAhead {
		t.Errorf("%d in the list, %d in the map", s.lru.Len(), len(s.chunks))
	}
}

func TestReconnect(t *testing.T) {
	img := image(1 << 20)
	s := NewSource(int64(len(img)))
	first := newBrowser(img)
	first.mute = true
	go s.Serve(first)
	got := make(chan error, 1)
	p := make([]byte, 1000)
	go func() { _, err := s.ReadAt(p, 70_000); got <- err }()
	select {
	case <-got:
		t.Fatal("read ended without an answer")
	case <-time.After(50 * time.Millisecond):
	}
	go s.Serve(newBrowser(img)) // takes over, and is asked again
	if err := <-got; err != nil || !bytes.Equal(p, img[70_000:71_000]) {
		t.Fatal("wrong data after reconnecting:", err)
	}
	s.Close()
	if _, err := s.ReadAt(p, 500_000); !errors.Is(err, ErrGone) {
		t.Error("read after Close:", err)
	}
	if err := s.Serve(newBrowser(img)); !errors.Is(err, ErrGone) {
		t.Error("Serve after Close:", err)
	}
}

func TestBadAnswers(t *testing.T) {
	img := image(1 << 20)
	for name, bad := range map[string]func(uint32, []byte) (uint32, []byte){
		"unknown id": func(id uint32, b []byte) (uint32, []byte) { return id + 9, b },
		"short":      func(id uint32, b []byte) (uint32, []byte) { return id, b[:10] },
	} {
		s := NewSource(int64(len(img)))
		b := newBrowser(img)
		b.bad = bad
		end := make(chan error, 1)
		go func() { end <- s.Serve(b) }()
		go s.ReadAt(make([]byte, 10), 0)
		if err := <-end; !errors.Is(err, errAnswer) {
			t.Errorf("%s: %v", name, err)
		}
		s.Close()
	}
	// The browser cannot read the file: an error at once, and it is asked
	// again the next time.
	s := NewSource(int64(len(img)))
	b := newBrowser(img)
	fail := true
	b.bad = func(id uint32, d []byte) (uint32, []byte) {
		if fail {
			fail = false
			return id, nil
		}
		return id, d
	}
	go s.Serve(b)
	defer s.Close()
	p := make([]byte, 10)
	if _, err := s.ReadAt(p, 0); err == nil {
		t.Error("unreadable part: no error")
	}
	if _, err := s.ReadAt(p, 0); err != nil || !bytes.Equal(p, img[:10]) {
		t.Error("second try:", err)
	}
}

func TestSilence(t *testing.T) {
	s := NewSource(1 << 20)
	b := newBrowser(nil)
	b.mute = true
	go s.Serve(b)
	for !s.Connected() {
		time.Sleep(time.Millisecond)
	}
	if s.Check(time.Now().Add(time.Hour)) {
		t.Error("idle but connected: gone")
	}
	got := make(chan error, 1)
	go func() { _, err := s.ReadAt(make([]byte, 1), 0); got <- err }()
	for {
		s.mu.Lock()
		n := len(s.pending)
		s.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	s.Check(time.Now().Add(Grace + time.Second)) // closes the connection
	<-b.done
	for s.Connected() {
		time.Sleep(time.Millisecond)
	}
	if !s.Check(time.Now().Add(Grace + time.Second)) {
		t.Error("not gone after the grace time")
	}
	s.Close()
	if err := <-got; !errors.Is(err, ErrGone) {
		t.Error(err)
	}
}

func TestNBD(t *testing.T) {
	img := image(300_000)
	kernel, us := net.Pipe()
	end := make(chan error, 1)
	go func() { end <- ServeNBD(us, bytes.NewReader(img)) }()
	ask := func(typ uint32, off uint64, n uint32) (uint32, []byte) {
		var h [28]byte
		binary.BigEndian.PutUint32(h[0:], nbdRequestMagic)
		binary.BigEndian.PutUint32(h[4:], typ)
		copy(h[8:], "cookie!!")
		binary.BigEndian.PutUint64(h[16:], off)
		binary.BigEndian.PutUint32(h[24:], n)
		if _, err := kernel.Write(h[:]); err != nil {
			t.Fatal(err)
		}
		var r [16]byte
		if _, err := io.ReadFull(kernel, r[:]); err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint32(r[:]) != nbdReplyMagic || string(r[8:]) != "cookie!!" {
			t.Fatalf("bad reply %x", r)
		}
		code := binary.BigEndian.Uint32(r[4:])
		if code != 0 {
			return code, nil
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(kernel, b); err != nil {
			t.Fatal(err)
		}
		return 0, b
	}
	if c, b := ask(nbdRead, 1024, 131072); c != 0 || !bytes.Equal(b, img[1024:1024+131072]) {
		t.Error("read:", c)
	}
	if c, _ := ask(nbdRead, 299_999, 512); c != nbdEIO {
		t.Error("read past the end:", c)
	}
	if c, _ := ask(nbdRead, 1<<63, 512); c != nbdEIO {
		t.Error("absurd offset:", c)
	}
	if c, _ := ask(nbdRead, 0, 0xffffffff); c != nbdEIO {
		t.Error("absurd length:", c)
	}
	if c, _ := ask(4, 0, 512); c != nbdEPERM { // trim
		t.Error("trim:", c)
	}
	var h [28]byte
	binary.BigEndian.PutUint32(h[0:], nbdRequestMagic)
	binary.BigEndian.PutUint32(h[4:], 1)
	kernel.Write(h[:])
	if err := <-end; err == nil {
		t.Error("a write was accepted")
	}
}

type fakeGadget struct {
	mu       sync.Mutex
	kernel   net.Conn
	attached bool
	fail     error
}

func (g *fakeGadget) Stream(int64, bool) (io.ReadWriteCloser, error) {
	k, us := net.Pipe()
	g.kernel = k
	return us, nil
}
func (g *fakeGadget) Present() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.attached = g.fail == nil
	return g.fail
}
func (g *fakeGadget) Detach() error { g.mu.Lock(); defer g.mu.Unlock(); g.attached = false; return nil }
func (g *fakeGadget) is() bool      { g.mu.Lock(); defer g.mu.Unlock(); return g.attached }

func TestManager(t *testing.T) {
	var mu sync.Mutex
	alive := true
	var events []string
	g := &fakeGadget{}
	m := &Manager{Gadget: g, Logf: t.Logf,
		Alive: func(string) bool { mu.Lock(); defer mu.Unlock(); return alive },
		Event: func(e, _, d string) { mu.Lock(); defer mu.Unlock(); events = append(events, e+" "+d) }}
	img := Image{Name: "a.iso", Size: 1 << 20, Modified: 5, CDROM: true}
	if _, err := m.Open("me", "x", Image{Name: "a.iso", Size: 100}); !errors.Is(err, ErrSize) {
		t.Error("tiny image:", err)
	}
	s, err := m.Open("me", "x", img)
	if err != nil {
		t.Fatal(err)
	}
	b := newBrowser(image(1 << 20))
	go s.Serve(b)
	if err := m.Present(s); err != nil || !g.is() {
		t.Fatal(err)
	}
	if _, err := m.Open("other", "x", img); !errors.Is(err, ErrBusy) {
		t.Error("second image:", err)
	}
	// Only the same login with the same file may carry on.
	if r, err := m.Resume("me", s.ID, img); r != s || err != nil {
		t.Error("resume:", err)
	}
	// The same browser logs in again: the image goes with it.
	m.Adopt("other", "thief")
	m.Adopt("me", "me2")
	if _, err := m.Resume("me", s.ID, img); err == nil {
		t.Error("the old login still has the image")
	}
	if r, err := m.Resume("me2", s.ID, img); r != s || err != nil {
		t.Error("resume after a new login:", err)
	}
	m.Adopt("me2", "me")
	changed := img
	changed.Modified++
	for _, c := range []struct {
		owner, id string
		img       Image
	}{{"other", s.ID, img}, {"me", "", img}, {"me", s.ID, changed}} {
		if _, err := m.Resume(c.owner, c.id, c.img); err == nil {
			t.Errorf("resume allowed for %v", c)
		}
	}
	if st := m.Status("other"); st == nil || st.Mine || st.Name != "a.iso" {
		t.Error("status:", st)
	}
	m.check(time.Now())
	if !g.is() {
		t.Error("ended for no reason")
	}
	mu.Lock()
	alive = false
	mu.Unlock()
	m.check(time.Now())
	if g.is() || m.Status("me") != nil {
		t.Error("still attached after logout")
	}
	<-b.done
	if b.why != Ejected {
		t.Error("close reason", b.why)
	}

	alive = true
	if s, err = m.Open("me", "x", img); err != nil {
		t.Fatal(err)
	}
	_ = m.Present(s)
	if n, err := m.Eject(); n != "a.iso" || err != nil || g.is() {
		t.Error("eject:", n, err)
	}
	if n, _ := m.Eject(); n != "" {
		t.Error("ejected twice")
	}

	// The browser never comes back.
	s, _ = m.Open("me", "x", img)
	_ = m.Present(s)
	m.check(time.Now().Add(Grace + time.Second))
	if g.is() {
		t.Error("still attached without a browser")
	}
	// The kernel's end goes away.
	s, _ = m.Open("me", "x", img)
	_ = m.Present(s)
	g.kernel.Close()
	for i := 0; m.Status("me") != nil; i++ {
		if i > 1000 {
			t.Fatal("not ended with the USB drive")
		}
		time.Sleep(time.Millisecond)
	}
	// It cannot be shown.
	g.fail = errors.New("no")
	s, _ = m.Open("me", "x", img)
	if m.Present(s) == nil {
		t.Error("no error")
	}
	m.Abort(s)
	if m.Status("me") != nil {
		t.Error("left over after a failure")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 8 {
		t.Errorf("%d events: %q", len(events), events)
	}
}
