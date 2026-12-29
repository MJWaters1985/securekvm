// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"sync"

	"skvmd/hid"
	"skvmd/imgstream"
	"skvmd/priv"
)

// imageStream is privd's part of virtual media from the browser: it connects
// the kernel's network block device to the web service's socket and shows it
// over USB. It ends when the web service closes the socket, or is gone.
type imageStream struct {
	log *log.Logger

	mu        sync.Mutex
	exp       *imgstream.Export
	cdrom     bool
	presented bool
}

func (s *imageStream) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exp != nil
}

func (s *imageStream) open(raw json.RawMessage, c *net.UnixConn) (func(), error) {
	var a struct {
		Size  int64 `json:"size"`
		CDROM bool  `json:"cdrom"`
	}
	if err := priv.Args(raw, &a); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exp != nil || hid.StoragePresent() {
		return nil, imgstream.ErrBusy
	}
	f, err := c.File()
	if err != nil {
		return nil, err
	}
	defer f.Close() // the kernel keeps its own reference
	exp, err := imgstream.NewExport(f, a.Size, a.CDROM)
	if err != nil {
		return nil, err
	}
	s.exp, s.cdrom, s.presented = exp, a.CDROM, false
	return func() {
		if err := exp.Run(); err != nil {
			s.log.Printf("image stream: %v", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		// The drive goes first: it has the device open. Normally the web
		// service has already detached it.
		if s.presented && hid.StoragePresent() {
			if err := hid.DetachStorage(); err != nil {
				s.log.Printf("image stream: detach: %v", err)
			}
		}
		exp.Close()
		s.exp = nil
	}, nil
}

func (s *imageStream) present() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exp == nil {
		return errors.New("no image is being streamed")
	}
	if err := s.exp.Ready(); err != nil {
		return err
	}
	if err := hid.AttachStorage(imgstream.Device, s.cdrom); err != nil {
		return err
	}
	s.presented = true
	return nil
}
