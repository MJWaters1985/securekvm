// SPDX-License-Identifier: GPL-2.0-only

package about

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegal(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "texts"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.json"), []byte(`{"components":[
		{"name":"x","version":"1","license":"MIT","source":"","texts":[{"name":"LICENSE","id":"0123456789abcdef"}]}]}`), 0o644)
	os.WriteFile(filepath.Join(dir, "texts", "0123456789abcdef.txt"), []byte("MIT text"), 0o644)
	os.WriteFile(filepath.Join(dir, "texts", "fedcba9876543210.txt"), []byte("not listed"), 0o644)
	os.WriteFile(filepath.Join(dir, "secret"), []byte("no"), 0o644)

	l, err := Load(dir)
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("load: %v %+v", err, l)
	}
	if b, err := l.Text("0123456789abcdef"); err != nil || string(b) != "MIT text" {
		t.Fatalf("text: %q %v", b, err)
	}
	for _, bad := range []string{"fedcba9876543210", "../secret", "secret", "", "0123456789ABCDEF", "0123456789abcdef/../../secret"} {
		if _, err := l.Text(bad); err == nil {
			t.Errorf("%q: served", bad)
		}
	}
}

func TestLoadMissing(t *testing.T) {
	l, err := Load(t.TempDir())
	if err != nil || len(l.Items) != 0 {
		t.Fatalf("%v %+v", err, l)
	}
}
