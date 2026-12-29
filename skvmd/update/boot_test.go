// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"bytes"
	"testing"
)

func TestOpenBoot(t *testing.T) {
	root := newRoot(t, "root")
	// Expired long ago, as on a device whose clock is right and whose firmware is old.
	certPEM, key := newSigner(t, root, signerOpts{notAfter: now.AddDate(0, 0, -7)})
	imgs := images()
	slot := func(image string, mutate func([]tmember) []tmember) []byte {
		return bundle(t, certPEM, key, manifestFor(imgs), imgs, func(ms []tmember) []tmember {
			ms = append(ms[:3], tmember{image, imgs[image]})
			if mutate != nil {
				ms = mutate(ms)
			}
			return ms
		})
	}
	p := policy(root)
	p.Rollback = 9 // checked when installing, not when starting
	for _, n := range []string{"boot-a.img", "boot-b.img"} {
		// A slot is bigger than its contents: whatever follows doesn't matter.
		b, data, err := OpenBoot(bytes.NewReader(append(slot(n, nil), bytes.Repeat([]byte{0xff}, 9999)...)), p, n)
		if err != nil || !bytes.Equal(data, imgs[n]) || b.Manifest.Version != "v0.1.0" {
			t.Fatal(n, err)
		}
	}
	refused := func(why string, data []byte, p Policy, image string) {
		t.Helper()
		if _, d, err := OpenBoot(bytes.NewReader(data), p, image); err == nil || d != nil {
			t.Fatal("accepted:", why)
		}
	}
	refused("the other slot's kernel", slot("boot-b.img", nil), p, "boot-a.img")
	refused("changed kernel", slot("boot-a.img", func(ms []tmember) []tmember {
		d := bytes.Clone(ms[3].data)
		d[len(d)-1] ^= 1
		ms[3].data = d
		return ms
	}), p, "boot-a.img")
	refused("changed manifest", slot("boot-a.img", func(ms []tmember) []tmember {
		ms[0].data = bytes.Replace(ms[0].data, []byte("v0.1.0"), []byte("v0.1.1"), 1)
		return ms
	}), p, "boot-a.img")
	refused("another root", slot("boot-a.img", nil), policy(newRoot(t, "other")), "boot-a.img")
	refused("an unknown name", slot("boot-a.img", nil), p, "boot-c.img")
	refused("no root", slot("boot-a.img", nil), Policy{Board: "rm1pe", Compatible: p.Compatible}, "boot-a.img")
	other := p
	other.Board = "rmq1"
	refused("another board", slot("boot-a.img", nil), other, "boot-a.img")
	good := slot("boot-a.img", nil)
	for _, n := range []int{0, 100, 512, 5000, len(good) / 2} {
		refused("cut short", good[:n], p, "boot-a.img")
	}
	refused("empty flash", bytes.Repeat([]byte{0xff}, 100000), p, "boot-a.img")
	for i := 0; i < 3*1024; i += 7 { // no damage in the signed part may crash it or pass as another version
		c := bytes.Clone(good)
		c[i] ^= 0x20
		if b, d, err := OpenBoot(bytes.NewReader(c), p, "boot-a.img"); err == nil && (!bytes.Equal(d, imgs["boot-a.img"]) || b.Manifest.Version != "v0.1.0") {
			t.Fatal("damage accepted at", i)
		}
	}
}
