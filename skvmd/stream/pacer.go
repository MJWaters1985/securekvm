// SPDX-License-Identifier: GPL-2.0-only

package stream

import (
	"errors"
	"io"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

const (
	videoMTU = 1200 // as pion's own tracks

	// A key frame at 3840x2160 is hundreds of packets. Sent at once, they
	// overflow the browser's receive buffer (208 KB on Linux, about 90
	// packets). So at least burstPackets go out every burstGap, and more if
	// the picture would otherwise take longer than about half the time until
	// the next one is due: the browser shows a picture that comes too late
	// when the next one is due, and the video stutters. Most pictures at
	// 1080p fit into one burst.
	burstPackets = 10
	burstGap     = time.Millisecond
)

// frame is one picture and when it was captured and encoded.
type frame struct {
	au  []byte
	key bool
	at  time.Time
}

// pacer sends the pictures of the video track, each one spread over time.
type pacer struct {
	write      func(*rtp.Packet) error
	packetizer rtp.Packetizer
	last       time.Time // of the last picture sent
	rest       float64   // of a timestamp tick
}

func newPacer(write func(*rtp.Packet) error) *pacer {
	return &pacer{
		write:      write,
		packetizer: rtp.NewPacketizer(videoMTU, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), videoClock),
		last:       time.Now(),
	}
}

// burstSize is how many of a picture's n packets go out every burstGap. d is
// the time since the picture before.
func burstSize(n int, d time.Duration) int {
	gaps := int(min(max(d, 16*time.Millisecond), 34*time.Millisecond) * 6 / 10 / burstGap)
	return max(burstPackets, (n+gaps-1)/gaps)
}

// send sends one picture and returns when its last packet is out or stop is
// closed.
func (p *pacer) send(f frame, stop <-chan struct{}) error {
	// Timestamps follow real time, gaps included (no signal, a resolution
	// change), so audio and video stay in sync.
	d := f.at.Sub(p.last)
	if d <= 0 {
		d = time.Second / 60
	}
	d = min(d, 30*time.Second)
	p.last = f.at
	ticks := d.Seconds()*videoClock + p.rest
	p.rest = ticks - float64(uint32(ticks))

	pkts := p.packetizer.Packetize(f.au, uint32(ticks))
	burst := burstSize(len(pkts), d)
	left, from := burst, time.Now() // left to send since from
	var failed error
	for _, pkt := range pkts {
		if left == 0 {
			if time.Since(from) < burstGap {
				select {
				case <-stop:
					return failed
				case <-time.After(burstGap):
				}
			}
			select {
			case <-stop:
				return failed
			default:
			}
			// Timers and sending take time too. Make up for that, but never
			// for a longer delay at once.
			now := time.Now()
			left = min(max(int(now.Sub(from)*time.Duration(burst)/burstGap), burst), 2*burst)
			from = now
		}
		left--
		if err := p.write(pkt); err != nil && !errors.Is(err, io.ErrClosedPipe) {
			failed = err
		}
	}
	return failed
}

// sendVideo sends the pictures that run captured, until frames is closed.
// The encoder meanwhile works on the next one.
func (h *Hub) sendVideo(frames <-chan frame, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	p := newPacer(h.track.WriteRTP)
	for f := range frames {
		if h.held() { // a switch began: it is of the computer before
			h.wantIDR.Store(true)
			continue
		}
		h.logSwitch(true, "first picture sent, %d bytes, key frame %t", len(f.au), f.key)
		if err := p.send(f, stop); err != nil {
			h.log.Printf("video write: %v", err)
		}
	}
}

// videoClock is the video track's RTP clock rate.
const videoClock = 90000

func newVideoTrack() (*webrtc.TrackLocalStaticRTP, error) {
	return webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: videoClock, SDPFmtpLine: h264Fmtp,
	}, "video", "skvm")
}
