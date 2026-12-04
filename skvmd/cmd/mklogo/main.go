// SPDX-License-Identifier: GPL-2.0-only

// mklogo writes the RM4PE's boot logo (the same boot screen skvmd shows
// until it serves) as the BMP U-Boot draws from the boot image's resource.
// Run on the build host: go run ./cmd/mklogo OUT.bmp
package main

import (
	"fmt"
	"os"

	"skvmd/screen"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mklogo OUT.bmp")
		os.Exit(2)
	}
	b := screen.BMP(screen.ToPanel(screen.Splash("Starting…")))
	if err := os.WriteFile(os.Args[1], b, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
