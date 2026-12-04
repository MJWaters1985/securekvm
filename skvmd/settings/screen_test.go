// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"path/filepath"
	"testing"
	"time"
)

func TestScreenConfig(t *testing.T) {
	screenFile = filepath.Join(t.TempDir(), "screen.json")
	if c := Screen(); c.TimeFormat != "24h" || c.Brightness != 80 || c.Dim == nil {
		t.Fatalf("default %+v", c)
	}
	c := ScreenConfig{TimeFormat: "12h", DateFormat: "iso", Brightness: 60,
		Dim: []DimPeriod{{"22:00", "07:00", 5}, {"12:00", "13:30", 0}}}
	if err := SetScreen(c); err != nil {
		t.Fatal(err)
	}
	got := Screen()
	if got.TimeFormat != "12h" || got.DateFormat != "iso" || len(got.Dim) != 2 {
		t.Fatalf("read back %+v", got)
	}
	loc := time.FixedZone("X", 0)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 4, h, m, 9, 0, loc) }
	for _, tc := range []struct {
		h, m, want int
	}{{21, 59, 60}, {22, 0, 5}, {23, 30, 5}, {0, 0, 5}, {6, 59, 5}, {7, 0, 60}, {12, 0, 0}, {13, 29, 0}, {13, 30, 60}} {
		if l := got.LevelAt(at(tc.h, tc.m)); l != tc.want {
			t.Errorf("%02d:%02d: level %d, want %d", tc.h, tc.m, l, tc.want)
		}
	}
	clock, date := got.Texts(at(14, 5))
	if clock != "2:05 PM" || date != "2026-12-04" {
		t.Errorf("texts %q %q", clock, date)
	}
	// Every choice's example is what it formats.
	for _, f := range TimeFormats {
		if s, _ := (ScreenConfig{TimeFormat: f.ID, DateFormat: "none"}).Texts(at(14, 5)); s != f.Example {
			t.Errorf("time %s: %q, example %q", f.ID, s, f.Example)
		}
	}
	for _, f := range DateFormats {
		_, s := (ScreenConfig{TimeFormat: "24h", DateFormat: f.ID}).Texts(at(14, 5))
		if f.ID == "none" {
			if s != "" {
				t.Errorf("none: %q", s)
			}
		} else if s != f.Example {
			t.Errorf("date %s: %q, example %q", f.ID, s, f.Example)
		}
	}
	bad := []ScreenConfig{
		{TimeFormat: "x", DateFormat: "iso", Brightness: 50},
		{TimeFormat: "24h", DateFormat: "x", Brightness: 50},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 101},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 50, Dim: []DimPeriod{{"24:00", "07:00", 5}}},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 50, Dim: []DimPeriod{{"7:00", "08:00", 5}}},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 50, Dim: []DimPeriod{{"07:00", "07:00", 5}}},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 50, Dim: []DimPeriod{{"07:00", "08:00", -1}}},
		{TimeFormat: "24h", DateFormat: "iso", Brightness: 50, Dim: make([]DimPeriod, MaxDimPeriods+1)},
	}
	for _, b := range bad {
		if err := SetScreen(b); err == nil {
			t.Errorf("accepted %+v", b)
		}
	}
	if Screen().TimeFormat != "12h" {
		t.Fatal("changed by a refused setting")
	}
}
