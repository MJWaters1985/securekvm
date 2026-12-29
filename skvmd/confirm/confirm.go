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
// reset button briefly; on the GL-RM4PE, where a tap on the same button
// changes computers, when it is held for a few seconds. The web service runs unprivileged and can be fooled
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
	PIN      bool      `json:"pin,omitempty"` // waits for the PIN on the screen, not the button
}

type confirmOp struct {
	id, op, summary string
	pin             bool // confirmed with the PIN on the front screen (skvmd/pinlock)
	screen          bool // confirmed on the touch screen (or, once confirmed, with the button)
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
	// OnScreen: the device's touch screen asks for the confirmation (the
	// GL-RMQ1), though its button works too. Set it before the first Request.
	OnScreen bool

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
	return c.request(op, summary, from, false, run)
}

// RequestPIN is Request for a change that the PIN on the front screen
// confirms (Approve), not the button.
func (c *Confirmer) RequestPIN(op, summary, from string, run func() (any, error)) Status {
	return c.request(op, summary, from, true, run)
}

func (o *confirmOp) with() string {
	if o.pin {
		return "the PIN"
	}
	if o.screen {
		return "the touch screen"
	}
	return "the reset button"
}

func (c *Confirmer) request(op, summary, from string, pin bool, run func() (any, error)) Status {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.cur != nil && c.cur.state == StatePending {
		c.cur.state = StateReplaced
		c.record("confirm_replaced", c.cur.summary)
	}
	c.cur = &confirmOp{id: hex.EncodeToString(b), op: op, summary: summary, pin: pin, screen: c.OnScreen, run: run,
		expires: c.now().Add(Window), state: StatePending}
	detail := summary + " (waiting for " + c.cur.with() + " on the device)"
	if from != "" {
		detail += "; requested from " + from
	}
	c.record("confirm_requested", detail)
	if pin {
		c.notify("") // the lock shows it
	} else {
		c.notify(summary)
	}
	return c.statusLocked()
}

// Press is the owner's press of the button for the change with this id (from
// Current, when the press began): it carries out that change if it still
// waits, and reports whether it did. A change that replaced it meanwhile is
// not what the owner agreed to.
func (c *Confirmer) Press(id string) bool { return c.confirm(id, false, false) }

// Touch is Press on the touch screen.
func (c *Confirmer) Touch(id string) bool { return c.confirm(id, false, true) }

// Approve is Press for a change that waits for the PIN.
func (c *Confirmer) Approve(id string) bool { return c.confirm(id, true, false) }

func (c *Confirmer) confirm(id string, pin, screen bool) bool {
	c.mu.Lock()
	c.expireLocked()
	op := c.cur
	if op == nil || op.state != StatePending || op.id != id || op.pin != pin {
		c.mu.Unlock()
		return false
	}
	op.screen = screen      // what the audit log will say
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
		c.record("confirm_done", op.summary+" (confirmed with "+op.with()+")")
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

// Current returns the id and summary of the change that waits for the
// button, "" for none.
func (c *Confirmer) Current() (id, summary string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.cur == nil || c.cur.state != StatePending || c.cur.pin {
		return "", ""
	}
	return c.cur.id, c.cur.summary
}

// Waiting reports whether a change waits.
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
		Error: op.err, Result: op.result, PIN: op.pin}
	if op.state == StatePending {
		st.Seconds = int(op.expires.Sub(c.now()).Round(time.Second) / time.Second)
	}
	st.Finished = op.state != StatePending && op.state != stateRunning
	return st
}
