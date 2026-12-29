// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"slices"
)

// OpenBoot reads a firmware slot of a device that checks signatures at every
// start: the bundle's own manifest.json, manifest.sig and signer.pem,
// followed by the one kernel image for that slot. The checks are those of an
// update, except for two that must not keep a device from starting: the
// signing certificate may have expired since (the clock isn't set this early
// anyway), and the rollback index is checked when an update is installed.
func OpenBoot(r io.Reader, p Policy, image string) (*Bundle, []byte, error) {
	p.AllowDowngrade = true
	b, err := open(r, p, true)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(b.Manifest.Files, func(f File) bool { return f.Name == image })
	if i < 0 {
		return nil, nil, refuse("the manifest has no %s", image)
	}
	if b.Manifest.Files[i].Size > maxBoot {
		return nil, nil, refuse("%s is too big", image)
	}
	b.next = i
	_, rd, err := b.Next()
	if err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(rd)
	if err != nil {
		return nil, nil, err
	}
	return b, data, nil
}

// maxBoot is far more than a kernel image needs and fits in memory.
const maxBoot = 64 << 20

// atSigning sets the time for checking certificates to when the signing
// certificate became valid.
func (p *Policy) atSigning(certPEM []byte) {
	if blk, _ := pem.Decode(certPEM); blk != nil {
		if c, err := x509.ParseCertificate(blk.Bytes); err == nil {
			p.Now = c.NotBefore
		}
	}
}

// OpenNoClock is Open for the start program, which installs a bundle before
// the clock is set: the certificate is checked as of when it became valid.
func OpenNoClock(r io.Reader, p Policy) (*Bundle, error) { return open(r, p, true) }
