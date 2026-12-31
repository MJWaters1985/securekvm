// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaim(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "lock")
	updates := filepath.Join(dir, "update") // does not exist without an update

	release, err := Claim(lock, updates)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Claim(lock, updates); err == nil {
		t.Error("claimed twice")
	}
	release()

	if err := os.Mkdir(updates, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(updates, "state")
	if err := os.WriteFile(state, []byte("STATE=trial\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Claim(lock, updates); err == nil {
		t.Error("claimed during an update")
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	release, err = Claim(lock, updates) // the refusal gave the lock back
	if err != nil {
		t.Fatal(err)
	}
	release()
}
