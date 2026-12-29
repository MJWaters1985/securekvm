// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const ubiDetach = 0x40046f41 // UBI_IOCDET

// releaseMedia makes the vendor's firmware let go of the media partition. Up
// to version 1.8 a file system is right on it. Since 1.10 there is UBI on it,
// a file system in that, and in a file of that the one the user sees.
func releaseMedia() error {
	for _, dir := range []string{"/userdata/media", "/media"} {
		if err := unmount(dir); err != nil {
			return fmt.Errorf("the media partition is still in use: %w", err)
		}
	}
	dev, err := mtdNumber(partMedia)
	if err != nil {
		return err
	}
	n, err := ubiOn(dev)
	if err != nil || n < 0 {
		return err
	}
	f, err := os.OpenFile("/dev/ubi_ctrl", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	id := int32(n)
	for i := 0; ; i++ {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ubiDetach, uintptr(unsafe.Pointer(&id)))
		if e == 0 {
			break
		}
		if e != syscall.EBUSY || i == 10 {
			return fmt.Errorf("the media partition is still in use: detaching ubi%d: %w", n, e)
		}
		time.Sleep(time.Second)
	}
	if n, err := ubiOn(dev); err != nil || n >= 0 {
		return errors.Join(err, errors.New("the media partition is still in use"))
	}
	return nil
}

// unmount removes everything that is mounted at dir.
func unmount(dir string) error {
	for i := 0; ; i++ {
		b, err := os.ReadFile("/proc/mounts")
		if err != nil {
			return err
		}
		if !strings.Contains(string(b), " "+dir+" ") {
			return nil
		}
		if err := syscall.Unmount(dir, 0); err != nil {
			if i >= 10 {
				return fmt.Errorf("unmounting %s: %w", dir, err)
			}
			time.Sleep(time.Second)
		}
	}
}

// mtdNumber finds a partition's number in /proc/mtd.
func mtdNumber(name string) (int, error) {
	b, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return 0, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		dev, rest, _ := strings.Cut(l, ":")
		if strings.HasSuffix(rest, ` "`+name+`"`) {
			return strconv.Atoi(strings.TrimPrefix(dev, "mtd"))
		}
	}
	return 0, fmt.Errorf("no flash partition %q", name)
}

// ubiOn returns the number of the UBI device on a flash partition, or -1.
func ubiOn(mtd int) (int, error) {
	l, err := filepath.Glob("/sys/class/ubi/ubi*/mtd_num")
	if err != nil {
		return 0, err
	}
	for _, p := range l {
		b, err := os.ReadFile(p)
		if err != nil {
			return 0, err
		}
		if strings.TrimSpace(string(b)) == strconv.Itoa(mtd) {
			return strconv.Atoi(strings.TrimPrefix(filepath.Base(filepath.Dir(p)), "ubi"))
		}
	}
	return -1, nil
}
