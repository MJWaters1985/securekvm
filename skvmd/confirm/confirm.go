// SPDX-License-Identifier: GPL-2.0-only

// Package confirm holds root-level changes until the owner presses the
// device's reset button.
package confirm

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// Changes that give root access (turning SSH on, allowing SSH password
// login, adding an SSH key, setting the root password) and a settings reset
// from the web page take effect only when the owner presses the device's
// reset button briefly. The web service runs unprivileged and can be fooled
// or taken over; it can ask privd for such a change, but only a press on
// the device itself carries it out. One change waits at a time, for
// Window.

// Window is how long a requested change waits for the button.
const Window = 2 * time.Minute

// ErrNeeded: the change must be requested through a Confirmer.
var ErrNeeded = errors.New("this change must be confirmed with the reset button on the device")

// Confirmation states, as the web page sees them.
const (
	StatePending   = "pending"
	StateDone      = "done"
	StateFailed    = "failed"
	StateExpired   = "expired"
	StateCancelled = "cancelled"
	StateReplaced  = "replaced"
	stateRunning   = "running" // pressed; the change is being made
)

// Status is what privd's confirm.request and confirm.status return.
type Status struct {
	ID       string    `json:"id"`
	Summary  string    `json:"summary"`
	State    string    `json:"state"`
	Expires  time.Time `json:"expires"`
	Error    string    `json:"error,omitempty"`
	Result   any       `json:"result,omitempty"`
	Seconds  int       `json:"seconds"` // left to press the button
	Finished bool      `json:"finished"`
}

type confirmOp struct {
	id, op, summary string
	run             func() (any, error)
	expires         time.Time
	state           string
	err             string
	result          any
}

// Confirmer holds the one change waiting for the button. notify is called
// with the summary when a change starts waiting and with "" when none
// waits (the front display and LED show it); record writes the audit log.
type Confirmer struct {
	mu     sync.Mutex
	cur    *confirmOp
	now    func() time.Time
	notify func(summary string)
	record func(event, detail string)
}

func New(notify func(string), record func(event, detail string)) *Confirmer {
	if notify == nil {
		notify = func(string) {}
	}
	if record == nil {
		record = func(string, string) {}
	}
	return &Confirmer{now: time.Now, notify: notify, record: record}
}

// Request makes run wait for the button, replacing any change still
// waiting. op names it; summary says what it does; from is the client
// address the web service reports (for the audit log only).
func (c *Confirmer) Request(op, summary, from string, run func() (any, error)) Status {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.cur != nil && c.cur.state == StatePending {
		c.cur.state = StateReplaced
		c.record("confirm_replaced", c.cur.summary)
	}
	c.cur = &confirmOp{id: hex.EncodeToString(b), op: op, summary: summary, run: run,
		expires: c.now().Add(Window), state: StatePending}
	detail := summary + " (waiting for the reset button on the device)"
	if from != "" {
		detail += "; requested from " + from
	}
	c.record("confirm_requested", detail)
	c.notify(summary)
	return c.statusLocked()
}

// Press is a short press of the reset button: it carries out the waiting
// change, if any. It reports whether there was one.
func (c *Confirmer) Press() bool {
	c.mu.Lock()
	c.expireLocked()
	op := c.cur
	if op == nil || op.state != StatePending {
		c.mu.Unlock()
		return false
	}
	op.state = stateRunning // a second press does nothing
	c.mu.Unlock()
	c.notify("")

	result, err := op.run()

	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		op.state, op.err = StateFailed, err.Error()
		c.record("confirm_failed", op.summary+": "+err.Error())
	} else {
		op.state, op.result = StateDone, result
		c.record("confirm_done", op.summary+" (confirmed with the reset button)")
	}
	return true
}

// Lookup reports on the change with this id.
func (c *Confirmer) Lookup(id string) (Status, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.cur == nil || c.cur.id != id {
		return Status{}, false
	}
	return c.statusLocked(), true
}

// Cancel drops the change with this id if it is still waiting.
func (c *Confirmer) Cancel(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.cur != nil && c.cur.id == id && c.cur.state == StatePending {
		c.cur.state = StateCancelled
		c.record("confirm_cancelled", c.cur.summary)
		c.notify("")
	}
}

// Waiting reports whether a change waits for the button (so a short press
// means "confirm" rather than nothing).
func (c *Confirmer) Waiting() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	return c.cur != nil && c.cur.state == StatePending
}

// Tick expires a change whose time is up (privd calls it every second, so
// the display and LED go back even if nobody asks).
func (c *Confirmer) Tick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
}

func (c *Confirmer) expireLocked() {
	if c.cur != nil && c.cur.state == StatePending && !c.now().Before(c.cur.expires) {
		c.cur.state = StateExpired
		c.record("confirm_expired", c.cur.summary)
		c.notify("")
	}
}

func (c *Confirmer) statusLocked() Status {
	op := c.cur
	st := Status{ID: op.id, Summary: op.summary, State: op.state, Expires: op.expires,
		Error: op.err, Result: op.result}
	if op.state == StatePending {
		st.Seconds = int(op.expires.Sub(c.now()).Round(time.Second) / time.Second)
	}
	st.Finished = op.state != StatePending && op.state != stateRunning
	return st
}
