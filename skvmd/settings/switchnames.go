// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The owner's names for the computers on the RM4PE's switch, one per port
// ("" for none), for the viewer and the front display.
var switchNamesFile = "/data/switch-names.json"

// MaxComputerName is the longest name, in characters.
const MaxComputerName = 24

// SwitchNames returns one entry per port, "" where there is no name.
func SwitchNames() []string {
	names := make([]string, SwitchPorts)
	b, err := os.ReadFile(switchNamesFile)
	if err != nil {
		return names
	}
	var saved []string
	if json.Unmarshal(b, &saved) != nil {
		return names
	}
	if saved, err = CheckSwitchNames(saved); err != nil {
		return names
	}
	return saved
}

// ComputerName is what a computer is called: its name, or its number.
func ComputerName(names []string, port int) string {
	if port >= 1 && port <= len(names) && names[port-1] != "" {
		return names[port-1]
	}
	return fmt.Sprintf("Computer %d", port)
}

// CheckSwitchNames returns the names without surrounding spaces, or what is
// wrong with them. No two computers may be called the same.
func CheckSwitchNames(names []string) ([]string, error) {
	if len(names) != SwitchPorts {
		return nil, fmt.Errorf("need %d names", SwitchPorts)
	}
	out := make([]string, len(names))
	for i, n := range names {
		if !utf8.ValidString(n) {
			return nil, errors.New("a name is not valid text")
		}
		n = strings.TrimSpace(n)
		if utf8.RuneCountInString(n) > MaxComputerName {
			return nil, fmt.Errorf("the name of computer %d is longer than %d characters", i+1, MaxComputerName)
		}
		for _, r := range n {
			if !unicode.IsPrint(r) {
				return nil, fmt.Errorf("the name of computer %d has a character that can't be shown", i+1)
			}
		}
		out[i] = n
	}
	for i := range out {
		for j := range i {
			if strings.EqualFold(ComputerName(out, i+1), ComputerName(out, j+1)) {
				return nil, fmt.Errorf("computers %d and %d would both be called %q", j+1, i+1, ComputerName(out, i+1))
			}
		}
	}
	return out, nil
}

// SetSwitchNames checks and saves the names.
func SetSwitchNames(names []string) error {
	names, err := CheckSwitchNames(names)
	if err != nil {
		return err
	}
	b, err := json.Marshal(names)
	if err != nil {
		return err
	}
	return writeAtomic(switchNamesFile, append(b, '\n'), 0o600)
}
