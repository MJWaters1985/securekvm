// SPDX-License-Identifier: GPL-2.0-only

package slots

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

const (
	ubiMakeVolume = 0x40986f00 // UBI_IOCMKVOL
	ubiDynamic    = 3
	dataVolume    = "skvm_data"
	// StartVolume holds a new start program until it is in place (replace.go).
	StartVolume = "skvm_start"
)

// layout is every volume, by number. The numbers are part of the system: a
// slot's kernel mounts /dev/ubiblock0_3 or _4 (scripts/kernel-rmq1.sh).
var layout = []struct {
	name string
	size int64 // 0: all that is left
}{
	{StateVolume, 1 << 20},
	{slotVolume + "a", 16 << 20},
	{slotVolume + "b", 16 << 20},
	{rootVolume + "a", 96 << 20},
	{rootVolume + "b", 96 << 20},
	{dataVolume, 0},
	{StartVolume, 13 << 20}, // the boot partition's 12 MB, and the signature
}

// minData is the least room /data gets.
const minData = 16 << 20

// Create makes the volumes on freshly erased, attached flash.
func Create() error {
	const dev = "/sys/class/ubi/ubi0/"
	if have, _ := filepath.Glob("/sys/class/ubi/ubi0_*"); len(have) > 0 {
		return errors.New("the flash already has volumes")
	}
	num := func(name string) (int64, error) {
		b, err := os.ReadFile(dev + name)
		if err != nil {
			return 0, err
		}
		return strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	block, err := num("eraseblock_size")
	if err != nil {
		return err
	}
	avail, err := num("avail_eraseblocks")
	if err != nil {
		return err
	}
	sizes, err := plan(block, avail)
	if err != nil {
		return err
	}
	f, err := os.OpenFile("/dev/ubi0", os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for i, v := range layout {
		// struct ubi_mkvol_req, which is packed
		req := struct {
			id, alignment int32
			bytes         [2]uint32
			kind          int8
			flags         uint8
			nameLen       int16
			pad           [4]int8
			name          [128]byte
		}{id: int32(i), alignment: 1, bytes: [2]uint32{uint32(sizes[i]), uint32(sizes[i] >> 32)}, kind: ubiDynamic, nameLen: int16(len(v.name))}
		copy(req.name[:], v.name)
		if err := ioctl(f, ubiMakeVolume, unsafe.Pointer(&req)); err != nil {
			return fmt.Errorf("making volume %s: %w", v.name, err)
		}
	}
	return nil
}

// plan returns the volumes' sizes in bytes, whole blocks each.
func plan(block, avail int64) ([]int64, error) {
	for _, v := range layout {
		avail -= (v.size + block - 1) / block
	}
	var sizes []int64
	for _, v := range layout {
		n := (v.size + block - 1) / block
		if v.size == 0 {
			n = avail
			if n*block < minData {
				return nil, errors.New("the flash is too small")
			}
		}
		sizes = append(sizes, n*block)
	}
	return sizes, nil
}
