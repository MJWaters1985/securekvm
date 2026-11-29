// SPDX-License-Identifier: GPL-2.0-only

// Package stream fans one H.264 source out to WebRTC viewers.
//
// The server is ICE-lite on a single fixed UDP port, offers only host
// candidates, and never contacts STUN/TURN or any other outside service.
// The source runs only while at least one viewer is connected.
package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	pionmedia "github.com/pion/webrtc/v4/pkg/media"
)

// Source produces H.264 access units (Annex B).
type Source interface {
	Next(timeout time.Duration, forceIDR bool) (au []byte, keyframe, ok bool, err error)
	Close()
}

// Opener opens the source; called when the first viewer connects.
type Opener func() (Source, error)

// H.264 Constrained Baseline, level 4.2, as produced by the encoder.
const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e02a"

// MaxViewers bounds concurrent WebRTC sessions.
const MaxViewers = 4

// Hub owns the shared video track and the source pipeline.
type Hub struct {
	open  Opener
	api   *webrtc.API
	track *webrtc.TrackLocalStaticSample
	log   *log.Logger

	wantIDR atomic.Bool
	status  atomic.Value // string

	mu    sync.Mutex
	peers map[*webrtc.PeerConnection]struct{}
	stop  chan struct{}
	done  chan struct{}
}

// NewHub listens for WebRTC media on udpPort (all addresses).
func NewHub(open Opener, udpPort int, logger *log.Logger) (*Hub, error) {
	m := &webrtc.MediaEngine{}
	fb := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}, {Type: "ccm", Parameter: "fir"}}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp, RTCPFeedback: fb,
		},
		PayloadType: 102,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}

	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: udpPort})
	if err != nil {
		return nil, fmt.Errorf("webrtc udp port %d: %w", udpPort, err)
	}
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
	se.SetLite(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})

	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: h264Fmtp,
	}, "video", "skvm")
	if err != nil {
		return nil, err
	}

	h := &Hub{
		open:  open,
		api:   webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(ir), webrtc.WithSettingEngine(se)),
		track: track,
		log:   logger,
		peers: map[*webrtc.PeerConnection]struct{}{},
	}
	h.status.Store("idle")
	return h, nil
}

// Status is a short human-readable pipeline state.
func (h *Hub) Status() string { return h.status.Load().(string) }

// Viewers is the number of connected sessions.
func (h *Hub) Viewers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.peers)
}

// ErrBusy is returned when MaxViewers sessions already exist.
var ErrBusy = errors.New("too many viewers")

// Answer takes a browser's offer (non-trickle) and returns the full answer.
func (h *Hub) Answer(ctx context.Context, offer webrtc.SessionDescription) (*webrtc.SessionDescription, error) {
	if offer.Type != webrtc.SDPTypeOffer {
		return nil, errors.New("not an offer")
	}
	h.mu.Lock()
	if len(h.peers) >= MaxViewers {
		h.mu.Unlock()
		return nil, ErrBusy
	}
	h.mu.Unlock()

	pc, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*webrtc.SessionDescription, error) {
		_ = pc.Close()
		return nil, err
	}
	sender, err := pc.AddTrack(h.track)
	if err != nil {
		return fail(err)
	}
	go h.readRTCP(sender)

	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateConnected:
			h.wantIDR.Store(true)
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			h.remove(pc)
		}
	})

	if err := pc.SetRemoteDescription(offer); err != nil {
		return fail(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return fail(ctx.Err())
	}

	h.mu.Lock()
	h.peers[pc] = struct{}{}
	if h.stop == nil {
		h.stop, h.done = make(chan struct{}), make(chan struct{})
		go h.run(h.stop, h.done)
	}
	h.mu.Unlock()
	return pc.LocalDescription(), nil
}

// Close disconnects all viewers and stops the pipeline.
func (h *Hub) Close() {
	h.mu.Lock()
	peers := make([]*webrtc.PeerConnection, 0, len(h.peers))
	for pc := range h.peers {
		peers = append(peers, pc)
	}
	h.mu.Unlock()
	for _, pc := range peers {
		_ = pc.Close()
	}
}

func (h *Hub) remove(pc *webrtc.PeerConnection) {
	h.mu.Lock()
	if _, ok := h.peers[pc]; ok {
		delete(h.peers, pc)
		if len(h.peers) == 0 && h.stop != nil {
			close(h.stop)
			done := h.done
			h.stop, h.done = nil, nil
			h.mu.Unlock()
			<-done
			_ = pc.Close()
			return
		}
	}
	h.mu.Unlock()
	_ = pc.Close()
}

func (h *Hub) readRTCP(sender *webrtc.RTPSender) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				h.wantIDR.Store(true)
			}
		}
	}
}

func (h *Hub) run(stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	sleep := func(d time.Duration) bool {
		select {
		case <-stop:
			return false
		case <-time.After(d):
			return true
		}
	}
	for {
		select {
		case <-stop:
			h.status.Store("idle")
			return
		default:
		}
		src, err := h.open()
		if err != nil {
			h.status.Store("video error: " + err.Error())
			h.log.Printf("video: %v", err)
			if !sleep(2 * time.Second) {
				h.status.Store("idle")
				return
			}
			continue
		}
		h.wantIDR.Store(true)
		last := time.Now()
		for {
			select {
			case <-stop:
				src.Close()
				h.status.Store("idle")
				return
			default:
			}
			force := h.wantIDR.Swap(false)
			au, _, ok, err := src.Next(time.Second, force)
			if err != nil {
				h.log.Printf("video: %v", err)
				h.status.Store("video error: " + err.Error())
				src.Close()
				if !sleep(time.Second) {
					h.status.Store("idle")
					return
				}
				break
			}
			if !ok {
				if force {
					h.wantIDR.Store(true)
				}
				h.status.Store("no signal")
				continue
			}
			h.status.Store("streaming")
			now := time.Now()
			d := now.Sub(last)
			if d <= 0 || d > time.Second {
				d = time.Second / 60
			}
			last = now
			if err := h.track.WriteSample(pionmedia.Sample{Data: au, Duration: d}); err != nil &&
				!errors.Is(err, io.ErrClosedPipe) {
				h.log.Printf("video write: %v", err)
			}
		}
	}
}
