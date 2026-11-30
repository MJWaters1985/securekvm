// SPDX-License-Identifier: GPL-2.0-only

package settings

import "testing"

func TestParseTracking(t *testing.T) {
	ok := parseTracking("C0A8C001,192.0.2.1,3,1764512383.123,-0.000000373,0.000341926,0.000341926,-12.345,0.001,0.002,0.022,0.001,64.5,Normal\n")
	if !ok.Synced || ok.Source != "192.0.2.1" || ok.Stratum != 3 || ok.Offset > 0 {
		t.Fatalf("%+v", ok)
	}
	no := parseTracking("00000000,0.0.0.0,0,0.0,0.0,0.0,0.0,0.0,0.0,0.0,0.0,0.0,0.0,Not synchronised\n")
	if no.Synced || no.Source != "" {
		t.Fatalf("%+v", no)
	}
}
