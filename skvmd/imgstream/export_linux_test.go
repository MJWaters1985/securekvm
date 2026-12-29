// SPDX-License-Identifier: GPL-2.0-only

package imgstream

import (
	"errors"
	"testing"
	"time"
)

func TestWaitSize(t *testing.T) {
	n := 0
	late := func() (int64, error) { // empty at first, as before NBD_DO_IT
		if n++; n < 4 {
			return 0, nil
		}
		return 4096, nil
	}
	if err := waitSize(4096, time.Second, late); err != nil || n != 4 {
		t.Errorf("size that comes late: %v after %d looks", err, n)
	}
	if err := waitSize(4096, 10*time.Millisecond, func() (int64, error) { return 0, nil }); err == nil {
		t.Error("a device that stays empty was accepted")
	}
	bad := errors.New("gone")
	if err := waitSize(4096, time.Second, func() (int64, error) { return 0, bad }); !errors.Is(err, bad) {
		t.Errorf("error lost: %v", err)
	}
}
