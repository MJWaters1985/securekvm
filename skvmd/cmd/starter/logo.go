// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bytes"
	"io"

	"skvmd/flash"
	"skvmd/screen"
)

const partLogo = "logo"

// saveLogo makes the bootloader show our start-up page, turned as the owner
// set the screen. It writes only if the flash has something else: after an
// installation, when the page or the rotation changed, or when it was cut
// short. A failure must not keep a slot from starting.
func saveLogo(rotation int, feed func()) {
	p, err := flash.Open(partLogo, true)
	if err != nil {
		log("logo: %v", err)
		return
	}
	defer p.Close()
	want := screen.BootLogo(rotation)
	have := make([]byte, len(want))
	if _, err := io.ReadFull(p.Reader(), have); err != nil {
		log("logo: %v", err)
		return
	}
	feed()
	if bytes.Equal(have, want) {
		return
	}
	if err := p.WriteHeadLast(want, feed); err != nil {
		log("logo: %v", err)
		return
	}
	log("logo written")
}
