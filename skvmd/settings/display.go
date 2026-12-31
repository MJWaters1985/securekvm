// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Display mode: the EDID the HDMI input presents, i.e. which resolutions
// the managed computer offers (edid.go builds them).
//
//	/data/display-modes          one mode ID per line: line n is computer n
//	                             on the RM4PE, the only line on the RM1PE
//	/data/display-edid-written   RM1PE: SHA-256 of the EDID last written to
//	                             the HDMI bridge's flash
//
// RM4PE: the GSV1127x keeps the EDID in RAM and its four-port switch passes
// that one EDID to all four computers, so the selected computer's EDID is
// loaded when switching (only if it differs from the loaded one: a load
// makes every computer re-detect the display). Unset ports use AutoMode.
// RM1PE: the LT6911C keeps it in flash; it is written when the setting
// changes (the driver skips the write if the flash already holds it).
// Unset, the bridge keeps the EDID it has.
var (
	displayModesFile   = "/data/display-modes"
	displayWrittenFile = "/data/display-edid-written"
	ramEDIDGlob        = "/sys/bus/i2c/drivers/gsv1127x/*/edid"
	flashEDIDGlob      = "/sys/bus/i2c/drivers/LT6911C/*/edid"
)

var (
	edidMu     sync.Mutex
	loadedEDID []byte // RM4PE: the EDID in the chip's RAM, nil before the first load
)

// DisplayState is the display-mode setting for the settings page.
type DisplayState struct {
	Present bool     `json:"present"` // the device can set the EDID
	Flash   bool     `json:"flash"`   // kept in the HDMI bridge's flash (RM1PE)
	Modes   []string `json:"modes"`   // per computer; "" not set by SecureKVM
	Choices []Mode   `json:"choices"` // besides AutoMode
}

func edidFile() (path string, flash bool) {
	if m, _ := filepath.Glob(ramEDIDGlob); len(m) > 0 {
		return m[0], false
	}
	if m, _ := filepath.Glob(flashEDIDGlob); len(m) > 0 {
		return m[0], true
	}
	return "", false
}

// displayPorts is how many computers have their own setting.
func displayPorts() int {
	if switchDir() != "" {
		return SwitchPorts
	}
	return 1
}

// savedModes reads the setting, one entry per computer ("" if unset).
func savedModes() []string {
	modes := make([]string, displayPorts())
	b, err := os.ReadFile(displayModesFile)
	if err != nil {
		return modes
	}
	for i, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if i < len(modes) && ValidMode(l) {
			modes[i] = l
		}
	}
	return modes
}

// Display reports the display-mode setting.
func Display() DisplayState {
	path, flash := edidFile()
	return DisplayState{Present: path != "", Flash: flash, Modes: savedModes(), Choices: BoardModes()}
}

// portEDID is the EDID for computer port (1-based); nil for "leave the
// bridge's EDID alone" (RM1PE, unset).
func portEDID(port int, flash bool) ([]byte, error) {
	modes := savedModes()
	if port < 1 || port > len(modes) {
		return nil, fmt.Errorf("computer %d: no such port", port)
	}
	m := modes[port-1]
	if m == "" {
		if flash {
			return nil, nil
		}
		m = AutoMode
	}
	return ModeEDID(m)
}

func writeEDID(path string, edid []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.Write(edid) // one write: the drivers take the whole EDID at once
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func edidSum(edid []byte) string {
	s := sha256.Sum256(edid)
	return hex.EncodeToString(s[:])
}

// Logf writes to privd's log; privd sets it.
var Logf = func(string, ...any) {}

// applyEDID makes the input present computer port's EDID. RAM (RM4PE):
// loaded unless already loaded. Flash (RM1PE): written unless the last
// written one is the same (force: write anyway; the driver still skips an
// identical one). Reports whether the computer will re-detect the display.
func applyEDID(port int, force bool) (bool, error) {
	edidMu.Lock()
	defer edidMu.Unlock()
	path, flash := edidFile()
	if path == "" {
		return false, nil
	}
	edid, err := portEDID(port, flash)
	if err != nil || edid == nil {
		return false, err
	}
	if flash {
		if b, err := os.ReadFile(displayWrittenFile); err == nil && !force &&
			strings.TrimSpace(string(b)) == edidSum(edid) {
			return false, nil
		}
		if err := writeEDID(path, edid); err != nil {
			return false, fmt.Errorf("writing the EDID to the HDMI bridge: %w", err)
		}
		return true, writeAtomic(displayWrittenFile, []byte(edidSum(edid)+"\n"), 0o600)
	}
	if bytes.Equal(edid, loadedEDID) {
		return false, nil
	}
	start := time.Now()
	if err := writeEDID(path, edid); err != nil {
		loadedEDID = nil
		return false, fmt.Errorf("loading the EDID: %w", err)
	}
	loadedEDID = edid
	Logf("display data for computer %d loaded in %d ms", port, time.Since(start).Milliseconds())
	return true, nil
}

// SetDisplayMode saves computer port's mode (port 1 on boards without a
// switch) and applies it if that computer is the one connected. Reports
// whether the computer will re-detect the display now.
func SetDisplayMode(port int, mode string) (bool, error) {
	if !ValidMode(mode) {
		return false, fmt.Errorf("unknown display mode %q", mode)
	}
	if path, _ := edidFile(); path == "" {
		return false, errors.New("this device can't set the display mode")
	}
	modes := savedModes()
	if port < 1 || port > len(modes) {
		return false, fmt.Errorf("computer must be 1 to %d", len(modes))
	}
	modes[port-1] = mode
	if err := writeAtomic(displayModesFile, []byte(strings.Join(modes, "\n")+"\n"), 0o600); err != nil {
		return false, err
	}
	cur := 1
	if s, err := Switch(); err == nil && s.Present {
		cur = s.Port
	}
	if port != cur {
		return false, nil // loaded when switching to it
	}
	return applyEDID(port, true)
}

// RestoreDisplay applies the connected computer's EDID (privd start).
func RestoreDisplay() error {
	cur := 1
	if s, err := Switch(); err == nil && s.Present {
		cur = s.Port
	}
	_, err := applyEDID(cur, false)
	return err
}
