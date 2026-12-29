// SPDX-License-Identifier: GPL-2.0-only

package flash

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
)

// The bootloader's image header: 1 KiB of little-endian words.
const (
	headerSize  = 1024
	headerMagic = 0x55543322
	headerFlags = 0x0054fafe // as in GL.iNet's images
	headerType  = 0x02000800
	// BootMax is the size of the kernel and recovery partitions.
	BootMax = 12 << 20
)

// BootImage puts the bootloader's header in front of a kernel (a zImage with
// its device tree appended).
func BootImage(kernel []byte) ([]byte, error) {
	if len(kernel) < 0x40 || string(kernel[0x24:0x28]) != "\x18\x28\x6f\x01" {
		return nil, errors.New("not a kernel image")
	}
	b := make([]byte, headerSize, headerSize+len(kernel)+3)
	b = append(b, kernel...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	if len(b) > BootMax {
		return nil, fmt.Errorf("the kernel is too big (%d bytes)", len(b))
	}
	put := binary.LittleEndian.PutUint32
	put(b[4:], headerMagic)
	put(b[8:], headerFlags)
	put(b[12:], uint32(len(b)-headerSize))
	put(b[20:], sum(b[headerSize:]))
	put(b[44:], headerType)
	put(b, sum(b[8:headerSize]))
	return b, nil
}

// ReadBootImage reads an image with its header and checks both sums.
func ReadBootImage(r io.Reader) ([]byte, error) {
	b := make([]byte, headerSize, 4<<20)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	le := binary.LittleEndian
	n := le.Uint32(b[12:])
	if le.Uint32(b[4:]) != headerMagic || n == 0 || n > BootMax-headerSize || le.Uint32(b) != sum(b[8:]) {
		return nil, errors.New("no boot image")
	}
	b = append(b, make([]byte, n)...)
	if _, err := io.ReadFull(r, b[headerSize:]); err != nil {
		return nil, err
	}
	if le.Uint32(b[20:]) != sum(b[headerSize:]) {
		return nil, errors.New("damaged boot image")
	}
	return b, nil
}

// sum adds up the whole words; the bootloader leaves out the rest too.
func sum(b []byte) uint32 {
	var s uint32
	for ; len(b) >= 4; b = b[4:] {
		s += binary.LittleEndian.Uint32(b)
	}
	return s
}

// An installation leaves the update bundle in a partition behind this header:
// magic, size (8 bytes), SHA-256 of the bundle, SHA-256 of all that.
const (
	pendingMagic = "SKVMINS1"
	pendingSize  = 4096
)

// PendingHeader announces a bundle of this size and SHA-256.
func PendingHeader(size int64, digest [32]byte) []byte {
	b := make([]byte, pendingSize)
	copy(b, pendingMagic)
	binary.LittleEndian.PutUint64(b[8:], uint64(size))
	copy(b[16:], digest[:])
	h := sha256.Sum256(b[:48])
	copy(b[48:], h[:])
	return b
}

// Pending reads the header. ok is false if there is no bundle, which is
// the normal case. What r reads next is the bundle.
func Pending(r io.Reader) (size int64, digest [32]byte, ok bool, err error) {
	b := make([]byte, pendingSize)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, digest, false, err
	}
	h := sha256.Sum256(b[:48])
	if string(b[:8]) != pendingMagic || !bytes.Equal(h[:], b[48:80]) {
		return 0, digest, false, nil
	}
	copy(digest[:], b[16:])
	return int64(binary.LittleEndian.Uint64(b[8:])), digest, true, nil
}

// SetBootable changes the setting that names the partition to start
// ("normal" or "recovery") in the bootloader's settings area: a CRC-32, then
// NAME=value strings, a zero byte after each, ended by an empty one.
// Everything else stays, except the vendor's mark of an unfinished update,
// which makes its firmware go back to recovery. changed is false if nothing
// has to be written.
func SetBootable(env []byte, value string) (out []byte, changed bool, err error) {
	if len(env) < 8 || crc32.ChecksumIEEE(env[4:]) != binary.LittleEndian.Uint32(env) {
		return nil, false, errors.New("bootloader settings: wrong checksum")
	}
	end := bytes.Index(env[4:], []byte{0, 0})
	if end < 0 {
		return nil, false, errors.New("bootloader settings: no end")
	}
	found := false
	var keep []string
	for _, v := range strings.Split(string(env[4:4+end]), "\x00") {
		if strings.HasPrefix(v, "bootable=") {
			found, v = true, "bootable="+value
		}
		if !strings.HasPrefix(v, "upgrade_available=") {
			keep = append(keep, v)
		}
	}
	if !found {
		return nil, false, errors.New("bootloader settings: no \"bootable\"")
	}
	s := strings.Join(keep, "\x00")
	if len(s)+2 > len(env)-4 {
		return nil, false, errors.New("bootloader settings: no room")
	}
	out = make([]byte, len(env))
	copy(out[4:], s)
	binary.LittleEndian.PutUint32(out, crc32.ChecksumIEEE(out[4:]))
	return out, !bytes.Equal(out[4:4+len(s)+2], env[4:4+len(s)+2]), nil
}
