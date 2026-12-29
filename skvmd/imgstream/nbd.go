// SPDX-License-Identifier: GPL-2.0-only

package imgstream

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
)

// The NBD transmission phase, as the kernel's client speaks it. There is no
// handshake: the kernel is told the size with ioctls (Export).
const (
	nbdRequestMagic = 0x25609513
	nbdReplyMagic   = 0x67446698
	nbdRead         = 0
	nbdDisconnect   = 2
	nbdEPERM        = 1
	nbdEIO          = 5

	maxRead     = 4 << 20 // far above what the kernel asks for at once
	maxParallel = 16
)

// ServeNBD answers the kernel's reads on rw from src until the kernel
// disconnects (nil) or rw fails. Everything but reads is refused.
func ServeNBD(rw io.ReadWriter, src io.ReaderAt) error {
	var (
		mu   sync.Mutex // one reply at a time
		wg   sync.WaitGroup
		slot = make(chan struct{}, maxParallel)
	)
	defer wg.Wait()
	for {
		var h [28]byte
		if _, err := io.ReadFull(rw, h[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if m := binary.BigEndian.Uint32(h[:]); m != nbdRequestMagic {
			return fmt.Errorf("nbd: bad request %#x", m)
		}
		typ := binary.BigEndian.Uint16(h[6:])
		cookie := [8]byte(h[8:16])
		off := binary.BigEndian.Uint64(h[16:])
		n := binary.BigEndian.Uint32(h[24:])
		if typ == nbdDisconnect {
			return nil
		}
		if typ == 1 { // a write is followed by its data, which nothing here reads
			return errors.New("nbd: write to a read-only image")
		}
		slot <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slot; wg.Done() }()
			b := make([]byte, 16, 16+min(n, maxRead))
			binary.BigEndian.PutUint32(b, nbdReplyMagic)
			copy(b[8:], cookie[:])
			switch {
			case typ != nbdRead:
				binary.BigEndian.PutUint32(b[4:], nbdEPERM)
			case n > maxRead || off > MaxSize:
				binary.BigEndian.PutUint32(b[4:], nbdEIO)
			default:
				b = b[:16+n]
				if _, err := src.ReadAt(b[16:], int64(off)); err != nil {
					b = b[:16]
					binary.BigEndian.PutUint32(b[4:], nbdEIO)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			_, _ = rw.Write(b) // a failed socket ends the read above
		}()
	}
}
