// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkEDID(t *testing.T, name string, e []byte) {
	t.Helper()
	if len(e) != 256 {
		t.Fatalf("%s: %d bytes", name, len(e))
	}
	if !bytes.Equal(e[:8], []byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0}) {
		t.Errorf("%s: bad header", name)
	}
	for b := 0; b < 2; b++ {
		var s byte
		for _, c := range e[b*128 : b*128+128] {
			s += c
		}
		if s != 0 {
			t.Errorf("%s: block %d checksum", name, b)
		}
	}
	if e[126] != 1 || e[128] != 2 {
		t.Errorf("%s: no CTA extension", name)
	}
	if d := int(e[130]); d < 4 || d > 127 {
		t.Errorf("%s: CTA data block end %d", name, d)
	}
}

// preferred decodes the first detailed timing.
func preferred(e []byte) (w, h, pclk int) {
	d := e[54:72]
	pclk = int(d[0]) | int(d[1])<<8
	w = int(d[2]) | int(d[4]>>4)<<8
	h = int(d[5]) | int(d[7]>>4)<<8
	return
}

func TestModeEDIDs(t *testing.T) {
	e, err := ModeEDID(AutoMode)
	if err != nil {
		t.Fatal(err)
	}
	checkEDID(t, "auto", e)
	if w, h, _ := preferred(e); w != 1920 || h != 1080 {
		t.Errorf("auto: preferred %dx%d", w, h)
	}
	for _, m := range DisplayModes {
		e, err := ModeEDID(m.ID)
		if err != nil {
			t.Fatal(err)
		}
		checkEDID(t, m.ID, e)
		w, h, pclk := preferred(e)
		if w != m.t.W || h != m.t.H || pclk != m.t.PixelKHz/10 {
			t.Errorf("%s: preferred %dx%d %d", m.ID, w, h, pclk*10)
		}
		htot := m.t.W + m.t.HFP + m.t.HSync + m.t.HBP
		vtot := m.t.H + m.t.VFP + m.t.VSync + m.t.VBP
		hz := float64(m.t.PixelKHz) * 1000 / float64(htot*vtot)
		if hz < float64(m.t.Hz)-0.5 || hz > float64(m.t.Hz)+0.5 {
			t.Errorf("%s: timing gives %.2f Hz", m.ID, hz)
		}
		if m.t.PixelKHz > 300000 {
			t.Errorf("%s: pixel clock %d kHz over the capture's 300 MHz", m.ID, m.t.PixelKHz)
		}
		// range limits (4th descriptor slot is the name or limits)
		var lim []byte
		for i := 0; i < 4; i++ {
			d := e[54+18*i : 72+18*i]
			if d[0] == 0 && d[1] == 0 && d[3] == 0xfd {
				lim = d
			}
		}
		if lim == nil {
			t.Fatalf("%s: no range limits", m.ID)
		}
		hk := m.t.PixelKHz / htot
		if m.t.Hz < int(lim[5]) || m.t.Hz > int(lim[6]) || hk < int(lim[7]) || hk > int(lim[8]) ||
			m.t.PixelKHz > int(lim[9])*10000 || 60 < int(lim[5]) || 31 < int(lim[7]) {
			t.Errorf("%s: limits %v exclude the mode or 640x480", m.ID, lim[5:10])
		}
	}
	if _, err := ModeEDID("800x600@60"); err == nil {
		t.Error("unknown mode accepted")
	}
}

// On the GL-RMQ1 every offered mode must need four DisplayPort lanes, with the
// same picture size and refresh rate as on the other boards.
func TestDisplayPortEDIDs(t *testing.T) {
	auto, err := modeEDID(AutoMode, true)
	if err != nil {
		t.Fatal(err)
	}
	checkEDID(t, "auto", auto)
	n := 0
	timings := func(name string, e []byte) {
		all := [][]byte{e[54:72], e[72:90], e[90:108], e[108:126]}
		for p := 128 + int(e[130]); p+18 <= 255; p += 18 {
			all = append(all, e[p:p+18])
		}
		for _, d := range all {
			khz := (int(d[0]) | int(d[1])<<8) * 10
			if khz == 0 {
				continue
			}
			n++
			w, h := int(d[2])|int(d[4]>>4)<<8, int(d[5])|int(d[7]>>4)<<8
			hb, vb := int(d[3])|int(d[4]&15)<<8, int(d[6])|int(d[7]&15)<<8
			hz := float64(khz) * 1000 / float64((w+hb)*(h+vb))
			if khz < minDPKHz || khz > 300000 {
				t.Errorf("%s: %dx%d at %d kHz", name, w, h, khz)
			}
			if hz < 23.5 || hz > 60.5 {
				t.Errorf("%s: %dx%d at %.2f Hz", name, w, h, hz)
			}
		}
		for _, v := range e[133 : 133+int(e[132]&31)] {
			if e[132]>>5 == 2 && v != 16 && v != 31 {
				t.Errorf("%s: offers CTA mode %d, which needs less than four lanes", name, v)
			}
		}
	}
	timings("auto", auto)
	if n != 7 {
		t.Errorf("auto: %d detailed timings, want 7", n)
	}
	if _, err := modeEDID("3840x2160@30", true); err == nil {
		t.Error("offers 4K, which the GL-RMQ1 has no memory for")
	}
	if n := len(modesFor(true)); n != len(DisplayModes)-1 {
		t.Errorf("%d modes", n)
	}
	for _, m := range modesFor(true) {
		e, err := modeEDID(m.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		checkEDID(t, m.ID, e)
		timings(m.ID, e)
		if w, h, _ := preferred(e); w != m.t.W || h != m.t.H {
			t.Errorf("%s: preferred %dx%d", m.ID, w, h)
		}
		f := fourLanes(m.t)
		hz := float64(f.PixelKHz) * 1000 / float64((f.W+f.HFP+f.HSync+f.HBP)*(f.H+f.VFP+f.VSync+f.VBP))
		if hz < float64(m.t.Hz)-0.3 || hz > float64(m.t.Hz)+0.3 {
			t.Errorf("%s: %.2f Hz", m.ID, hz)
		}
	}
}

// fakeEDID makes a writable edid file for the RAM (RM4PE) or flash (RM1PE)
// driver.
func fakeEDID(t *testing.T, flash bool) string {
	t.Helper()
	noEDID(t)
	root := t.TempDir()
	drv := "gsv1127x"
	if flash {
		drv = "LT6911C"
	}
	p := filepath.Join(root, drv, "1-0058", "edid")
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, nil, 0o600)
	g := filepath.Join(root, drv, "*", "edid")
	if flash {
		flashEDIDGlob = g
	} else {
		ramEDIDGlob = g
	}
	return p
}

func TestDisplayPerPort(t *testing.T) {
	dir, _ := fakeSwitch(t, "1 1 1\n2 1 1\n3 0 0\n4 0 0\n")
	edid := fakeEDID(t, false)
	auto, _ := ModeEDID(AutoMode)
	m720, _ := ModeEDID("1280x720@60")

	st := Display()
	if !st.Present || st.Flash || len(st.Modes) != 4 {
		t.Fatalf("state %+v", st)
	}
	// Start: computer 1 (unset = auto) is loaded.
	if err := RestoreDisplay(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(edid); !bytes.Equal(b, auto) {
		t.Fatal("auto EDID not loaded at start")
	}
	// Setting another computer doesn't load anything now.
	os.WriteFile(edid, nil, 0o600)
	if re, err := SetDisplayMode(2, "1280x720@60"); err != nil || re {
		t.Fatalf("set port 2: %v %v", re, err)
	}
	if b, _ := os.ReadFile(edid); len(b) != 0 {
		t.Fatal("EDID loaded for a computer that isn't selected")
	}
	if got := Display().Modes; got[1] != "1280x720@60" || got[0] != "" {
		t.Fatalf("modes %q", got)
	}
	// Switching to it loads its EDID; switching back loads auto again.
	if re, err := SetSwitchPort(2); err != nil || !re {
		t.Fatalf("switch to 2: %v %v", re, err)
	}
	if b, _ := os.ReadFile(edid); !bytes.Equal(b, m720) {
		t.Fatal("port 2 EDID not loaded")
	}
	if re, _ := SetSwitchPort(1); !re {
		t.Fatal("switch back didn't reload")
	}
	// Same EDID on both: no reload when switching.
	os.WriteFile(filepath.Join(dir, "port"), []byte("1\n"), 0o600)
	if _, err := SetDisplayMode(3, AutoMode); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(edid, nil, 0o600)
	if re, _ := SetSwitchPort(3); re {
		t.Fatal("reloaded the same EDID")
	}
	if b, _ := os.ReadFile(edid); len(b) != 0 {
		t.Fatal("wrote the same EDID again")
	}
	// The selected computer's change is applied at once.
	os.WriteFile(filepath.Join(dir, "port"), []byte("3\n"), 0o600)
	if re, err := SetDisplayMode(3, "1920x1080@50"); err != nil || !re {
		t.Fatalf("set selected: %v %v", re, err)
	}
	for _, bad := range []struct {
		port int
		mode string
	}{{0, AutoMode}, {5, AutoMode}, {1, "nope"}} {
		if _, err := SetDisplayMode(bad.port, bad.mode); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	b, _ := os.ReadFile(displayModesFile)
	if strings.Count(string(b), "\n") != 4 {
		t.Fatalf("saved %q", b)
	}
}

func TestDisplayFlash(t *testing.T) {
	noEDID(t)
	switchGlob = filepath.Join(t.TempDir(), "none", "*-0058")
	edid := fakeEDID(t, true)
	st := Display()
	if !st.Present || !st.Flash || len(st.Modes) != 1 {
		t.Fatalf("state %+v", st)
	}
	// Unset: the bridge's own EDID is left alone.
	if err := RestoreDisplay(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(edid); len(b) != 0 {
		t.Fatal("wrote flash without a setting")
	}
	if re, err := SetDisplayMode(1, "1920x1080@60"); err != nil || !re {
		t.Fatalf("set: %v %v", re, err)
	}
	want, _ := ModeEDID("1920x1080@60")
	if b, _ := os.ReadFile(edid); !bytes.Equal(b, want) {
		t.Fatal("not written")
	}
	// At the next start nothing is written again.
	os.WriteFile(edid, nil, 0o600)
	if err := RestoreDisplay(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(edid); len(b) != 0 {
		t.Fatal("flash rewritten at start")
	}
	if _, err := SetDisplayMode(2, AutoMode); err == nil {
		t.Fatal("port 2 accepted without a switch")
	}
}

func TestDisplayAbsent(t *testing.T) {
	noEDID(t)
	switchGlob = filepath.Join(t.TempDir(), "none", "*-0058")
	if Display().Present {
		t.Fatal("present without a driver")
	}
	if _, err := SetDisplayMode(1, AutoMode); err == nil {
		t.Fatal("set without a driver")
	}
	if err := RestoreDisplay(); err != nil {
		t.Fatal(err)
	}
}

// SKVM_EDID_DUMP=dir writes every EDID there (for checking with edid-decode).
func TestDumpEDIDs(t *testing.T) {
	dir := os.Getenv("SKVM_EDID_DUMP")
	if dir == "" {
		t.Skip("SKVM_EDID_DUMP not set")
	}
	ids := []string{AutoMode}
	dp := os.Getenv("SKVM_EDID_DP") != ""
	for _, m := range modesFor(dp) {
		ids = append(ids, m.ID)
	}
	for _, id := range ids {
		e, _ := modeEDID(id, dp)
		if err := os.WriteFile(filepath.Join(dir, id+".bin"), e, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
