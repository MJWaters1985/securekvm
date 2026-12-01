// SPDX-License-Identifier: GPL-2.0-only

package media

/*
#cgo LDFLAGS: -ltinyalsa -lopus
#include <stdlib.h>
#include "audio.h"
*/
import "C"

import (
	"errors"
	"time"
	"unsafe"
)

// AudioFrame is the duration of one Opus packet from Audio.Next.
const AudioFrame = 20 * time.Millisecond

// Audio captures HDMI audio and returns Opus packets (48 kHz stereo).
// Not safe for concurrent use.
type Audio struct {
	h *C.skvm_audio
}

// OpenAudio opens ALSA card/device for capture at bitrate bits per second.
func OpenAudio(card, device, bitrate int) (*Audio, error) {
	var errbuf [256]C.char
	h := C.skvm_audio_open(C.uint(card), C.uint(device), C.int(bitrate), &errbuf[0], C.int(len(errbuf)))
	if h == nil {
		return nil, errors.New(C.GoString(&errbuf[0]))
	}
	return &Audio{h: h}, nil
}

// Next waits up to timeout for 20 ms of audio and returns it as one Opus
// packet (a copy). ok is false when no audio arrived in time.
func (a *Audio) Next(timeout time.Duration) (pkt []byte, ok bool, err error) {
	var data *C.uint8_t
	var n C.int
	switch C.skvm_audio_next(a.h, C.int(timeout/time.Millisecond), &data, &n) {
	case 0:
		return C.GoBytes(unsafe.Pointer(data), n), true, nil
	case 1:
		return nil, false, nil
	default:
		return nil, false, errors.New(C.GoString(C.skvm_audio_error(a.h)))
	}
}

// Close stops capture.
func (a *Audio) Close() {
	if a.h != nil {
		C.skvm_audio_close(a.h)
		a.h = nil
	}
}
