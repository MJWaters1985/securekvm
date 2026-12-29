// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"archive/tar"
	"encoding/json"
	"io"
)

// A start file replaces the GL-RMQ1's start program (cmd/starter), which
// firmware updates leave alone. It is signed and laid out like an update
// bundle, but its product name differs, so neither is ever taken for the
// other, and it holds one image: the start program's kernel. Its rollback
// index is the start program's own number (keys/start-index).

// StartProduct is the manifest's product name in a start file.
const StartProduct = "SecureKVM start program"

// StartImage is the one image in a start file.
const StartImage = "start.img"

// MaxStartImage leaves room for the bootloader's header in the 12 MB
// partition that the start program lives in.
const MaxStartImage = 12<<20 - 1024

// IsStart reports whether r looks like a start file. Nothing is verified:
// it only chooses which of the two a file is then checked as.
func IsStart(r io.Reader) bool {
	b, err := member(tar.NewReader(r), "manifest.json", maxManifest)
	if err != nil {
		return false
	}
	var m struct {
		Product string `json:"product"`
	}
	return json.Unmarshal(b, &m) == nil && m.Product == StartProduct
}

// OpenStart reads and verifies a whole start file and returns its image.
// p.Rollback is the running start program's number; a lower one is refused.
func OpenStart(r io.Reader, p Policy) (*Bundle, []byte, error) { return openStart(r, p, false) }

// OpenStartNoClock is OpenStart before the clock is set (see OpenNoClock).
func OpenStartNoClock(r io.Reader, p Policy) (*Bundle, []byte, error) { return openStart(r, p, true) }

func openStart(r io.Reader, p Policy, atStart bool) (*Bundle, []byte, error) {
	b, err := openKind(r, p, atStart, startKind)
	if err != nil {
		return nil, nil, err
	}
	_, rd, err := b.Next()
	if err != nil {
		return nil, nil, err
	}
	image, err := io.ReadAll(rd)
	if err != nil {
		return nil, nil, err
	}
	if _, _, err := b.Next(); err != io.EOF {
		return nil, nil, err
	}
	return b, image, nil
}
