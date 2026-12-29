// SPDX-License-Identifier: GPL-2.0-only

//go:build !arm64

package stream

// h264Profile is the encoder's output as WebRTC names it: main, level 4.2
// (this encoder has no baseline profile).
const h264Profile = "4d002a"
