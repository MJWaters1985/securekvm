// SPDX-License-Identifier: GPL-2.0-only

package button

import "testing"

func TestParseSpec(t *testing.T) {
	if s, err := ParseSpec("gpio5:28"); err != nil || s.Chip != "gpio5" || s.Line != 28 {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"", "gpio5", ":28", "gpio5:x"} {
		if _, err := ParseSpec(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
