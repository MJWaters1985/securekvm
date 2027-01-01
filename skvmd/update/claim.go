// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Claim takes the update lock before a restart from the web page. It refuses
// while an update is being written, or is being tested or copied (the state
// file in dir). Until release is called, no update can start. The caller has
// to keep release: the lock goes when nothing refers to it any more.
func Claim(lock, dir string) (release func(), err error) {
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("an update is being installed, or a restart has started already")
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !errors.Is(err, os.ErrNotExist) {
		f.Close()
		return nil, errors.New("an update is in progress; the device restarts by itself when it is done")
	}
	return func() { f.Close() }, nil
}
