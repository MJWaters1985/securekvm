// SPDX-License-Identifier: GPL-2.0-only

// Package flash reads and writes raw flash partitions (Linux MTD) on the
// GL-RMQ1: the boot images, the bootloader's settings, and the bundle that an
// installation leaves for the start program. Blocks marked bad are passed
// over, as the bootloader does.
package flash

import (
	"bytes"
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

const (
	memErase       = 0x40084d02 // MEMERASE
	memGetBadBlock = 0x40084d0b // MEMGETBADBLOCK
	memSetBadBlock = 0x40084d0c // MEMSETBADBLOCK
)

// Part is an open flash partition.
type Part struct {
	Name              string
	Size, Block, Page int64
	f                 *os.File
	// MarkBad has WriteHeadLast mark a block bad that failed twice, so that
	// the next attempt passes over it.
	MarkBad bool
	failed  map[int64]int
}

// Open opens the partition with this name.
func Open(name string, write bool) (*Part, error) {
	b, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return nil, err
	}
	dev, size, block, err := find(string(b), name)
	if err != nil {
		return nil, err
	}
	s, err := os.ReadFile("/sys/class/mtd/" + dev + "/writesize")
	if err != nil {
		return nil, err
	}
	page, err := strconv.ParseInt(strings.TrimSpace(string(s)), 10, 64)
	if err != nil || page <= 0 || block%page != 0 {
		return nil, fmt.Errorf("%s: page size %q", name, s)
	}
	mode := os.O_RDONLY
	if write {
		mode = os.O_RDWR
	}
	f, err := os.OpenFile(filepath.Join("/dev", dev), mode, 0)
	if err != nil {
		return nil, err
	}
	return &Part{Name: name, Size: size, Block: block, Page: page, f: f}, nil
}

// find looks up a partition in /proc/mtd. The name must be there once.
func find(table, name string) (dev string, size, block int64, err error) {
	for _, l := range strings.Split(table, "\n") {
		f := strings.SplitN(l, " ", 4)
		if len(f) != 4 || f[3] != `"`+name+`"` {
			continue
		}
		if dev != "" {
			return "", 0, 0, fmt.Errorf("two flash partitions %q", name)
		}
		dev = strings.TrimSuffix(f[0], ":")
		var e1, e2 error
		size, e1 = strconv.ParseInt(f[1], 16, 64)
		block, e2 = strconv.ParseInt(f[2], 16, 64)
		if e1 != nil || e2 != nil || size <= 0 || block <= 0 || size%block != 0 {
			return "", 0, 0, fmt.Errorf("flash partition %q: %q", name, l)
		}
	}
	if dev == "" {
		return "", 0, 0, fmt.Errorf("no flash partition %q", name)
	}
	return dev, size, block, nil
}

func (p *Part) Close() error { return p.f.Close() }

func (p *Part) bad(off int64) (bool, error) {
	r, _, e := syscall.Syscall(syscall.SYS_IOCTL, p.f.Fd(), memGetBadBlock, uintptr(unsafe.Pointer(&off)))
	if e != 0 && e != syscall.EOPNOTSUPP {
		return false, fmt.Errorf("%s: block at %#x: %w", p.Name, off, e)
	}
	return e == 0 && r != 0, nil
}

func (p *Part) erase(off int64) error {
	e := [2]uint32{uint32(off), uint32(p.Block)} // struct erase_info_user
	if _, _, n := syscall.Syscall(syscall.SYS_IOCTL, p.f.Fd(), memErase, uintptr(unsafe.Pointer(&e))); n != 0 {
		return fmt.Errorf("%s: erasing %#x: %w", p.Name, off, n)
	}
	return nil
}

// Erase erases every good block. step is called after each.
func (p *Part) Erase(step func()) error {
	for off := int64(0); off < p.Size; off += p.Block {
		bad, err := p.bad(off)
		if err != nil {
			return err
		}
		if !bad {
			if err := p.erase(off); err != nil {
				return err
			}
		}
		step()
	}
	return nil
}

// Write replaces the start of the partition with size bytes from r. Blocks
// after them keep their contents. step is called after each block.
func (p *Part) Write(r io.Reader, size int64, step func()) error {
	buf := make([]byte, p.Block)
	off := int64(0)
	for size > 0 {
		if off >= p.Size {
			return fmt.Errorf("%s: no room", p.Name)
		}
		bad, err := p.bad(off)
		if err != nil {
			return err
		}
		if bad {
			off += p.Block
			continue
		}
		n := min(size, p.Block)
		if _, err := io.ReadFull(r, buf[:n]); err != nil {
			return err
		}
		pages := (n + p.Page - 1) / p.Page * p.Page
		for i := n; i < pages; i++ {
			buf[i] = 0xff
		}
		if err := p.erase(off); err != nil {
			return err
		}
		if _, err := p.f.WriteAt(buf[:pages], off); err != nil {
			return fmt.Errorf("%s: writing %#x: %w", p.Name, off, err)
		}
		size -= n
		off += p.Block
		step()
	}
	return nil
}

// Reader reads the partition from its start, without the bad blocks.
func (p *Part) Reader() io.Reader { return &reader{p: p} }

type reader struct {
	p   *Part
	off int64
	buf []byte
}

func (r *reader) Read(b []byte) (int, error) {
	for len(r.buf) == 0 {
		if r.off >= r.p.Size {
			return 0, io.EOF
		}
		at := r.off
		r.off += r.p.Block
		bad, err := r.p.bad(at)
		if err != nil {
			return 0, err
		}
		if bad {
			continue
		}
		buf := make([]byte, r.p.Block)
		if _, err := r.p.f.ReadAt(buf, at); err != nil {
			return 0, fmt.Errorf("%s: reading %#x: %w", r.p.Name, at, err)
		}
		r.buf = buf
	}
	n := copy(b, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

// maxMarked: more failures than this are not the flash wearing out.
const maxMarked = 3

// failure notes that erasing or writing the block at off failed.
func (p *Part) failure(off int64, err error) error {
	if !p.MarkBad {
		return err
	}
	if p.failed == nil {
		p.failed = map[int64]int{}
	}
	p.failed[off]++
	marked := 0
	for _, n := range p.failed {
		if n >= 2 {
			marked++
		}
	}
	if p.failed[off] != 2 || marked > maxMarked {
		return err
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, p.f.Fd(), memSetBadBlock, uintptr(unsafe.Pointer(&off))); e != 0 {
		return fmt.Errorf("%w (marking it bad: %v)", err, e)
	}
	return fmt.Errorf("%w (marked bad)", err)
}

// WriteHeadLast writes data to the start of the partition with its first
// block last, and reads it back: cut short, it leaves no valid header.
func (p *Part) WriteHeadLast(data []byte, step func()) error {
	var at []int64 // the good blocks to write
	for off := int64(0); int64(len(at))*p.Block < int64(len(data)); off += p.Block {
		if off >= p.Size {
			return fmt.Errorf("%s: no room", p.Name)
		}
		bad, err := p.bad(off)
		if err != nil {
			return err
		}
		if !bad {
			at = append(at, off)
		}
	}
	if len(at) == 0 {
		return nil
	}
	if err := p.erase(at[0]); err != nil {
		return p.failure(at[0], err)
	}
	for i := len(at) - 1; i >= 0; i-- {
		d := data[int64(i)*p.Block : min(int64(i+1)*p.Block, int64(len(data)))]
		pages := (int64(len(d)) + p.Page - 1) / p.Page * p.Page
		buf := append(make([]byte, 0, pages), d...)
		for int64(len(buf)) < pages {
			buf = append(buf, 0xff)
		}
		if i > 0 {
			if err := p.erase(at[i]); err != nil {
				return p.failure(at[i], err)
			}
		}
		if _, err := p.f.WriteAt(buf, at[i]); err != nil {
			return p.failure(at[i], fmt.Errorf("%s: writing %#x: %w", p.Name, at[i], err))
		}
		step()
	}
	got := make([]byte, len(data))
	if _, err := io.ReadFull(p.Reader(), got); err != nil {
		return err
	}
	if !bytes.Equal(got, data) {
		return errors.New(p.Name + " reads back differently")
	}
	return nil
}

// WriteChecked writes data and reads it back.
func (p *Part) WriteChecked(data []byte, step func()) error {
	if err := p.Write(bytes.NewReader(data), int64(len(data)), step); err != nil {
		return err
	}
	got := make([]byte, len(data))
	if _, err := io.ReadFull(p.Reader(), got); err != nil {
		return err
	}
	if !bytes.Equal(got, data) {
		return errors.New(p.Name + " reads back differently")
	}
	return nil
}
