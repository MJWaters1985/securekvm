// SPDX-License-Identifier: GPL-2.0-only

// Package media wraps the C capture and H.264 encoder: Rockchip MPP
// (media.c), or on the GL-RMQ1 a V4L2 encoder (media_v4l2.c).
package media

/*
#cgo arm64 LDFLAGS: -lrockchip_mpp
#include <stdlib.h>
#include "media.h"
*/
import "C"

import (
	"errors"
	"time"
	"unsafe"
)

// Encoder captures from a V4L2 device and returns H.264 access units.
// Not safe for concurrent use.
type Encoder struct {
	h *C.skvm_media
}

// Open starts capture on dev at the given size and frame rate and sets up a
// constrained-baseline H.264 encoder at bitrate bits per second.
func Open(dev string, width, height, fps, bitrate int) (*Encoder, error) {
	cdev := C.CString(dev)
	defer C.free(unsafe.Pointer(cdev))
	var errbuf [256]C.char
	h := C.skvm_media_open(cdev, C.int(width), C.int(height), C.int(fps), C.int(bitrate),
		&errbuf[0], C.int(len(errbuf)))
	if h == nil {
		return nil, errors.New(C.GoString(&errbuf[0]))
	}
	return &Encoder{h: h}, nil
}

// Next waits up to timeout for a frame and encodes it. ok is false when no
// frame arrived in time (for example no HDMI signal). The returned slice is a
// copy owned by the caller.
func (e *Encoder) Next(timeout time.Duration, forceIDR bool) (au []byte, keyframe, ok bool, err error) {
	var data *C.uint8_t
	var n C.size_t
	var key C.int
	force := C.int(0)
	if forceIDR {
		force = 1
	}
	r := C.skvm_media_next(e.h, C.int(timeout/time.Millisecond), force, &data, &n, &key)
	switch r {
	case 0:
		return C.GoBytes(unsafe.Pointer(data), C.int(n)), key != 0, true, nil
	case 1:
		return nil, false, false, nil
	default:
		return nil, false, false, errors.New(C.GoString(C.skvm_media_error(e.h)))
	}
}

// Direct reports whether the encoder reads the capture's buffers itself.
// Otherwise every picture is copied for it.
func (e *Encoder) Direct() bool { return C.skvm_media_direct(e.h) != 0 }

// Close stops capture and releases the encoder.
func (e *Encoder) Close() {
	if e.h != nil {
		C.skvm_media_close(e.h)
		e.h = nil
	}
}
