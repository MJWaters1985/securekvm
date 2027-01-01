// SPDX-License-Identifier: GPL-2.0-only

package wol

import (
	"bytes"
	"context"
	"net"
	"testing"
)

func TestParseMAC(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "  ": "",
		"02:00:5E:10:20:30":   "02:00:5e:10:20:30",
		" 02-00-5e-10-20-30 ": "02:00:5e:10:20:30",
		"02005E102030":        "02:00:5e:10:20:30",
		"0200.5e10.2030":      "02:00:5e:10:20:30",
	} {
		if got, err := ParseMAC(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"02:00:5e:10:20", "02:00:5e:10:20:3g", "02005e1020", "hello",
		"02:00:5e:10:20:30:40:50", // eight bytes: EUI-64
		"ff:ff:ff:ff:ff:ff", "01:00:5e:00:00:01", "00:00:00:00:00:00",
	} {
		if got, err := ParseMAC(in); err == nil {
			t.Errorf("accepted %q as %q", in, got)
		}
	}
}

func TestPacket(t *testing.T) {
	m, _ := net.ParseMAC("02:00:5e:10:20:30")
	b := Packet(m)
	if len(b) != 102 || !bytes.Equal(b[:6], bytes.Repeat([]byte{0xff}, 6)) ||
		!bytes.Equal(b[6:], bytes.Repeat(m, 16)) {
		t.Fatalf("% x", b)
	}
}

func TestSendRefuses(t *testing.T) {
	if err := Send(context.Background(), "lo", ""); err != ErrAddress {
		t.Fatalf("no address: %v", err)
	}
	if err := Send(context.Background(), "nosuchif0", "02:00:5e:10:20:30"); err == nil {
		t.Fatal("sent on an interface that doesn't exist")
	}
}
