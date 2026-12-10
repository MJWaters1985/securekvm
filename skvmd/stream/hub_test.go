// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"io"
	"log"
	"sync/atomic"
	"testing"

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
