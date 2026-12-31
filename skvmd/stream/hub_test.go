// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"bytes"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// A viewer whose login session ends is disconnected, its held keys are
// released, and the audit log says why; other viewers stay.
func TestCheckSessionsRevokes(t *testing.T) {
	var events []string
	var released atomic.Int32
	h := &Hub{log: log.New(io.Discard, "", 0), peers: map[*webrtc.PeerConnection]*peer{}}
	h.SetEvents(func(event, addr, detail string) { events = append(events, event+" "+addr) })
	h.SetInput(func([]byte) error { return nil }, func() { released.Add(1) })

	var aLive, bLive atomic.Bool
	aLive.Store(true)
	bLive.Store(true)
	pa, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	pb, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pb.Close()
	h.peers[pa] = &peer{addr: "a", alive: aLive.Load}
	h.peers[pb] = &peer{addr: "b", alive: bLive.Load}

	h.CheckSessions()
	if h.Viewers() != 2 || released.Load() != 0 {
		t.Fatal("live sessions were disconnected")
	}
	aLive.Store(false) // logout, expiry or password change
	h.CheckSessions()
	if h.Viewers() != 1 {
		t.Fatalf("viewers %d, want 1", h.Viewers())
	}
	if _, still := h.peers[pa]; still {
		t.Fatal("ended session's viewer still connected")
	}
	if released.Load() == 0 {
		t.Fatal("held keys not released")
	}
	if pa.ConnectionState() != webrtc.PeerConnectionStateClosed {
		t.Fatalf("peer state %v, want closed", pa.ConnectionState())
	}
	want := []string{"viewer_revoked a", "viewer_disconnect a"}
	if len(events) != 2 || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("events %q, want %q", events, want)
	}
}

// fakeSource returns a frame every few milliseconds until closed.
type fakeSource struct{ closed atomic.Bool }

func (f *fakeSource) Next(time.Duration, bool) ([]byte, bool, bool, error) {
	time.Sleep(2 * time.Millisecond)
	return []byte{0, 0, 0, 1, 0x65}, true, true, nil
}
func (f *fakeSource) Close() { f.closed.Store(true) }

// Reopen closes the running source and opens a new one, once per change.
func TestReopen(t *testing.T) {
	var mu sync.Mutex
	var opened []*fakeSource
	h, err := NewHub(func() (Source, error) {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, &fakeSource{})
		return opened[len(opened)-1], nil
	}, 0, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(opened) }
	h.Reopen() // while nobody is watching: the next open already has the setting
	stop, done := make(chan struct{}), make(chan struct{})
	go h.run(stop, done)
	time.Sleep(100 * time.Millisecond)
	if n := count(); n != 1 {
		t.Fatalf("opened %d times without a change, want 1", n)
	}
	h.Reopen()
	time.Sleep(100 * time.Millisecond)
	if n := count(); n != 2 {
		t.Fatalf("opened %d times after one change, want 2", n)
	}
	if !opened[0].closed.Load() || opened[1].closed.Load() {
		t.Fatal("the old source must be closed and the new one open")
	}
	if h.Status() != "streaming" {
		t.Fatalf("status %q", h.Status())
	}
	close(stop)
	<-done
	if !opened[1].closed.Load() {
		t.Fatal("source left open")
	}
}

// switchSource sends the number of the computer that is selected.
type switchSource struct {
	now  *atomic.Int32
	last int32
}

type returned struct{}

func (returned) Error() string { return "input back" }
func (returned) Restart() bool { return true }

func (f *switchSource) Next(time.Duration, bool) ([]byte, bool, bool, error) {
	time.Sleep(2 * time.Millisecond)
	n := f.now.Load()
	if n == 0 {
		return nil, false, false, nil
	}
	if n != f.last {
		return nil, false, false, returned{}
	}
	return []byte{0, 0, 0, 1, byte(n)}, true, true, nil
}
func (f *switchSource) Close() {}

// While another computer is selected, the picture of the one before is not
// called streaming; it is again once the input is back.
func TestSwitching(t *testing.T) {
	var now atomic.Int32
	now.Store(1)
	var out bytes.Buffer // read once the pipeline has stopped
	h, err := NewHub(func() (Source, error) { return &switchSource{now: &now, last: now.Load()}, nil },
		0, log.New(&out, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go h.run(stop, done)
	defer func() {
		close(stop)
		<-done
		// The log shows when each switch's first picture was sent, once.
		if n := strings.Count(out.String(), "first picture sent"); n != 2 {
			t.Errorf("%d first pictures in the log, want 2:\n%s", n, &out)
		}
	}()
	want := func(s string) {
		t.Helper()
		time.Sleep(50 * time.Millisecond)
		if h.Status() != s {
			t.Fatalf("status %q, want %q", h.Status(), s)
		}
	}
	want("streaming")
	h.Switching(true)
	if s := h.Status(); s != "switching" {
		t.Fatalf("status %q right after the switch began", s)
	}
	want("switching")
	h.Switching(false)
	want("switching") // the old computer's video may still come
	now.Store(0)
	want("no signal")
	now.Store(2)
	want("streaming") // at once, not after the settling time
	// The input came back too fast to be noticed: it goes on by itself.
	h.Switching(true)
	h.Switching(false)
	want("switching")
	time.Sleep(switchSettle)
	want("streaming")
}
