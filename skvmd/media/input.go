// SPDX-License-Identifier: GPL-2.0-only

package media

/*
#include <stdlib.h>
#include "media.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// QueryInput reads the current input mode from the HDMI bridge subdev.
func QueryInput(subdev string) (Mode, error) {
	cdev := C.CString(subdev)
	defer C.free(unsafe.Pointer(cdev))
	var w, h, mhz, il C.int
	var errbuf [256]C.char
	if C.skvm_query_input(cdev, &w, &h, &mhz, &il, &errbuf[0], C.int(len(errbuf))) != 0 {
		return Mode{}, fmt.Errorf("%w: %s", ErrNoSignal, C.GoString(&errbuf[0]))
	}
	m := Mode{Width: int(w), Height: int(h), MilliHz: int(mhz)}
	if il != 0 {
		return m, fmt.Errorf("%s interlaced input is not supported", m)
	}
	return m, nil
}
