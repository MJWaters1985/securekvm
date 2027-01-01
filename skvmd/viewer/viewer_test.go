// SPDX-License-Identifier: GPL-2.0-only

package viewer

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var quiet = log.New(io.Discard, "", 0)

func change(t *testing.T, s string) Change {
	t.Helper()
	var c Change
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUpdateIsKept(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir, quiet)
	if !reflect.DeepEqual(s.Get(), Default()) {
		t.Fatalf("not the defaults: %+v", s.Get())
	}
	got, err := s.Update(change(t, `{"layout":"uk"}`))
	if err != nil || !reflect.DeepEqual(got, []string{"layout"}) {
		t.Fatalf("changed %q, err %v", got, err)
	}
	if _, err := s.Update(change(t, `{"shortcuts":[{"name":"Task view","keys":[227,43]}],"quality":"low","keep_awake":[false,true,false,false]}`)); err != nil {
		t.Fatal(err)
	}
	if s.KeepAwake(1) || !s.KeepAwake(2) || s.KeepAwake(0) || s.KeepAwake(5) {
		t.Fatal("KeepAwake")
	}
	want := Config{Layout: "uk", Quality: "low",
		Shortcuts: []Shortcut{{"Task view", []int{0xe3, 0x2b}}},
		KeepAwake: []bool{false, true, false, false}, Relative: make([]bool, Ports), WakeMACs: make([]string, Ports)}
	if !reflect.DeepEqual(s.Get(), want) {
		t.Fatalf("got %+v", s.Get())
	}
	if again := Open(dir, quiet).Get(); !reflect.DeepEqual(again, want) {
		t.Fatalf("after a restart: %+v", again)
	}
	// The same values again change nothing.
	if got, err := s.Update(change(t, `{"quality":"low","layout":"uk"}`)); err != nil || len(got) != 0 {
		t.Fatalf("changed %q, err %v", got, err)
	}
	// Only the settings file is left in the directory, readable by its owner only.
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "viewer.json" {
		t.Fatalf("files: %v", ents)
	}
	if st, _ := os.Stat(filepath.Join(dir, "viewer.json")); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestUpdateRejects(t *testing.T) {
	s := Open(t.TempDir(), quiet)
	many := `{"shortcuts":[` + strings.TrimSuffix(strings.Repeat(`{"name":"x","keys":[4]},`, MaxShortcuts+1), ",") + `]}`
	for _, c := range []string{
		`{"shortcuts":[{"name":" ","keys":[4]}]}`,
		`{"shortcuts":[{"name":"x","keys":[]}]}`,
		`{"shortcuts":[{"name":"` + strings.Repeat("ä", MaxName+1) + `","keys":[4]}]}`,
		`{"shortcuts":[{"name":"a\u202eb","keys":[4]}]}`,
		`{"shortcuts":[{"name":"x","keys":[260]}]}`,
		`{"shortcuts":[{"name":"x","keys":[-1]}]}`,
		`{"shortcuts":[{"name":"x","keys":[102]}]}`,
		`{"shortcuts":[{"name":"x","keys":[4]},{"name":"x","keys":[5]}]}`,
		many,
		`{"keep_awake":[true]}`, `{"keep_awake":[]}`,
		`{"relative_mouse":[true]}`, `{"relative_mouse":[]}`,
		`{"wake_macs":["02:00:5e:10:20:30"]}`, `{"wake_macs":["ff:ff:ff:ff:ff:ff","","",""]}`, `{"wake_macs":["x","","",""]}`,
		`{"layout":"xx"}`, `{"layout":""}`, `{"quality":"ultra"}`,
		`{"layout":"uk","quality":"ultra"}`, // one bad part: nothing is saved
	} {
		if got, err := s.Update(change(t, c)); err == nil {
			t.Errorf("accepted %.80s (%q)", c, got)
		}
	}
	if !reflect.DeepEqual(s.Get(), Default()) {
		t.Fatalf("a refused change was kept: %+v", s.Get())
	}
	if _, err := s.Update(change(t, `{"shortcuts":[{"name":"`+strings.Repeat("ä", MaxName)+`","keys":[4]}]}`)); err != nil {
		t.Fatalf("longest name: %v", err)
	}
}

func TestDamagedFile(t *testing.T) {
	for _, body := range []string{"", "{", `{"layout":"xx"}`, `[]`,
		`{"shortcuts":[{"name":"x","keys":[999]}]}`, strings.Repeat(" ", maxFile+1)} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "viewer.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		s := Open(dir, log.New(&out, "", 0))
		if !reflect.DeepEqual(s.Get(), Default()) {
			t.Errorf("%.40q: %+v", body, s.Get())
		}
		if out.Len() == 0 {
			t.Errorf("%.40q: nothing logged", body)
		}
		if _, err := s.Update(change(t, `{"layout":"uk"}`)); err != nil {
			t.Errorf("%.40q: can't save afterwards: %v", body, err)
		}
	}
	// Null lists come out as empty ones, which the page can loop over.
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "viewer.json"), []byte(`{"shortcuts":null}`), 0o600)
	if b, _ := json.Marshal(Open(dir, quiet).Get()); bytes.Contains(b, []byte("null")) {
		t.Fatalf("%s", b)
	}
}

func TestSaveError(t *testing.T) {
	s := Open(filepath.Join(t.TempDir(), "missing"), quiet)
	_, err := s.Update(change(t, `{"layout":"uk"}`))
	var se *SaveError
	if !errors.As(err, &se) || s.Get().Layout != "us" {
		t.Fatalf("err %v, layout %q", err, s.Get().Layout)
	}
}

func TestQuality(t *testing.T) {
	const base = 6_000_000
	want := map[string]float64{"low": 1.5, "medium": 3, "high": 6, "best": 10}
	s := Open(t.TempDir(), quiet)
	if s.Bitrate(base) != base {
		t.Fatalf("default bitrate %d", s.Bitrate(base))
	}
	for _, q := range Qualities(base) {
		if q.Mbps != want[q.ID] {
			t.Errorf("%s: %v Mbit/s, want %v", q.ID, q.Mbps, want[q.ID])
		}
		id := q.ID
		if _, err := s.Update(Change{Quality: &id}); err != nil {
			t.Fatal(err)
		}
		if got := float64(s.Bitrate(base)) / 1e6; got < q.Mbps-0.05 || got > q.Mbps+0.05 {
			t.Errorf("%s: %v Mbit/s", q.ID, got)
		}
	}
}

// A file from before keep_awake and the settings after it were added keeps its settings.
func TestOlderFile(t *testing.T) {
	dir := t.TempDir()
	old := `{"port_names":["NAS","","",""],"shortcuts":[],"layout":"uk","quality":"best"}`
	if err := os.WriteFile(filepath.Join(dir, "viewer.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Layout, want.Quality = "uk", "best"
	s := Open(dir, quiet)
	if got := s.Get(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	// Its names are handed over once, and stay in the file.
	names := []string{"NAS", "", "", ""}
	if got := s.OldNames(); !reflect.DeepEqual(got, names) {
		t.Fatalf("names %q", got)
	}
	if err := s.NamesMoved(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(change(t, `{"layout":"us"}`)); err != nil {
		t.Fatal(err)
	}
	if got := Open(dir, quiet).OldNames(); got != nil {
		t.Errorf("handed over again: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "viewer.json")); !bytes.Contains(b, []byte(`"NAS"`)) {
		t.Errorf("gone from the file: %s", b)
	}
}

func TestRelative(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir, quiet)
	if s.AnyRelative() || s.Relative(1) {
		t.Fatal("on by default")
	}
	got, err := s.Update(change(t, `{"relative_mouse":[false,true,false,false]}`))
	if err != nil || !reflect.DeepEqual(got, []string{"relative mouse"}) {
		t.Fatalf("%q, %v", got, err)
	}
	s = Open(dir, quiet)
	if !s.AnyRelative() || s.Relative(1) || !s.Relative(2) || s.Relative(0) || s.Relative(5) {
		t.Fatalf("%+v", s.Get())
	}
}

func TestWakeMAC(t *testing.T) {
	dir := t.TempDir()
	got, err := Open(dir, quiet).Update(change(t, `{"wake_macs":[""," 02-00-5E-10-20-30","",""]}`))
	if err != nil || !reflect.DeepEqual(got, []string{"wake-on-lan"}) {
		t.Fatalf("%q, %v", got, err)
	}
	s := Open(dir, quiet)
	for port, want := range map[int]string{0: "", 1: "", 2: "02:00:5e:10:20:30", 5: ""} {
		if m := s.WakeMAC(port); m != want {
			t.Errorf("port %d: %q", port, m)
		}
	}
}
