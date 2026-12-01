// SPDX-License-Identifier: GPL-2.0-only

// Package priv is the privilege split between the web service and the
// root helper.
//
// `skvmd serve` runs as the unprivileged skvm user. Everything that needs
// root (device settings in /data, the init scripts that apply them, the USB
// gadget, the status LED) is done by `skvmd privd`, a small root process
// that accepts a fixed list of requests on a Unix socket, checks the
// caller's uid, and validates every argument again.
//
// Wire format: one JSON request per connection, one JSON response.
package priv

import (
	"encoding/json"
	"errors"
	"time"
)

// Socket is where privd listens (root:skvm 0660 in a root:skvm 0750 dir).
const (
	SocketDir = "/run/skvm"
	Socket    = SocketDir + "/privd.sock"
	User      = "skvm"
)

// Request and Response are the wire messages.
type Request struct {
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args,omitempty"`
}

type Response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Event is something privd did on its own (e.g. a network change that
// timed out and reverted), passed to skvmd for the audit log.
type Event struct {
	Time   time.Time `json:"time"`
	Event  string    `json:"event"`
	Detail string    `json:"detail"`
}

// ErrUnavailable is returned when privd cannot be reached.
var ErrUnavailable = errors.New("the privileged helper is not available")

const maxMessage = 256 << 10
