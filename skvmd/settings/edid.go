// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"encoding/binary"
	"fmt"
)

// EDIDs the KVM presents to the managed computer: what resolutions and
// refresh rates it offers. SecureKVM builds them itself (base block and one
// CTA-861 extension with HDMI audio, 256 bytes), either offering every mode
// the capture handles (AutoMode: the computer picks, 1080p60 preferred) or
// a single mode, so the computer uses that one.

// Timing is one video mode's timing, as in VESA DMT and CTA-861.
type Timing struct {
	W, H            int
	Hz              int
	PixelKHz        int
	HFP, HSync, HBP int
	VFP, VSync, VBP int
	HPos, VPos      bool // sync polarity: positive
	VIC             int  // CTA-861 video code, 0 if none
}

// Mode is a display-mode setting choice.
type Mode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	t     Timing
}

// AutoMode lets the computer choose from every supported mode.
const AutoMode = "auto"

// DisplayModes are the choices besides AutoMode, largest first. All fit the
// capture (up to 3840×2160 at 30 Hz, 300 MHz pixel clock), except on the
// GL-RMQ1; see modesFor.
var DisplayModes = []Mode{
	{"3840x2160@30", "3840 × 2160, 30 Hz", t4k30},
	{"2560x1440@60", "2560 × 1440, 60 Hz", t1440p60},
	{"1920x1200@60", "1920 × 1200, 60 Hz", t1920x1200},
	{"1920x1080@60", "1920 × 1080, 60 Hz", t1080p60},
	{"1920x1080@50", "1920 × 1080, 50 Hz", t1080p50},
	{"1920x1080@30", "1920 × 1080, 30 Hz", t1080p30},
	{"1680x1050@60", "1680 × 1050, 60 Hz", t1680x1050},
	{"1600x900@60", "1600 × 900, 60 Hz", t1600x900},
	{"1440x900@60", "1440 × 900, 60 Hz", t1440x900},
	{"1366x768@60", "1366 × 768, 60 Hz", t1366x768},
	{"1280x1024@60", "1280 × 1024, 60 Hz", t1280x1024},
	{"1280x800@60", "1280 × 800, 60 Hz", t1280x800},
	{"1280x720@60", "1280 × 720, 60 Hz", t720p60},
	{"1024x768@60", "1024 × 768, 60 Hz", t1024x768},
}

var (
	// CTA-861
	t4k30    = Timing{3840, 2160, 30, 297000, 176, 88, 296, 8, 10, 72, true, true, 95}
	t4k25    = Timing{3840, 2160, 25, 297000, 1056, 88, 296, 8, 10, 72, true, true, 94}
	t4k24    = Timing{3840, 2160, 24, 297000, 1276, 88, 296, 8, 10, 72, true, true, 93}
	t1080p60 = Timing{1920, 1080, 60, 148500, 88, 44, 148, 4, 5, 36, true, true, 16}
	t1080p50 = Timing{1920, 1080, 50, 148500, 528, 44, 148, 4, 5, 36, true, true, 31}
	t1080p30 = Timing{1920, 1080, 30, 74250, 88, 44, 148, 4, 5, 36, true, true, 34}
	t1080p24 = Timing{1920, 1080, 24, 74250, 638, 44, 148, 4, 5, 36, true, true, 32}
	t720p60  = Timing{1280, 720, 60, 74250, 110, 40, 220, 5, 5, 20, true, true, 4}
	t720p50  = Timing{1280, 720, 50, 74250, 440, 40, 220, 5, 5, 20, true, true, 19}
	t480p60  = Timing{640, 480, 60, 25175, 16, 96, 48, 10, 2, 33, false, false, 1}
	// VESA DMT (reduced blanking where DMT defines only that, or where the
	// normal one exceeds the capture's pixel clock)
	t1440p60   = Timing{2560, 1440, 60, 241500, 48, 32, 80, 3, 5, 33, true, false, 0}
	t1920x1200 = Timing{1920, 1200, 60, 154000, 48, 32, 80, 3, 6, 26, true, false, 0}
	t1680x1050 = Timing{1680, 1050, 60, 146250, 104, 176, 280, 3, 6, 30, false, true, 0}
	t1600x900  = Timing{1600, 900, 60, 108000, 24, 80, 96, 1, 3, 96, true, true, 0}
	t1440x900  = Timing{1440, 900, 60, 106500, 80, 152, 232, 3, 6, 25, false, true, 0}
	t1366x768  = Timing{1366, 768, 60, 85500, 70, 143, 213, 3, 3, 24, true, true, 0}
	t1280x1024 = Timing{1280, 1024, 60, 108000, 48, 112, 248, 1, 3, 38, true, true, 0}
	t1280x800  = Timing{1280, 800, 60, 83500, 72, 128, 200, 3, 6, 22, false, true, 0}
	t1024x768  = Timing{1024, 768, 60, 65000, 24, 136, 160, 3, 6, 29, false, false, 0}
)

// maxDPWidth is the GL-RMQ1's limit: it is made for 2560×1440 at 60 Hz, and
// its memory for captured frames doesn't hold 3840×2160.
const maxDPWidth = 2560

// modesFor returns the choices for a board, dp being the GL-RMQ1's kind.
func modesFor(dp bool) []Mode {
	if !dp {
		return DisplayModes
	}
	var l []Mode
	for _, m := range DisplayModes {
		if m.t.W <= maxDPWidth {
			l = append(l, m)
		}
	}
	return l
}

// BoardModes are this device's choices besides AutoMode.
func BoardModes() []Mode { return modesFor(BoardDisplayPort(System().Board)) }

// ValidMode reports whether id is AutoMode or one of BoardModes.
func ValidMode(id string) bool {
	if id == AutoMode {
		return true
	}
	for _, m := range BoardModes() {
		if m.ID == id {
			return true
		}
	}
	return false
}

// minDPKHz is the lowest pixel clock the GL-RMQ1's bridge is given. It takes
// its picture over DisplayPort and shows nothing unless all four lanes carry
// it (measured: 1280x720 works at 131 MHz and not at 96), but computers use
// as few lanes as the picture needs: two are enough up to 108 MHz at 24 bits
// per pixel.
const minDPKHz = 120000

// fourLanes gives a mode that needs too little bandwidth for four DisplayPort
// lanes a longer horizontal blanking; picture size and refresh rate stay the
// same. It is no longer the CTA-861 timing then.
func fourLanes(t Timing) Timing {
	if t.PixelKHz >= minDPKHz {
		return t
	}
	lines := t.H + t.VFP + t.VSync + t.VBP
	perSecond := lines * t.Hz
	total := (minDPKHz*1000/perSecond + 8) / 8 * 8
	t.HBP = total - t.W - t.HFP - t.HSync
	t.PixelKHz = (total*perSecond + 5000) / 10000 * 10 // EDIDs count in 10 kHz
	t.VIC = 0
	return t
}

// ModeEDID builds the EDID for a mode setting, for this device.
func ModeEDID(id string) ([]byte, error) {
	return modeEDID(id, BoardDisplayPort(System().Board))
}

func modeEDID(id string, dp bool) ([]byte, error) {
	if id == AutoMode {
		if dp {
			return autoEDIDDP(), nil
		}
		return autoEDID(), nil
	}
	for _, m := range modesFor(dp) {
		if m.ID == id {
			if dp && m.t.Hz < 50 {
				// Some computers (KDE, for one) avoid 30 Hz: without another choice
				// they take 640x480, which uses too few lanes for a picture.
				return singleEDID(fourLanes(m.t), t1080p60), nil
			}
			if dp {
				return singleEDID(fourLanes(m.t)), nil
			}
			return singleEDID(m.t), nil
		}
	}
	return nil, fmt.Errorf("unknown display mode %q", id)
}

// Image size in the EDID (a 27" 16:9 display); computers use it for DPI.
const imgWmm, imgHmm = 600, 340

func dtd(t Timing) []byte {
	hb := t.HFP + t.HSync + t.HBP
	vb := t.VFP + t.VSync + t.VBP
	b := make([]byte, 18)
	binary.LittleEndian.PutUint16(b[0:], uint16(t.PixelKHz/10))
	b[2] = byte(t.W)
	b[3] = byte(hb)
	b[4] = byte(t.W>>8<<4 | hb>>8)
	b[5] = byte(t.H)
	b[6] = byte(vb)
	b[7] = byte(t.H>>8<<4 | vb>>8)
	b[8] = byte(t.HFP)
	b[9] = byte(t.HSync)
	b[10] = byte(t.VFP&0xf<<4 | t.VSync&0xf)
	b[11] = byte(t.HFP>>8<<6 | t.HSync>>8<<4 | t.VFP>>4<<2 | t.VSync>>4)
	b[12] = byte(imgWmm & 0xff)
	b[13] = byte(imgHmm & 0xff)
	b[14] = byte(imgWmm>>8<<4 | imgHmm>>8)
	b[17] = 0x18 // digital separate sync
	if t.VPos {
		b[17] |= 0x04
	}
	if t.HPos {
		b[17] |= 0x02
	}
	return b
}

func descriptor(tag byte, data []byte) []byte {
	b := make([]byte, 18)
	b[3] = tag
	copy(b[5:], data)
	return b
}

func descText(s string) []byte {
	b := []byte(s)
	if len(b) < 13 {
		b = append(b, '\n')
		for len(b) < 13 {
			b = append(b, ' ')
		}
	}
	return b[:13]
}

// rangeLimits: vertical/horizontal rate limits and max pixel clock. GTF is
// off in the feature byte, so the computer offers only the listed modes.
func rangeLimits(minV, maxV, minHk, maxHk, maxMHz int) []byte {
	d := []byte{byte(minV), byte(maxV), byte(minHk), byte(maxHk), byte((maxMHz + 9) / 10), 0x00,
		'\n', ' ', ' ', ' ', ' ', ' ', ' '}
	return descriptor(0xfd, d)
}

func checksum(b []byte) {
	var s byte
	for _, c := range b[:127] {
		s += c
	}
	b[127] = -s
}

// stdTiming encodes a DMT mode for the standard timings list.
func stdTiming(w, h, hz int) [2]byte {
	var ar byte
	switch {
	case w*10 == h*16:
		ar = 0
	case w*3 == h*4:
		ar = 1
	case w*4 == h*5:
		ar = 2
	default: // 16:9
		ar = 3
	}
	return [2]byte{byte(w/8 - 31), ar<<6 | byte(hz-60)}
}

// base builds block 0: dtds (up to 2, the first preferred), established and
// standard timings, the name and range limits.
func base(dtds []Timing, est [3]byte, std [][2]byte, limits []byte) []byte {
	e := make([]byte, 128)
	copy(e, []byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0})
	// Manufacturer "SKV" (not a registered PNP ID), product 1, no serial.
	binary.BigEndian.PutUint16(e[8:], uint16(('S'-64)<<10|('K'-64)<<5|('V'-64)))
	binary.LittleEndian.PutUint16(e[10:], 1)
	e[16], e[17] = 0, 2026-1990 // model year 2026
	e[18], e[19] = 1, 3         // EDID 1.3, as HDMI requires
	e[20] = 0x80                // digital
	e[21], e[22] = imgWmm/10, imgHmm/10
	e[23] = 120  // gamma 2.2
	e[24] = 0x0e // RGB colour, sRGB default, preferred timing (no GTF)

	copy(e[25:35], []byte{0xee, 0x91, 0xa3, 0x54, 0x4c, 0x99, 0x26, 0x0f, 0x50, 0x54}) // sRGB
	copy(e[35:38], est[:])
	for i := 0; i < 8; i++ {
		s := [2]byte{1, 1}
		if i < len(std) {
			s = std[i]
		}
		copy(e[38+2*i:], s[:])
	}
	slots := [][]byte{}
	for _, t := range dtds {
		slots = append(slots, dtd(t))
	}
	slots = append(slots, descriptor(0xfc, descText("SecureKVM")), limits)
	for len(slots) < 4 {
		slots = append(slots, descriptor(0x10, nil))
	}
	for i, s := range slots[:4] {
		copy(e[54+18*i:], s)
	}
	e[126] = 1 // one extension
	checksum(e)
	return e
}

// cta builds the CTA-861 extension: video codes, LPCM stereo audio, the
// HDMI vendor block (TMDS up to 300 MHz), RGB quantization selectable, and
// extra detailed timings.
func cta(vics []int, dtds []Timing) []byte {
	c := make([]byte, 128)
	c[0], c[1] = 0x02, 3
	var blk []byte
	if len(vics) > 0 {
		blk = append(blk, byte(0x40|len(vics)))
		for _, v := range vics {
			blk = append(blk, byte(v))
		}
	}
	blk = append(blk, 0x23, 0x09, 0x07, 0x07)                         // audio: LPCM, 2 ch, 32/44.1/48 kHz, 16/20/24 bit
	blk = append(blk, 0x83, 0x01, 0x00, 0x00)                         // speakers: front left/right
	blk = append(blk, 0x67, 0x03, 0x0c, 0x00, 0x10, 0x00, 0x00, 0x3c) // HDMI, 1.0.0.0, max TMDS 300 MHz
	blk = append(blk, 0xe2, 0x00, 0x4a)                               // video capability: RGB quantization selectable
	copy(c[4:], blk)
	c[2] = byte(4 + len(blk))
	c[3] = 0xc1 // underscanned by default, basic audio, one native mode (the preferred)
	p := 4 + len(blk)
	for _, t := range dtds {
		if p+18 > 127 {
			break
		}
		copy(c[p:], dtd(t))
		p += 18
	}
	checksum(c)
	return c
}

// autoEDID offers every mode the capture handles; 1920×1080 at 60 Hz is
// preferred.
func autoEDID() []byte {
	// Established: 640x480@60, 800x600@60, 1024x768@60.
	est := [3]byte{0x21, 0x08, 0x00}
	std := [][2]byte{
		stdTiming(1280, 1024, 60), stdTiming(1440, 900, 60), stdTiming(1680, 1050, 60),
		stdTiming(1280, 800, 60), stdTiming(1600, 900, 60),
	}
	b := base([]Timing{t1080p60, t1440p60}, est, std, rangeLimits(23, 61, 26, 90, 300))
	vics := []int{16, 31, 34, 32, 95, 94, 93, 4, 19, 1}
	return append(b, cta(vics, []Timing{t1920x1200, t1366x768})...)
}

// autoEDIDDP is autoEDID for the GL-RMQ1: only modes that use four lanes (see
// fourLanes), so the small ones are detailed timings of our own.
func autoEDIDDP() []byte {
	est := [3]byte{0x20, 0, 0} // 640x480 at 60 Hz, which every display must list
	std := [][2]byte{stdTiming(1680, 1050, 60)}
	b := base([]Timing{t1080p60, t1440p60}, est, std, rangeLimits(49, 61, 31, 90, 250))
	return append(b, cta([]int{16, 31}, []Timing{t1920x1200, fourLanes(t1600x900),
		fourLanes(t1440x900), fourLanes(t1280x1024), fourLanes(t720p60)})...)
}

// singleEDID offers t (and 640×480, which every display must support), and
// the modes in also.
func singleEDID(t Timing, also ...Timing) []byte {
	est := [3]byte{0x20, 0, 0}
	// Limits cover all of them; 640×480 at 60 Hz is 31.5 kHz, 25 MHz.
	minV, maxV, minHk, maxHk, maxMHz := 60, 60, 31, 31, 26
	var vics []int // 640x480 is in the established timings
	for _, m := range append([]Timing{t}, also...) {
		hk := m.PixelKHz / (m.W + m.HFP + m.HSync + m.HBP)
		minV, maxV = min(minV, m.Hz), max(maxV, m.Hz)
		minHk, maxHk = min(minHk, hk), max(maxHk, hk)
		maxMHz = max(maxMHz, m.PixelKHz/1000)
		if m.VIC != 0 {
			vics = append(vics, m.VIC)
		}
	}
	b := base([]Timing{t}, est, nil, rangeLimits(minV-1, maxV+1, minHk-1, maxHk+2, maxMHz+10))
	return append(b, cta(vics, nil)...)
}
