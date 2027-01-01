// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// oneSource is a capture device: it opens once at a time and takes a while to
// close.
type oneSource struct{ open *atomic.Int32 }

func (s oneSource) Next(time.Duration, bool) ([]byte, bool, bool, error) {
	time.Sleep(2 * time.Millisecond)
	return []byte{0, 0, 0, 1, 0x65}, true, true, nil
}
func (s oneSource) Close() { time.Sleep(200 * time.Millisecond); s.open.Add(-1) }

func oneSourceHub(t *testing.T) (h *Hub, opened, refused *atomic.Int32) {
	t.Helper()
	if hostAddrs() == "" {
		t.Skip("no network address")
	}
	var open atomic.Int32
	opened, refused = new(atomic.Int32), new(atomic.Int32)
	h, err := NewHub(func() (Source, error) {
		if open.Add(1) > 1 {
			open.Add(-1)
			refused.Add(1)
			return nil, errors.New("device busy")
		}
		opened.Add(1)
		return oneSource{&open}, nil
	}, 0, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h, opened, refused
}

func testOffer(t *testing.T) webrtc.SessionDescription {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	o, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(o); err != nil {
		t.Fatal(err)
	}
	<-gathered
	return *pc.LocalDescription()
}

func live() bool { return true }

func (h *Hub) anyPeer() *webrtc.PeerConnection {
	h.mu.Lock()
	defer h.mu.Unlock()
	for pc := range h.peers {
		return pc
	}
	return nil
}

// Viewers who connect together count like viewers who connect in turn.
func TestMaxViewersTogether(t *testing.T) {
	h, _, _ := oneSourceHub(t)
	offers := make([]webrtc.SessionDescription, 3*MaxViewers)
	for i := range offers {
		offers[i] = testOffer(t)
	}
	var in, busy atomic.Int32
	var wg sync.WaitGroup
	for _, o := range offers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := h.Answer(context.Background(), o, "a", live); err {
			case nil:
				in.Add(1)
			case ErrBusy:
				busy.Add(1)
			default:
				t.Errorf("%v", err)
			}
		}()
	}
	wg.Wait()
	if in.Load() != MaxViewers || busy.Load() != 2*MaxViewers || h.Viewers() != MaxViewers {
		t.Fatalf("%d let in, %d refused, %d viewers", in.Load(), busy.Load(), h.Viewers())
	}
	// A place is free again when a viewer leaves.
	h.remove(h.anyPeer())
	if _, err := h.Answer(context.Background(), testOffer(t), "a", live); err != nil {
		t.Fatalf("after one left: %v", err)
	}
}

// An offer that fails doesn't keep its place.
func TestFailedOffersFreeTheirPlace(t *testing.T) {
	h, _, _ := oneSourceHub(t)
	good := testOffer(t)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	for i := range 2 * MaxViewers {
		bad := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: "nonsense"}
		if _, err := h.Answer(context.Background(), bad, "a", live); err == nil || err == ErrBusy {
			t.Fatalf("offer %d: %v", i, err)
		}
		if _, err := h.Answer(ended, good, "a", live); err == ErrBusy {
			t.Fatalf("ended request %d: %v", i, err)
		} else if err == nil {
			h.remove(h.anyPeer()) // gathered before it noticed
		}
	}
	if _, err := h.Answer(context.Background(), good, "a", live); err != nil {
		t.Fatal(err)
	}
}

// Someone who connects while the last viewer's capture is still closing gets
// the picture as soon as it has closed.
func TestReconnectWhileClosing(t *testing.T) {
	h, opened, refused := oneSourceHub(t)
	if _, err := h.Answer(context.Background(), testOffer(t), "a", live); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return opened.Load() == 1 })
	second := testOffer(t)
	last := h.anyPeer()
	go h.remove(last)
	waitFor(t, func() bool { return h.Viewers() == 0 })
	if _, err := h.Answer(context.Background(), second, "b", live); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return opened.Load() == 2 && h.Status() == "streaming" })
	if refused.Load() != 0 {
		t.Fatalf("the capture was opened %d times before it had closed", refused.Load())
	}
}

// Someone who leaves again before the capture has closed starts nothing.
func TestReconnectAndLeave(t *testing.T) {
	h, opened, _ := oneSourceHub(t)
	if _, err := h.Answer(context.Background(), testOffer(t), "a", live); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return opened.Load() == 1 })
	second := testOffer(t)
	last := h.anyPeer()
	go h.remove(last)
	waitFor(t, func() bool { return h.Viewers() == 0 })
	if _, err := h.Answer(context.Background(), second, "b", live); err != nil {
		t.Fatal(err)
	}
	h.remove(h.anyPeer()) // returns when everything has ended
	if opened.Load() != 1 || h.Status() != "idle" {
		t.Fatalf("opened %d times, status %q", opened.Load(), h.Status())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it didn't happen within a second")
		}
	}
}
