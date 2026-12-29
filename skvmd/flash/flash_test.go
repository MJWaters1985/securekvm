// SPDX-License-Identifier: GPL-2.0-only

package flash

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
	"os"
	"strings"
	"testing"
)

const table = `dev:    size   erasesize  name
mtd4: 00080000 00040000 "env"
mtd9: 00c00000 00040000 "recovery"
mtd10: 19f00000 00040000 "skvm"
mtd11: 00040000 00040000 "two"
mtd12: 00040000 00040000 "two"
`

func TestFind(t *testing.T) {
	dev, size, block, err := find(table, "recovery")
	if err != nil || dev != "mtd9" || size != 12<<20 || block != 256<<10 {
		t.Fatal(dev, size, block, err)
	}
	for _, n := range []string{"two", "recover", "", "kernel"} {
		if _, _, _, err := find(table, n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

func kernelLike(n int) []byte {
	k := bytes.Repeat([]byte{1, 2, 3, 4, 5}, n/5+1)[:n]
	copy(k[0x24:], "\x18\x28\x6f\x01")
	return k
}

func TestBootImage(t *testing.T) {
	for _, n := range []int{100, 101, 4096, BootMax - headerSize} {
		b, err := BootImage(kernelLike(n))
		if err != nil {
			t.Fatal(n, err)
		}
		got, err := ReadBootImage(bytes.NewReader(append(bytes.Clone(b), 0xff, 0xff)))
		if err != nil || !bytes.Equal(got, b) {
			t.Fatal(n, err)
		}
		for _, i := range []int{0, 5, 13, 21, 1000, headerSize + 50, len(b) - 5} {
			c := bytes.Clone(b)
			c[i] ^= 0x10
			if _, err := ReadBootImage(bytes.NewReader(c)); err == nil {
				t.Errorf("%d bytes: change at %d not noticed", n, i)
			}
		}
	}
	if _, err := BootImage(kernelLike(BootMax - headerSize + 1)); err == nil {
		t.Error("too big, accepted")
	}
	if _, err := BootImage(make([]byte, 5000)); err == nil {
		t.Error("not a kernel, accepted")
	}
	// GL.iNet's own image, if there is one to compare with
	if f, err := os.Open(os.Getenv("BOOTIMG")); err == nil {
		defer f.Close()
		b, err := ReadBootImage(f)
		if err != nil {
			t.Fatal(err)
		}
		// Its size need not be whole words; ours is, so leave out the rest.
		ours, err := BootImage(b[headerSize : len(b)&^3])
		if err != nil || !bytes.Equal(ours[4:12], b[4:12]) || !bytes.Equal(ours[16:0x30], b[16:0x30]) {
			t.Fatal("our header differs", err)
		}
	}
}

func TestPending(t *testing.T) {
	d := sha256.Sum256([]byte("x"))
	h := PendingHeader(12345678901, d)
	size, got, ok, err := Pending(bytes.NewReader(h))
	if err != nil || !ok || size != 12345678901 || got != d {
		t.Fatal(size, got, ok, err)
	}
	h[9] ^= 1
	if _, _, ok, _ := Pending(bytes.NewReader(h)); ok {
		t.Error("changed header accepted")
	}
	if _, _, ok, err := Pending(bytes.NewReader(bytes.Repeat([]byte{0xff}, pendingSize))); ok || err != nil {
		t.Error("erased flash is a bundle", err)
	}
}

func env(vars ...string) []byte {
	b := make([]byte, 4096)
	copy(b[4:], strings.Join(vars, "\x00"))
	binary.LittleEndian.PutUint32(b, crc32.ChecksumIEEE(b[4:]))
	return b
}

func TestSetBootable(t *testing.T) {
	normal := env("a=1", "bootable=normal", "z=x y")
	rec := env("a=1", "bootable=recovery", "z=x y")
	marked := env("a=1", "bootable=recovery", "upgrade_available=0", "z=x y")
	for _, c := range []struct {
		in, out []byte
		value   string
		changed bool
	}{{normal, normal, "normal", false}, {normal, rec, "recovery", true}, {rec, normal, "normal", true}, {marked, rec, "recovery", true}, {marked, normal, "normal", true}} {
		out, changed, err := SetBootable(c.in, c.value)
		if err != nil || changed != c.changed || !bytes.Equal(out, c.out) {
			t.Errorf("%s: %v %v", c.value, changed, err)
		}
	}
	bad := bytes.Clone(normal)
	bad[50] ^= 1
	if _, _, err := SetBootable(bad, "normal"); err == nil {
		t.Error("damaged settings accepted")
	}
	if _, _, err := SetBootable(env("a=1"), "normal"); err == nil {
		t.Error("settings without bootable accepted")
	}
	if f, err := os.ReadFile(os.Getenv("ENVIMG")); err == nil {
		if out, changed, err := SetBootable(f, "normal"); err != nil || changed || !bytes.Equal(out, f) {
			t.Error("the device's own settings", changed, err)
		}
	}
}
