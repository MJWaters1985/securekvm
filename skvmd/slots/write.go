// SPDX-License-Identifier: GPL-2.0-only

package slots

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

const (
	ubiVolumeUpdate = 0x40084f00   // UBI_IOCVOLUP: the volume can't be read until size bytes have followed
	rootVolume      = "skvm_root_" // + a or b
)

// Volumes are slot i's two flash volumes (update.SlotStore).
type Volumes int

func (v Volumes) ClearBoot() error { return writeVolume(slotVolume+Name(int(v)), 0, nil) }
func (v Volumes) WriteRoot(size int64, r io.Reader) error {
	return writeVolume(rootVolume+Name(int(v)), size, r)
}
func (v Volumes) WriteBoot(size int64, r io.Reader) error {
	return writeVolume(slotVolume+Name(int(v)), size, r)
}
func (v Volumes) ReadRoot() (io.ReadCloser, error) { return readVolume(rootVolume + Name(int(v))) }
func (v Volumes) ReadBoot() (io.ReadCloser, error) { return readVolume(slotVolume + Name(int(v))) }

func readVolume(name string) (io.ReadCloser, error) {
	dev, err := volume(name)
	if err != nil {
		return nil, err
	}
	return os.Open(dev)
}

// writeVolume replaces a volume's contents. An interrupted write leaves a
// volume that UBI refuses to read, never a mix of old and new.
func writeVolume(name string, size int64, r io.Reader) error {
	dev, err := volume(name)
	if err != nil {
		return err
	}
	room, err := volumeSize(dev)
	if err != nil {
		return err
	}
	if size < 0 || size > room {
		return fmt.Errorf("%d bytes do not fit in %s (%d bytes)", size, name, room)
	}
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := ioctl(f, ubiVolumeUpdate, unsafe.Pointer(&size)); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if size > 0 {
		if _, err := io.CopyN(onlyWriter{f}, r, size); err != nil {
			return fmt.Errorf("writing %s: %w", name, err)
		}
	}
	return f.Close()
}

// onlyWriter keeps io.Copy from using splice, which UBI volumes don't take.
type onlyWriter struct{ io.Writer }

// volumeSize is reserved_ebs * usable_eb_size.
func volumeSize(dev string) (int64, error) {
	b, err := os.ReadFile("/sys/class/ubi/" + filepath.Base(dev) + "/reserved_ebs")
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return 0, err
	}
	bs, err := blockSize(dev)
	return n * bs, err
}

// Running is the slot of the running system, from its kernel command line
// (skvm.slot=a or b, part of the signed kernel), or -1.
func Running() int {
	b, _ := os.ReadFile("/proc/cmdline")
	return runningIn(string(b))
}

func runningIn(cmdline string) int {
	r := -1
	for _, f := range strings.Fields(cmdline) {
		switch f {
		case "skvm.slot=a":
			r = 0
		case "skvm.slot=b":
			r = 1
		}
	}
	return r
}
