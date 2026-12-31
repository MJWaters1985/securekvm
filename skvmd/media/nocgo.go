// SPDX-License-Identifier: GPL-2.0-only

//go:build !cgo

// Package media without cgo: a stand-in for the C code, which needs Rockchip's
// libraries. It lets the main program be compiled, checked and tested on any
// computer. Nothing here captures anything, and no image contains it.
package media

import (
	"errors"
	"time"
)

var errNoCgo = errors.New("built without cgo: no capture")

type Encoder struct{}

func Open(dev string, width, height, fps, bitrate int) (*Encoder, error) { return nil, errNoCgo }

func (*Encoder) Next(time.Duration, bool) (au []byte, keyframe, ok bool, err error) {
	return nil, false, false, errNoCgo
}
func (*Encoder) Direct() bool { return false }
func (*Encoder) Close()       {}

type Audio struct{}

func OpenAudio(card, device, bitrate int) (*Audio, error) { return nil, errNoCgo }

func (*Audio) Next(time.Duration) (pkt []byte, ok bool, err error) { return nil, false, errNoCgo }
func (*Audio) Close()                                              {}

func QueryInput(subdev string) (Mode, error) { return Mode{}, ErrNoSignal }
