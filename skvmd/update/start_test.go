// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"
)

func TestOpenStart(t *testing.T) {
	root := newRoot(t, "root")
	certPEM, key := newSigner(t, root, signerOpts{})
	otherCert, otherKey := newSigner(t, newRoot(t, "other"), signerOpts{})
	img := bytes.Repeat([]byte("start"), 9000)
	p := policy(root)
	p.Rollback = 3
	file := func(cert []byte, sign2 func([]byte) []byte, change func(*Manifest), mutate func([]tmember) []tmember) []byte {
		h := sha256.Sum256(img)
		m := Manifest{Format: 1, Product: StartProduct, Board: p.Board, Compatible: p.Compatible[0], Version: "v1", Rollback: 3,
			Created: "2026-12-01T00:00:00Z", Files: []File{{StartImage, int64(len(img)), hex.EncodeToString(h[:])}}}
		if change != nil {
			change(&m)
		}
		mj, _ := json.Marshal(m)
		ms := []tmember{{"manifest.json", mj}, {"manifest.sig", sign2(mj)}, {"signer.pem", cert}, {StartImage, img}}
		if mutate != nil {
			ms = mutate(ms)
		}
		return makeTar(t, ms)
	}
	good := func(b []byte) []byte { return sign(t, key, b) }
	ok := file(certPEM, good, nil, nil)
	if !IsStart(bytes.NewReader(ok)) {
		t.Error("not recognised")
	}
	// What follows the file in the flash volume must not matter.
	b, got, err := OpenStart(bytes.NewReader(append(bytes.Clone(ok), bytes.Repeat([]byte{0xff}, 9999)...)), p)
	if err != nil || !bytes.Equal(got, img) || b.Manifest.Rollback != 3 || b.Digest == "" {
		t.Fatal(err)
	}
	if _, _, err := OpenStartNoClock(bytes.NewReader(file(certPEM, good, func(m *Manifest) { m.Rollback = 4 }, nil)), p); err != nil {
		t.Error("a newer one was refused:", err)
	}

	lax := p
	lax.AllowDowngrade = true
	flip := func(i int) func([]tmember) []tmember {
		return func(ms []tmember) []tmember {
			d := bytes.Clone(ms[i].data)
			d[len(d)/2] ^= 1
			ms[i].data = d
			return ms
		}
	}
	for name, f := range map[string][]byte{
		"older":            file(certPEM, good, func(m *Manifest) { m.Rollback = 2 }, nil),
		"another board":    file(certPEM, good, func(m *Manifest) { m.Board = "rm4pe" }, nil),
		"firmware":         file(certPEM, good, func(m *Manifest) { m.Product = Product }, nil),
		"another image":    file(certPEM, good, func(m *Manifest) { m.Files[0].Name = "boot-a.img" }, nil),
		"too big":          file(certPEM, good, func(m *Manifest) { m.Files[0].Size = MaxStartImage + 1 }, nil),
		"another signer":   file(otherCert, func(b []byte) []byte { return sign(t, otherKey, b) }, nil, nil),
		"wrong key":        file(certPEM, func(b []byte) []byte { return sign(t, otherKey, b) }, nil, nil),
		"changed manifest": file(certPEM, good, nil, flip(0)),
		"changed image":    file(certPEM, good, nil, flip(3)),
		"extra member":     file(certPEM, good, nil, func(ms []tmember) []tmember { return append(ms, tmember{"x", []byte("x")}) }),
		"no image":         file(certPEM, good, nil, func(ms []tmember) []tmember { return ms[:3] }),
		"cut short":        ok[:len(ok)-20000],
		"empty":            {},
		"empty flash":      bytes.Repeat([]byte{0xff}, 1<<16),
	} {
		var refused *Error
		if _, img, err := OpenStart(bytes.NewReader(f), lax); !errors.As(err, &refused) || img != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Neither kind passes as the other.
	if _, err := Open(bytes.NewReader(ok), p); err == nil {
		t.Error("a start file was taken for firmware")
	}
	if _, _, err := OpenBoot(bytes.NewReader(ok), p, StartImage); err == nil {
		t.Error("a start file was taken for a slot")
	}
	imgs := images()
	fw := bundle(t, certPEM, key, manifestFor(imgs), imgs, nil)
	if _, _, err := OpenStart(bytes.NewReader(fw), p); err == nil || IsStart(bytes.NewReader(fw)) {
		t.Error("firmware was taken for a start file")
	}
}
