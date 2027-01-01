// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"bytes"
	"io"
	"log"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

// picture is one access unit with a slice of n bytes.
func picture(n int) []byte {
	return append([]byte{0, 0, 0, 1, 0x65}, bytes.Repeat([]byte{0xaa}, n-1)...)
}

func TestPacer(t *testing.T) {
	var got []rtp.Packet
	var when []time.Time
	p := newPacer(func(k *rtp.Packet) error {
		got, when = append(got, *k), append(when, time.Now())
		return nil
	})
	base := time.Now()
	p.last = base
	sizes := []int{400_000, 9_000, 100_000}
	at := []time.Duration{0, 33 * time.Millisecond, 1033 * time.Millisecond}
	first := make([]int, 0, len(sizes)) // index of each picture's first packet
	for i, n := range sizes {
		first = append(first, len(got))
		if err := p.send(frame{au: picture(n), at: base.Add(at[i])}, nil); err != nil {
			t.Fatal(err)
		}
	}

	// Never more than two double bursts within a gap, also when a timer is late.
	for i := range sizes {
		end := len(got)
		if i+1 < len(first) {
			end = first[i+1]
		}
		n := 4 * burstSize(end-first[i], 16*time.Millisecond)
		for j := first[i]; j+n < end; j++ {
			if d := when[j+n].Sub(when[j]); d < burstGap {
				t.Fatalf("%d packets in %v", n, d)
			}
		}
	}
	// A large one is spread out, but out before the next one is due.
	if d := when[first[1]-1].Sub(when[0]); d < 4*burstGap || d > 33*time.Millisecond {
		t.Errorf("%d packets of a large picture took %v", first[1], d)
	}
	if d := when[first[2]-1].Sub(when[first[1]]); d > burstGap {
		t.Errorf("a small picture took %v", d)
	}

	// The packets are one sequence, the last of each picture is marked, and
	// the pictures come out whole.
	var dep codecs.H264Packet
	for i, n := range sizes {
		end := len(got)
		if i+1 < len(first) {
			end = first[i+1]
		}
		var out []byte
		for j := first[i]; j < end; j++ {
			if j > 0 && got[j].SequenceNumber != got[j-1].SequenceNumber+1 {
				t.Fatal("a gap in the sequence")
			}
			if got[j].Marker != (j == end-1) {
				t.Fatalf("picture %d, packet %d of %d: marker %t", i, j-first[i], end-first[i], got[j].Marker)
			}
			b, err := dep.Unmarshal(got[j].Payload)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, b...)
		}
		if !bytes.Equal(out, picture(n)) {
			t.Fatalf("picture %d: %d bytes instead of %d", i, len(out), n+4)
		}
	}

	// A picture's length is in the timestamp of the one after it.
	if d := got[first[2]].Timestamp - got[first[1]].Timestamp; d != 33*videoClock/1000 {
		t.Errorf("33 ms are %d ticks", d)
	}
}

// The end of the stream doesn't wait for the rest of a large picture.
func TestPacerStop(t *testing.T) {
	n := 0
	p := newPacer(func(*rtp.Packet) error { n++; return nil })
	stop := make(chan struct{})
	close(stop)
	if p.send(frame{au: picture(1_000_000), at: time.Now()}, stop); n == 0 || n > 300 {
		t.Fatalf("sent %d packets", n)
	}
}

// A picture that waits while a switch begins is of the computer before.
func TestSendVideoDropsAtSwitch(t *testing.T) {
	h, err := NewHub(nil, 0, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	frames, done := make(chan frame, 2), make(chan struct{})
	h.Switching(true)
	frames <- frame{au: picture(100), at: time.Now()}
	close(frames)
	h.sendVideo(frames, nil, done)
	h.holdMu.Lock()
	defer h.holdMu.Unlock()
	if h.switchAt.IsZero() {
		t.Error("the picture was sent")
	}
	if !h.wantIDR.Load() {
		t.Error("the next picture may need the dropped one")
	}
}
