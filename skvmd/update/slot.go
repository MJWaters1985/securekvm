// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

// SlotStore is where a device with two equal firmware slots (GL-RMQ1) keeps
// the slot that isn't running.
type SlotStore interface {
	// ClearBoot empties the slot's kernel area: the slot can't be started
	// until it is written again.
	ClearBoot() error
	// WriteRoot and WriteBoot replace an area's contents with size bytes.
	WriteRoot(size int64, r io.Reader) error
	WriteBoot(size int64, r io.Reader) error
	// ReadRoot and ReadBoot read back from the flash.
	ReadRoot() (io.ReadCloser, error)
	ReadBoot() (io.ReadCloser, error)
}

// Counted is s with progress: step is called with how much of InstallSlot's
// writing and reading back is done, from 0 to 1.
func Counted(s SlotStore, b *Bundle, slot string, step func(done float64)) SlotStore {
	total := 2 * (b.File("rootfs.squashfs").Size + b.File("boot-"+slot+".img").Size)
	return &counted{SlotStore: s, total: max(total, 1), step: step}
}

type counted struct {
	SlotStore
	n, total int64
	step     func(float64)
}

type countedReader struct {
	io.ReadCloser
	c *counted
}

func (r countedReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	r.c.n += int64(n)
	r.c.step(min(1, float64(r.c.n)/float64(r.c.total)))
	return n, err
}

func (c *counted) WriteRoot(size int64, r io.Reader) error {
	return c.SlotStore.WriteRoot(size, countedReader{io.NopCloser(r), c})
}

func (c *counted) WriteBoot(size int64, r io.Reader) error {
	return c.SlotStore.WriteBoot(size, countedReader{io.NopCloser(r), c})
}

func (c *counted) ReadRoot() (io.ReadCloser, error) {
	r, err := c.SlotStore.ReadRoot()
	if err != nil {
		return nil, err
	}
	return countedReader{r, c}, nil
}

func (c *counted) ReadBoot() (io.ReadCloser, error) {
	r, err := c.SlotStore.ReadBoot()
	if err != nil {
		return nil, err
	}
	return countedReader{r, c}, nil
}

// InstallSlot writes the bundle's root filesystem and the kernel for this
// slot ("a" or "b") to s and reads both back. The kernel is written with the
// bundle's manifest and signature, which the start program checks at every
// start (OpenBoot, here with p to check the same). The slot can't be started
// at any point before everything in it is complete.
func InstallSlot(b *Bundle, s SlotStore, slot string, p Policy) error {
	image := "boot-" + slot + ".img"
	kf := b.File(image)
	if kf.Size <= 0 || kf.Size > maxBoot {
		return refuse("the bundle has no usable %s", image)
	}
	if err := s.ClearBoot(); err != nil {
		return err
	}
	var kernel []byte
	for {
		f, r, err := b.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		switch f.Name {
		case "rootfs.squashfs":
			err = s.WriteRoot(f.Size, r)
			if err == nil {
				_, err = io.Copy(io.Discard, r) // to its end, where the hash is checked
			}
		case image:
			kernel, err = io.ReadAll(r)
		default:
			_, err = io.Copy(io.Discard, r)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
	}
	if err := checkRead(s.ReadRoot, b.File("rootfs.squashfs")); err != nil {
		return err
	}
	var t bytes.Buffer
	tw := tar.NewWriter(&t)
	for _, m := range append(b.signed, signedMember{image, kernel}) {
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Mode: 0o644, Size: int64(len(m.data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		if _, err := tw.Write(m.data); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := s.WriteBoot(int64(t.Len()), &t); err != nil {
		return fmt.Errorf("%s: %w", image, err)
	}
	rd, err := s.ReadBoot()
	if err != nil {
		return err
	}
	defer rd.Close()
	got, _, err := OpenBoot(rd, p, image)
	if err != nil {
		return fmt.Errorf("%s did not read back correctly: %w", image, err)
	}
	if got.Digest != b.Digest {
		return fmt.Errorf("%s did not read back correctly", image)
	}
	return nil
}

func checkRead(open func() (io.ReadCloser, error), f File) error {
	r, err := open()
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, r, f.Size); err != nil {
		return fmt.Errorf("reading back %s: %w", f.Name, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("%s did not read back correctly", f.Name)
	}
	return nil
}
