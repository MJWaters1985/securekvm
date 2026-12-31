// SPDX-License-Identifier: GPL-2.0-only

// Package wol sends Wake-on-LAN packets on the device's own network. They
// go to the limited broadcast address only (the firewall allows no other),
// so they never leave that network.
package wol

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ErrAddress is what the page shows for a MAC address that can't be used.
var ErrAddress = errors.New("a MAC address has six pairs of the digits 0-9 and A-F, for example 02:00:5e:10:20:30")

// ParseMAC checks a computer's MAC address and returns it in one form,
// "02:00:5e:10:20:30". "" stays "" (none).
func ParseMAC(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == 6 { // no separators
		s = net.HardwareAddr(b).String()
	}
	m, err := net.ParseMAC(s)
	// The lowest bit of the first byte marks a group of devices.
	if err != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
		return "", ErrAddress
	}
	return m.String(), nil
}

// Packet is the magic packet for a MAC address: six 0xff bytes and the
// address 16 times.
func Packet(mac net.HardwareAddr) []byte {
	b := make([]byte, 0, 6+16*6)
	for i := 0; i < 6; i++ {
		b = append(b, 0xff)
	}
	for i := 0; i < 16; i++ {
		b = append(b, mac...)
	}
	return b
}

const (
	port    = 9 // discard, the usual one
	repeats = 3 // nothing answers, so a lost packet would go unnoticed
	pause   = 100 * time.Millisecond
)

// Send wakes the computer with this MAC address (as ParseMAC returns it)
// through the network interface iface. No answer comes back: a nil error
// only means that the packets were sent.
func Send(ctx context.Context, iface, mac string) error {
	m, err := net.ParseMAC(mac)
	if err != nil || len(m) != 6 {
		return ErrAddress
	}
	// Bound to the interface: the limited broadcast address has no route of
	// its own, and the device may have no default route.
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST, 1)
			if serr == nil {
				serr = unix.BindToDevice(int(fd), iface)
			}
		}); err != nil {
			return err
		}
		return serr
	}}
	c, err := lc.ListenPacket(ctx, "udp4", ":0")
	if err != nil {
		return err
	}
	defer c.Close()
	b := Packet(m)
	for i := 0; i < repeats; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pause):
			}
		}
		if _, err := c.WriteTo(b, &net.UDPAddr{IP: net.IPv4bcast, Port: port}); err != nil {
			return err
		}
	}
	return nil
}
