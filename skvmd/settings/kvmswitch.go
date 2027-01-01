// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The RM4PE's four-port switch (kernel/drivers/misc/gsv2705.c): its sysfs
// directory has "port" (selected port, 1-4, root-writable) and "ports"
// (one line per port: "<port> <hdmi> <usb>", 1 when a source is connected
// to its HDMI input / a computer to its USB port). Boards without it have
// no such directory. The selected port is kept in /data/switch-port and
// restored when privd starts.
var (
	switchGlob     = "/sys/bus/i2c/drivers/gsv2705/*-0058"
	switchPortFile = "/data/switch-port"
	udcGlob        = "/sys/class/udc/*/soft_connect"
	// How long the USB device port stays disconnected while the switch
	// moves it, so the computers on both ports see an unplug.
	switchUSBGap = 300 * time.Millisecond
	// One switch at a time: the web page and the front button can both ask.
	switchMu sync.Mutex
)

// SwitchPorts is the number of ports on the switch.
const SwitchPorts = 4

// SwitchPort is one port's state.
type SwitchPort struct {
	Port int  `json:"port"`
	HDMI bool `json:"hdmi"` // a source is connected to its HDMI input
	USB  bool `json:"usb"`  // a computer is connected to its USB port
}

// SwitchState is the switch, for the viewer's port selector.
type SwitchState struct {
	Present bool         `json:"present"`
	Port    int          `json:"port,omitempty"`
	Ports   []SwitchPort `json:"ports,omitempty"`
	// Names are the owner's names, one per port. Switch leaves them out:
	// only the root helper can read them (SwitchNames).
	Names []string `json:"names,omitempty"`
}

func switchDir() string {
	m, _ := filepath.Glob(switchGlob)
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

// Switch reads the switch's state; Present is false on boards without one.
func Switch() (SwitchState, error) {
	d := switchDir()
	if d == "" {
		return SwitchState{}, nil
	}
	s := SwitchState{Present: true}
	b, err := os.ReadFile(filepath.Join(d, "port"))
	if err != nil {
		return s, err
	}
	if s.Port, err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil {
		return s, fmt.Errorf("switch port: %q", b)
	}
	b, err = os.ReadFile(filepath.Join(d, "ports"))
	if err != nil {
		return s, err
	}
	s.Ports, err = parseSwitchPorts(string(b))
	return s, err
}

func parseSwitchPorts(text string) ([]SwitchPort, error) {
	var ports []SwitchPort
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		var p SwitchPort
		var h, u int
		if n, err := fmt.Sscanf(line, "%d %d %d", &p.Port, &h, &u); n != 3 || err != nil ||
			p.Port != len(ports)+1 || h > 1 || u > 1 || h < 0 || u < 0 {
			return nil, fmt.Errorf("switch ports: unexpected line %q", line)
		}
		p.HDMI, p.USB = h == 1, u == 1
		ports = append(ports, p)
	}
	if len(ports) != SwitchPorts {
		return nil, fmt.Errorf("switch ports: %d ports, expected %d", len(ports), SwitchPorts)
	}
	return ports, nil
}

// SetSwitchPort selects port (1-4) for HDMI and USB and remembers it.
// First it loads that computer's EDID if it differs from the loaded one
// (display.go); redetect reports that, so the viewer expects the computer
// to take a few seconds longer to show a picture. If it can't be loaded, the
// computer is selected all the same and keeps the EDID that is there.
func SetSwitchPort(port int) (redetect bool, err error) {
	if port < 1 || port > SwitchPorts {
		return false, fmt.Errorf("port must be 1 to %d", SwitchPorts)
	}
	d := switchDir()
	if d == "" {
		return false, errors.New("this device has no port switch")
	}
	switchMu.Lock()
	defer switchMu.Unlock()
	redetect, err = applyEDID(port, false)
	if err != nil {
		Logf("switch to computer %d: %v", port, err)
		redetect = false
	}
	if err := selectPort(d, port); err != nil {
		return redetect, err
	}
	return redetect, writeAtomic(switchPortFile, []byte(strconv.Itoa(port)+"\n"), 0o600)
}

// selectPort moves the switch with the USB device port disconnected, so
// the computer that loses the keyboard and mouse sees them unplugged and
// the one that gets them sees them plugged in.
func selectPort(dir string, port int) error {
	udcs, _ := filepath.Glob(udcGlob)
	for _, u := range udcs {
		_ = os.WriteFile(u, []byte("disconnect"), 0)
	}
	err := os.WriteFile(filepath.Join(dir, "port"), []byte(strconv.Itoa(port)), 0)
	time.Sleep(switchUSBGap)
	for _, u := range udcs {
		_ = os.WriteFile(u, []byte("connect"), 0)
	}
	if err != nil {
		return fmt.Errorf("switch to port %d: %w", port, err)
	}
	return nil
}

// RestoreSwitchPort selects the remembered port (privd start); the
// driver starts on port 1. Without a switch or a saved port it does nothing.
func RestoreSwitchPort() error {
	d := switchDir()
	if d == "" {
		return nil
	}
	b, err := os.ReadFile(switchPortFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	port, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || port < 1 || port > SwitchPorts {
		return fmt.Errorf("%s: bad port %q", switchPortFile, b)
	}
	if _, err := applyEDID(port, false); err != nil {
		return err
	}
	return selectPort(d, port)
}
