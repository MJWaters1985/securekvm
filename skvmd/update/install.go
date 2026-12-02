// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
)

// Targets says where each image goes: the spare slot's partitions and the
// staged slot-A kernel (see skvm-update).
type Targets struct {
	Rootfs string // slot B's root filesystem partition (backup)
	BootB  string // slot B's kernel partition (recovery)
	BootA  string // file: slot A's kernel, copied to boot after the check
}

// Written is what was written, for skvm-update stage.
type Written struct {
	RootfsSize   int64
	RootfsSHA256 string
}

// Install streams the bundle's images to t. Each is written, synced and
// read back. A failure leaves slot B unusable but slot A untouched, and
// nothing will start slot B until skvm-update stage runs.
func Install(b *Bundle, t Targets) (Written, error) {
	dest := map[string]string{"rootfs.squashfs": t.Rootfs, "boot-b.img": t.BootB, "boot-a.img": t.BootA}
	for {
		f, r, err := b.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Written{}, err
		}
		if err := writeTo(dest[f.Name], r, f); err != nil {
			return Written{}, err
		}
	}
	rf := b.File("rootfs.squashfs")
	return Written{RootfsSize: rf.Size, RootfsSHA256: rf.SHA256}, nil
}

func writeTo(path string, r io.Reader, f File) error {
	st, err := os.Stat(path)
	block := err == nil && st.Mode()&os.ModeDevice != 0
	flags := os.O_WRONLY
	if !block {
		flags |= os.O_CREATE | os.O_TRUNC
	}
	out, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	defer out.Close()
	if block {
		size, err := out.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if f.Size > size {
			return refuse("%s (%d bytes) does not fit in %s (%d bytes)", f.Name, f.Size, path, size)
		}
		if _, err := out.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	if _, err := io.Copy(out, r); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return readBack(path, f)
}

// readBack checks what landed on storage, not the page cache.
func readBack(path string, f File) error {
	_ = os.WriteFile("/proc/sys/vm/drop_caches", []byte("3"), 0) // best effort; absent in tests
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, in, f.Size); err != nil {
		return fmt.Errorf("reading back %s: %w", path, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("%s did not read back correctly from %s", f.Name, path)
	}
	return nil
}
