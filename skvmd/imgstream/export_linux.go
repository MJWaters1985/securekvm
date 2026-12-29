// SPDX-License-Identifier: GPL-2.0-only

package imgstream

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Device is the block device used for the stream; there is only one.
const Device = "/dev/nbd0"

const (
	nbdSetSock       = 0xab00
	nbdSetBlockSize  = 0xab01
	nbdDoIt          = 0xab03
	nbdClearSock     = 0xab04
	nbdSetSizeBlocks = 0xab07
	nbdDisconnectIO  = 0xab08
	nbdSetTimeout    = 0xab09
	nbdSetFlags      = 0xab0a

	flagHasFlags = 1
	flagReadOnly = 2

	// The kernel's own limit for an answer, in seconds. It is only a
	// backstop: the web service answers (with an error) after Grace.
	kernelTimeout = 60
)

// Supported reports whether this device can stream an image.
func Supported() bool {
	st, err := os.Stat(Device)
	return err == nil && st.Mode()&os.ModeDevice != 0
}

// Export is the root helper's side: a read-only block device whose reads go
// to the program at the other end of a socket.
type Export struct {
	dev  *os.File
	size int64 // whole blocks
}

// BlockSize is the sector size the managed computer sees. Disk images are
// laid out for 512 bytes, CDs for 2048.
func BlockSize(cdrom bool) int64 {
	if cdrom {
		return 2048
	}
	return 512
}

// NewExport sets up Device for an image of size bytes behind sock, a stream
// socket. Run must be called next.
func NewExport(sock *os.File, size int64, cdrom bool) (*Export, error) {
	if size < MinSize || size > MaxSize {
		return nil, errors.New("bad image size")
	}
	dev, err := os.OpenFile(Device, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	bs := BlockSize(cdrom)
	e := &Export{dev: dev, size: size / bs * bs}
	for _, c := range []struct {
		req uint
		arg int
	}{
		{nbdClearSock, 0},
		{nbdSetBlockSize, int(bs)},
		{nbdSetSizeBlocks, int(size / bs)},
		{nbdSetTimeout, kernelTimeout},
		{nbdSetFlags, flagHasFlags | flagReadOnly},
		{nbdSetSock, int(sock.Fd())},
	} {
		if err := unix.IoctlSetInt(int(dev.Fd()), c.req, c.arg); err != nil {
			_ = unix.IoctlSetInt(int(dev.Fd()), nbdClearSock, 0)
			dev.Close()
			return nil, fmt.Errorf("nbd ioctl %#x: %w", c.req, err)
		}
	}
	return e, nil
}

// Run serves the device until Stop, or until the socket closes.
func (e *Export) Run() error {
	return unix.IoctlSetInt(int(e.dev.Fd()), nbdDoIt, 0)
}

// Ready waits until the device has its size. The kernel sets it only once Run
// has started; the USB drive refuses a device that is still empty.
func (e *Export) Ready() error {
	return waitSize(e.size, 3*time.Second, func() (int64, error) {
		var n uint64
		_, _, errno := unix.Syscall(unix.SYS_IOCTL, e.dev.Fd(), unix.BLKGETSIZE64, uintptr(unsafe.Pointer(&n)))
		if errno != 0 {
			return 0, errno
		}
		return int64(n), nil
	})
}

func waitSize(want int64, limit time.Duration, size func() (int64, error)) error {
	for end := time.Now().Add(limit); ; time.Sleep(2 * time.Millisecond) {
		n, err := size()
		if err != nil {
			return fmt.Errorf("size of %s: %w", Device, err)
		}
		if n == want {
			return nil
		}
		if time.Now().After(end) {
			return fmt.Errorf("%s has %d bytes instead of %d", Device, n, want)
		}
	}
}

// Stop makes Run return.
func (e *Export) Stop() { _ = unix.IoctlSetInt(int(e.dev.Fd()), nbdDisconnectIO, 0) }

// Close releases the device, after Run has returned and nothing uses it.
func (e *Export) Close() {
	_ = unix.IoctlSetInt(int(e.dev.Fd()), nbdClearSock, 0)
	e.dev.Close()
}
