// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSwitchNames(t *testing.T) {
	switchNamesFile = filepath.Join(t.TempDir(), "switch-names.json")
	none := []string{"", "", "", ""}
	if got := SwitchNames(); !slices.Equal(got, none) {
		t.Fatalf("without a file: %q", got)
	}
	if err := SetSwitchNames([]string{" Media server ", "", "Büro", ""}); err != nil {
		t.Fatal(err)
	}
	got := SwitchNames()
	if !slices.Equal(got, []string{"Media server", "", "Büro", ""}) {
		t.Fatalf("saved: %q", got)
	}
	if a, b := ComputerName(got, 1), ComputerName(got, 2); a != "Media server" || b != "Computer 2" {
		t.Fatalf("called %q and %q", a, b)
	}
	if n := ComputerName(nil, 4); n != "Computer 4" {
		t.Fatal(n)
	}
	for _, bad := range [][]string{
		nil, {"a"}, {"a", "b", "c", "d", "e"},
		{strings.Repeat("x", MaxComputerName+1), "", "", ""},
		{"a\nb", "", "", ""}, {"a\u202eb", "", "", ""}, {"\xff", "", "", ""},
		{"Same", "same", "", ""}, {"Computer 2", "", "", ""},
	} {
		if SetSwitchNames(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := SetSwitchNames([]string{strings.Repeat("é", MaxComputerName), "", "", ""}); err != nil {
		t.Error(err)
	}
	for _, broken := range []string{"{", `["a"]`, `["a\nb","","",""]`} {
		os.WriteFile(switchNamesFile, []byte(broken), 0o600)
		if got := SwitchNames(); !slices.Equal(got, none) {
			t.Errorf("file %q gave %q", broken, got)
		}
	}
}
