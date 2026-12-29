// SPDX-License-Identifier: GPL-2.0-only

package slots

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Volume names. The two state copies are the first two blocks of StateVolume.
const (
	StateVolume = "skvm_state"
	slotVolume  = "skvm_" // + a or b
)

const (
	ubiAttach    = 0x40186f40 // UBI_IOCATT
	ubiLEBChange = 0x40044f02 // UBI_IOCEBCH: replaces a block's contents, all or nothing
)

func ioctl(f *os.File, req uintptr, p unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(p)); e != 0 {
		return e
	}
	return nil
}

// Attach attaches the flash partition with this name, if it isn't already.
func Attach(partition string, vidOffset int32) error {
	b, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		num, rest, ok := strings.Cut(strings.TrimPrefix(l, "mtd"), ":")
		if !ok || !strings.HasSuffix(rest, `"`+partition+`"`) {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil {
			return err
		}
		used, _ := filepath.Glob("/sys/class/ubi/ubi*/mtd_num")
		for _, u := range used {
			if v, _ := os.ReadFile(u); strings.TrimSpace(string(v)) == num {
				return nil
			}
		}
		f, err := os.OpenFile("/dev/ubi_ctrl", os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		req := struct {
			ubi, mtd, vid int32
			beb           int16
			pad           [10]int8
		}{ubi: -1, mtd: int32(n), vid: vidOffset}
		if err := ioctl(f, ubiAttach, unsafe.Pointer(&req)); err != nil {
			return fmt.Errorf("attaching %s: %w", partition, err)
		}
		return nil
	}
	return fmt.Errorf("no flash partition %q", partition)
}

func volume(name string) (string, error) {
	names, _ := filepath.Glob("/sys/class/ubi/ubi*_*/name")
	for _, n := range names {
		if v, _ := os.ReadFile(n); strings.TrimSpace(string(v)) == name {
			return "/dev/" + filepath.Base(filepath.Dir(n)), nil
		}
	}
	return "", fmt.Errorf("no volume %s", name)
}

// Exist reports whether the attached flash has the slots' volumes.
func Exist() bool {
	_, err := volume(StateVolume)
	return err == nil
}

// OpenSlot opens slot i for reading.
func OpenSlot(i int) (io.ReadCloser, error) {
	dev, err := volume(slotVolume + Name(i))
	if err != nil {
		return nil, err
	}
	return os.Open(dev)
}

func blockSize(dev string) (int64, error) {
	b, err := os.ReadFile("/sys/class/ubi/" + filepath.Base(dev) + "/usable_eb_size")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
}

// Load reads the state. Without a readable copy it returns a fresh state and
// an error that says so.
func Load() (*State, error) {
	dev, err := volume(StateVolume)
	if err != nil {
		return new(State), err
	}
	size, err := blockSize(dev)
	if err != nil {
		return new(State), err
	}
	f, err := os.Open(dev)
	if err != nil {
		return new(State), err
	}
	defer f.Close()
	var c [2]*State
	var errs [2]error
	for i := range c {
		b := make([]byte, maxState)
		if _, errs[i] = f.ReadAt(b, int64(i)*size); errs[i] == nil {
			c[i], errs[i] = Decode(b)
		}
	}
	if s := Newest(c[0], c[1]); s != nil {
		return s, nil
	}
	return new(State), errors.Join(errs[:]...)
}

// Save writes the state over the older copy and reads it back.
func (s *State) Save() error {
	dev, err := volume(StateVolume)
	if err != nil {
		return err
	}
	size, err := blockSize(dev)
	if err != nil {
		return err
	}
	s.Seq++
	b, err := s.Encode()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	at := int32(s.Seq & 1)
	req := struct {
		lnum, bytes int32
		pad         [8]int8
	}{lnum: at, bytes: int32(len(b))}
	if err := ioctl(f, ubiLEBChange, unsafe.Pointer(&req)); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		return fmt.Errorf("state: %w", err)
	}
	r, err := os.Open(dev)
	if err != nil {
		return err
	}
	defer r.Close()
	got := make([]byte, maxState)
	if _, err := r.ReadAt(got, int64(at)*size); err != nil || string(got) != string(b) {
		return fmt.Errorf("state reads back differently (%v)", err)
	}
	return nil
}
