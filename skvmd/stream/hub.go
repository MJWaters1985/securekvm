// SPDX-License-Identifier: GPL-2.0-only

// Package stream fans one H.264 source (and optionally one Opus audio
// source) out to WebRTC viewers.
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
	"sort"
	"strings"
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

// A source error with Restart() true (e.g. the input resolution changed)
// makes the hub reopen the source at once instead of reporting an error.
type restarter interface{ Restart() bool }

// A source with Describe (e.g. "1920×1080 at 60 Hz") adds it to the status.
type describer interface{ Describe() string }

// Opener opens the source; called when the first viewer connects.
type Opener func() (Source, error)

// AudioSource produces Opus packets of AudioFrame each.
type AudioSource interface {
	Next(timeout time.Duration) (pkt []byte, ok bool, err error)
	Close()
}

// AudioOpener opens the audio source.
type AudioOpener func() (AudioSource, error)

// AudioFrame is the duration of one Opus packet.
const AudioFrame = 20 * time.Millisecond

const opusFmtp = "minptime=10;useinbandfec=1;stereo=1;sprop-stereo=1"

// H.264 as produced by the encoder (profile_*.go).
const h264Fmtp = "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + h264Profile

// MaxViewers bounds concurrent WebRTC sessions.
const MaxViewers = 4

// Hub owns the shared video track and the source pipeline.
type Hub struct {
	open    Opener
	udpPort int
	media   *webrtc.MediaEngine
	ir      *interceptor.Registry
	track   *webrtc.TrackLocalStaticRTP
	audio   *webrtc.TrackLocalStaticSample
	log     *log.Logger

	// Optional HDMI audio: opened while viewers are connected and enabled()
	// is true.
	audioOpen    AudioOpener
	audioEnabled func() bool
	audioStatus  atomic.Value // string

	// The ICE UDP mux snapshots the host's addresses when it is created, so it
	// is rebuilt (while no viewer is connected) whenever they change, e.g. when
	// DHCP finishes after skvmd has started.
	api      *webrtc.API
	conn     *net.UDPConn
	apiAddrs string

	// While the KVM switches computers, video that still comes may be of the
	// one before: it is dropped until holdUntil, or until the input is lost
	// or opened again.
	holdMu    sync.Mutex
	holdUntil time.Time
	switchAt  time.Time // when the last switch began; zero once its first picture was sent

	wantIDR atomic.Bool
	reopen  atomic.Bool
	status  atomic.Value // string

	// Optional keyboard/mouse input from the "hid" data channel.
	input   func(msg []byte) error
	release func()
	// Optional audit hook: event, client address, detail.
	event func(event, addr, detail string)

	mu      sync.Mutex
	peers   map[*webrtc.PeerConnection]*peer
	joining int           // offers being answered: each has a viewer's place
	stop    chan struct{} // ends the pipeline; nil while none is wanted
	done    chan struct{} // closed when the last pipeline started has ended
}

// peer is one viewer: its client address and the check that its login
// session is still live.
type peer struct {
	addr  string
	alive func() bool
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
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: opusFmtp,
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	ir := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, ir); err != nil {
		return nil, err
	}

	track, err := newVideoTrack()
	if err != nil {
		return nil, err
	}

	// Same stream ID as the video, so the browser plays both in one element.
	audio, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2, SDPFmtpLine: opusFmtp,
	}, "audio", "skvm")
	if err != nil {
		return nil, err
	}

	h := &Hub{
		open:    open,
		udpPort: udpPort,
		media:   m,
		ir:      ir,
		track:   track,
		audio:   audio,
		log:     logger,
		peers:   map[*webrtc.PeerConnection]*peer{},
	}
	h.status.Store("idle")
	h.audioStatus.Store("unavailable")
	return h, nil
}

// hostAddrs lists the usable unicast addresses, sorted, as one string.
func hostAddrs() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	var out []string
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
			out = append(out, ipn.IP.String())
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// apiLocked returns an API whose UDP mux knows the current addresses,
// rebuilding it if they changed and no viewer is using the old one.
// Caller holds h.mu.
func (h *Hub) apiLocked() (*webrtc.API, error) {
	addrs := hostAddrs()
	if addrs == "" {
		return nil, errors.New("no network address yet")
	}
	if h.api != nil && (addrs == h.apiAddrs || len(h.peers)+h.joining > 0) {
		return h.api, nil
	}
	if h.conn != nil {
		_ = h.conn.Close()
		h.conn, h.api = nil, nil
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: h.udpPort})
	if err != nil {
		return nil, fmt.Errorf("webrtc udp port %d: %w", h.udpPort, err)
	}
	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
	se.SetLite(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	h.conn = conn
	h.apiAddrs = addrs
	h.api = webrtc.NewAPI(webrtc.WithMediaEngine(h.media), webrtc.WithInterceptorRegistry(h.ir), webrtc.WithSettingEngine(se))
	h.log.Printf("webrtc: host addresses %s", addrs)
	return h.api, nil
}

// SetInput enables keyboard/mouse input over the "hid" data channel. handle
// gets each binary message; release is called when a channel closes so no key
// or button stays pressed. Call before serving.
func (h *Hub) SetInput(handle func(msg []byte) error, release func()) {
	h.input, h.release = handle, release
}

// SetEvents installs an audit hook. Call before serving.
// SetAudio adds HDMI audio: open is called while viewers are connected and
// enabled() is true (checked every second).
func (h *Hub) SetAudio(open AudioOpener, enabled func() bool) {
	h.audioOpen, h.audioEnabled = open, enabled
	h.audioStatus.Store("idle")
}

// AudioStatus is "unavailable", "idle", "off", "no audio", "live" or an error.
func (h *Hub) AudioStatus() string { return h.audioStatus.Load().(string) }

func (h *Hub) SetEvents(f func(event, addr, detail string)) { h.event = f }

func (h *Hub) emit(event, addr, detail string) {
	if h.event != nil {
		h.event(event, addr, detail)
	}
}

// Reopen makes a running pipeline close and open its video source again, for
// a setting that is read when it opens (the bitrate).
func (h *Hub) Reopen() { h.reopen.Store(true) }

// Status is a short human-readable pipeline state.
func (h *Hub) Status() string {
	s := h.status.Load().(string)
	if strings.HasPrefix(s, "streaming") && h.held() {
		return "switching"
	}
	return s
}

const (
	switchMax    = 15 * time.Second        // the switch itself never takes this long
	switchSettle = 1500 * time.Millisecond // the input is lost sooner, if it is
)

// Switching tells the hub that another computer is being selected (true) and
// that it has been (false). After Switching(true), at most the picture that is
// being sent is still of the computer before, and Status is "switching"
// instead of "streaming".
func (h *Hub) Switching(on bool) {
	h.holdMu.Lock()
	defer h.holdMu.Unlock()
	if on {
		h.switchAt = time.Now()
		h.holdUntil = h.switchAt.Add(switchMax)
	} else if !h.holdUntil.IsZero() {
		h.holdUntil = time.Now().Add(switchSettle)
	}
}

func (h *Hub) held() bool {
	h.holdMu.Lock()
	defer h.holdMu.Unlock()
	return time.Now().Before(h.holdUntil)
}

// unhold: what comes from now on is the selected computer's.
func (h *Hub) unhold() {
	h.holdMu.Lock()
	h.holdUntil = time.Time{}
	h.holdMu.Unlock()
}

// logSwitch notes how long after the start of a switch something happened, so
// the log shows where the time goes. done: it was the last step.
func (h *Hub) logSwitch(done bool, format string, args ...any) {
	h.holdMu.Lock()
	at := h.switchAt
	if done {
		h.switchAt = time.Time{}
	}
	h.holdMu.Unlock()
	if d := time.Since(at); !at.IsZero() && d < time.Minute { // later it's the computer that woke up
		h.log.Printf("switch: after %d ms: %s", d.Milliseconds(), fmt.Sprintf(format, args...))
	}
}

// Viewers is the number of connected sessions.
func (h *Hub) Viewers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.peers)
}

// ErrBusy is returned when MaxViewers sessions already exist.
var ErrBusy = errors.New("too many viewers")

// Answer takes a browser's offer (non-trickle) and returns the full answer.
// alive reports whether the viewer's login session is still live: once it
// isn't, keyboard and mouse input is refused and the viewer is disconnected
// (CheckSessions, and on the next input).
func (h *Hub) Answer(ctx context.Context, offer webrtc.SessionDescription, addr string, alive func() bool) (*webrtc.SessionDescription, error) {
	if offer.Type != webrtc.SDPTypeOffer {
		return nil, errors.New("not an offer")
	}
	if alive == nil || !alive() {
		return nil, errors.New("no live session")
	}
	h.mu.Lock()
	if len(h.peers)+h.joining >= MaxViewers {
		h.mu.Unlock()
		return nil, ErrBusy
	}
	api, err := h.apiLocked()
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	h.joining++
	h.mu.Unlock()
	joined := false
	defer func() {
		if !joined {
			h.mu.Lock()
			h.joining--
			h.mu.Unlock()
		}
	}()

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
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
	if h.audioOpen != nil {
		as, err := pc.AddTrack(h.audio)
		if err != nil {
			return fail(err)
		}
		go func() { // drain RTCP so the interceptors keep working
			buf := make([]byte, 1500)
			for {
				if _, _, err := as.Read(buf); err != nil {
					return
				}
			}
		}()
	}

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "hid" || h.input == nil {
			_ = dc.Close()
			return
		}
		var bad atomic.Int32
		dc.OnOpen(func() { h.emit("input_start", addr, "") })
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			if !alive() {
				go h.revoke(pc)
				return
			}
			if m.IsString || len(m.Data) > 16 {
				bad.Add(1)
				return
			}
			if err := h.input(m.Data); err != nil && bad.Add(1) <= 3 {
				h.log.Printf("input: %v", err)
			}
		})
		dc.OnClose(func() {
			if h.release != nil {
				h.release()
			}
			h.emit("input_end", addr, "")
		})
	})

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

	if !strings.Contains(pc.LocalDescription().SDP, "a=candidate:") {
		return fail(errors.New("no ICE candidates (no usable network address?)"))
	}

	h.mu.Lock()
	joined = true
	h.joining--
	h.peers[pc] = &peer{addr: addr, alive: alive}
	h.emit("viewer_connect", addr, "")
	if h.stop == nil {
		before, stop, done := h.done, make(chan struct{}), make(chan struct{})
		h.stop, h.done = stop, done
		go func() {
			if before != nil {
				<-before // the capture opens once at a time
			}
			h.run(stop, done)
		}()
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

// CheckSessions disconnects every viewer whose login session has ended.
// skvmd calls it every few seconds and right after a logout or a password
// change.
func (h *Hub) CheckSessions() {
	h.mu.Lock()
	var gone []*webrtc.PeerConnection
	for pc, p := range h.peers {
		if !p.alive() {
			gone = append(gone, pc)
		}
	}
	h.mu.Unlock()
	for _, pc := range gone {
		h.revoke(pc)
	}
}

// revoke disconnects a viewer whose session ended, releasing any keys or
// buttons it held.
func (h *Hub) revoke(pc *webrtc.PeerConnection) {
	h.mu.Lock()
	p, ok := h.peers[pc]
	h.mu.Unlock()
	if !ok {
		return
	}
	h.emit("viewer_revoked", p.addr, "login session ended")
	if h.release != nil {
		h.release()
	}
	h.remove(pc)
}

func (h *Hub) remove(pc *webrtc.PeerConnection) {
	h.mu.Lock()
	if p, ok := h.peers[pc]; ok {
		delete(h.peers, pc)
		h.emit("viewer_disconnect", p.addr, "")
		if len(h.peers) == 0 && h.stop != nil {
			close(h.stop)
			done := h.done
			h.stop = nil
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

// runAudio pumps HDMI audio while the pipeline runs.
func (h *Hub) runAudio(stop <-chan struct{}) {
	wait := func(d time.Duration) bool {
		select {
		case <-stop:
			return false
		case <-time.After(d):
			return true
		}
	}
	defer h.audioStatus.Store("idle")
	// The audio RTP timestamps must follow real time across gaps (no sound,
	// a reopen), or the browser's audio/video sync drifts. A gap is marked
	// as dropped frames, which advances the timestamp by the gap's length.
	var mediaT time.Time // real time the next packet's timestamp stands for
	backoff := 5 * time.Second
	lastErr := ""
	logErr := func(msg string) { // once per distinct message
		h.audioStatus.Store("error: " + msg)
		if msg != lastErr {
			h.log.Printf("audio: %s", msg)
			lastErr = msg
		}
	}
	for {
		if !h.audioEnabled() {
			h.audioStatus.Store("off")
			if !wait(time.Second) {
				return
			}
			continue
		}
		src, err := h.audioOpen()
		if err != nil {
			logErr(err.Error())
			if !wait(backoff) {
				return
			}
			backoff = min(backoff*2, time.Minute)
			continue
		}
		check := time.Now().Add(time.Second)
		for {
			select {
			case <-stop:
				src.Close()
				return
			default:
			}
			if now := time.Now(); now.After(check) {
				check = now.Add(time.Second)
				if !h.audioEnabled() {
					break
				}
			}
			pkt, ok, err := src.Next(200 * time.Millisecond)
			if err != nil {
				logErr(err.Error())
				break
			}
			if !ok {
				h.audioStatus.Store("no audio")
				continue
			}
			if lastErr != "" {
				h.log.Print("audio: capturing")
				lastErr = ""
			}
			backoff = 5 * time.Second
			h.audioStatus.Store("live")
			sample := pionmedia.Sample{Data: pkt, Duration: AudioFrame}
			now := time.Now()
			if mediaT.IsZero() {
				mediaT = now
			}
			// Packets can arrive in short bursts (the capture ring holds
			// 80 ms); only a lag beyond that is a real gap.
			if lag := now.Sub(mediaT); lag > 200*time.Millisecond {
				n := min(lag/AudioFrame, 1000)
				sample.PrevDroppedPackets = uint16(n)
				mediaT = mediaT.Add(n * AudioFrame)
			}
			mediaT = mediaT.Add(AudioFrame)
			if err := h.audio.WriteSample(sample); err != nil &&
				!errors.Is(err, io.ErrClosedPipe) {
				h.log.Printf("audio write: %v", err)
			}
		}
		src.Close()
		d := time.Second // turned off, or a read error: back off on errors
		if lastErr != "" {
			d, backoff = backoff, min(backoff*2, time.Minute)
		}
		if !wait(d) {
			return
		}
	}
}

func (h *Hub) run(stop <-chan struct{}, done chan<- struct{}) {
	audioDone := make(chan struct{})
	if h.audioOpen != nil {
		go func() { defer close(audioDone); h.runAudio(stop) }()
	} else {
		close(audioDone)
	}
	// One sender across reopens, so a resolution change keeps real-time
	// timestamps. Few pictures wait: each one makes the video older.
	frames, sent := make(chan frame, 2), make(chan struct{})
	go h.sendVideo(frames, stop, sent)
	defer func() { close(frames); <-sent; <-audioDone; close(done) }()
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
		h.reopen.Store(false) // before open reads the settings: a later change isn't lost
		opening := time.Now()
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
		h.logSwitch(false, "video capture open, which took %d ms", time.Since(opening).Milliseconds())
		h.wantIDR.Store(true)
		streaming := "streaming"
		if d, ok := src.(describer); ok {
			streaming += " · " + d.Describe()
		}
		for {
			select {
			case <-stop:
				src.Close()
				h.status.Store("idle")
				return
			default:
			}
			if h.reopen.Swap(false) {
				h.log.Print("video: settings changed, reopening the capture")
				src.Close()
				break
			}
			force := h.wantIDR.Swap(false)
			au, key, ok, err := src.Next(time.Second, force)
			if r, ok := err.(restarter); ok && r.Restart() {
				h.log.Printf("video: %v", err)
				h.status.Store("input changed, restarting video")
				src.Close()
				h.unhold()
				break
			}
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
			h.status.Store(streaming)
			if h.held() {
				h.wantIDR.Store(true) // the first one sent must stand alone
				continue
			}
			select {
			case frames <- frame{au, key, time.Now()}:
			case <-stop: // the loop ends above
			}
		}
	}
}
