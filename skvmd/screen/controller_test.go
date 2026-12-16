// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"testing"
	"time"
)

func TestParseController(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c := parseController("state ok\nrepairs 2\nfirmware 0x13\nlast_repair 100\n"+
		"last_reason the controller stopped reporting\nlast_code 0xb0\n", now, 160*time.Second)
	want := Controller{State: "ok", Firmware: "0x13", Repairs: 2,
		LastRepair: now.Add(-60 * time.Second), LastReason: "the controller stopped reporting",
		LastCode: "0xb0"}
	if c != want {
		t.Fatalf("got %+v\nwant %+v", c, want)
	}
	if c := parseController("state starting\nrepairs 0\n", now, time.Second); c.State != "starting" || c.Repairs != 0 || !c.LastRepair.IsZero() {
		t.Fatalf("starting: %+v", c)
	}
}
