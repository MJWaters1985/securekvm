// SPDX-License-Identifier: GPL-2.0-only

package vmedia

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeGadget struct {
	path  string
	cdrom bool
	calls []string
}

func (g *fakeGadget) Attach(p string, cd bool) error {
	g.path, g.cdrom = p, cd
	g.calls = append(g.calls, "attach")
	return nil
}
func (g *fakeGadget) Detach() error { g.path = ""; g.calls = append(g.calls, "detach"); return nil }

func newStore(t *testing.T, total, free int64) (*Store, *fakeGadget) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".abc"+partSuffix), []byte("stale"), 0o600)
	g := &fakeGadget{}
	s := Open(dir, g)
	s.statfs = func(string) (int64, int64, error) { return total, free, nil }
	return s, g
}

func TestNames(t *testing.T) {
	for _, ok := range []string{"TrueNAS-26.0.0-BETA.1.iso", "debian 13 (netinst).ISO", "fw.img"} {
		if err := ValidName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"../x.iso", ".hidden.iso", "a/b.iso", "x.exe", "x.iso ", "a\nb.iso", "x..iso", ""} {
		if ValidName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if !IsCDROM("A.ISO") || IsCDROM("a.img") {
		t.Fatal("cdrom detection")
	}
}

func TestUploadListAttachDelete(t *testing.T) {
	s, g := newStore(t, 100<<30, 50<<30)
	if _, err := os.Stat(filepath.Join(s.dir, ".abc"+partSuffix)); err == nil {
		t.Fatal("stale partial upload not removed")
	}
	if len(g.calls) != 1 || g.calls[0] != "detach" {
		t.Fatalf("open must detach leftovers: %v", g.calls)
	}
	data := bytes.Repeat([]byte("x"), 4096)
	if err := s.Upload("a.iso", int64(len(data)), bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := s.Upload("A.ISO", 1, strings.NewReader("y")); !errors.Is(err, ErrExists) {
		t.Fatalf("case-insensitive duplicate: %v", err)
	}
	if err := s.Upload("short.img", 100, strings.NewReader("only a few")); err == nil {
		t.Fatal("short upload accepted")
	}
	if err := s.Upload("long.img", 3, strings.NewReader("too long")); err == nil {
		t.Fatal("overlong upload accepted")
	}
	list, _ := s.List()
	if len(list) != 1 || list[0].Name != "a.iso" || list[0].Size != 4096 || !list[0].CDROM {
		t.Fatalf("%+v", list)
	}
	if err := s.Attach("a.iso"); err != nil || !g.cdrom || !strings.HasSuffix(g.path, "a.iso") {
		t.Fatalf("attach: %v %+v", err, g)
	}
	if err := s.Delete("a.iso"); !errors.Is(err, ErrAttached) {
		t.Fatalf("deleted while attached: %v", err)
	}
	if l, _ := s.List(); !l[0].Attached {
		t.Fatal("not shown as attached")
	}
	if err := s.Attach("../etc/passwd"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("path escape: %v", err)
	}
	s.Detach()
	if err := s.Delete("a.iso"); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.List(); len(l) != 0 {
		t.Fatal("not deleted")
	}
	// No partial files left behind by the failed uploads.
	ents, _ := os.ReadDir(s.dir)
	if len(ents) != 0 {
		t.Fatalf("left behind: %v", ents)
	}
}

func TestReserve(t *testing.T) {
	// 27 GiB partition: reserve is 10% = 2.7 GiB.
	s, _ := newStore(t, 27<<30, 5<<30)
	sp, _ := s.Space()
	if sp.Reserve != 27<<30/10 || sp.Available != 5<<30-27<<30/10 {
		t.Fatalf("%+v", sp)
	}
	err := s.Upload("big.iso", sp.Available+1, io.LimitReader(zero{}, sp.Available+1))
	if !errors.Is(err, ErrNoSpace) {
		t.Fatalf("over the reserve: %v", err)
	}
	// Small partition: at least 1 GiB reserve.
	s2, _ := newStore(t, 4<<30, 1<<30)
	if sp, _ := s2.Space(); sp.Reserve != 1<<30 || sp.Available != 0 {
		t.Fatalf("%+v", sp)
	}
}

func TestOneUploadAtATime(t *testing.T) {
	s, _ := newStore(t, 100<<30, 50<<30)
	pr, pw := io.Pipe()
	done := make(chan error)
	go func() { done <- s.Upload("one.img", 4, pr) }()
	pw.Write([]byte("ab")) // first upload is now in progress
	if err := s.Upload("two.img", 1, strings.NewReader("z")); !errors.Is(err, ErrBusy) {
		t.Fatalf("parallel upload: %v", err)
	}
	pw.Write([]byte("cd"))
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type zero struct{}

func (zero) Read(p []byte) (int, error) { return len(p), nil }
