// SPDX-License-Identifier: GPL-2.0-only

package confirm

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type rec struct {
	notes  []string
	events []string
}

func newTest(t *testing.T) (*Confirmer, *rec, *time.Time) {
	t.Helper()
	r := &rec{}
	c := New(func(s string) { r.notes = append(r.notes, s) },
		func(ev, detail string) { r.events = append(r.events, ev+": "+detail) })
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	return c, r, &now
}

func TestPressRunsTheWaitingChange(t *testing.T) {
	c, r, _ := newTest(t)
	if c.Press("") {
		t.Fatal("a press with nothing waiting did something")
	}
	runs := 0
	st := c.Request("ssh.keys.add", "add SSH key SHA256:x", "192.0.2.1", func() (any, error) { runs++; return 1, nil })
	if st.State != StatePending || st.Seconds != 120 || st.Finished || len(st.ID) != 32 {
		t.Fatalf("new request: %+v", st)
	}
	if !c.Waiting() || runs != 0 {
		t.Fatal("ran before the press")
	}
	if len(r.notes) != 1 || r.notes[0] != "add SSH key SHA256:x" {
		t.Fatalf("display not told: %q", r.notes)
	}
	if !c.Press(st.ID) || runs != 1 {
		t.Fatal("press did not run it")
	}
	if c.Press(st.ID) || runs != 1 {
		t.Fatal("a second press ran it again")
	}
	got, ok := c.Lookup(st.ID)
	if !ok || got.State != StateDone || !got.Finished || got.Result != 1 {
		t.Fatalf("after press: %+v", got)
	}
	if _, ok := c.Lookup("other"); ok {
		t.Fatal("unknown id found")
	}
	want := []string{"confirm_requested", "confirm_done"}
	if len(r.events) != 2 || !strings.HasPrefix(r.events[0], want[0]) || !strings.HasPrefix(r.events[1], want[1]) ||
		!strings.Contains(r.events[0], "192.0.2.1") {
		t.Fatalf("audit %q", r.events)
	}
	if r.notes[len(r.notes)-1] != "" {
		t.Fatal("display not cleared")
	}
}

func TestExpireCancelReplaceFail(t *testing.T) {
	c, r, now := newTest(t)
	ran := false
	st := c.Request("ssh.rootpw", "set the root password", "", func() (any, error) { ran = true; return nil, nil })
	*now = now.Add(Window)
	c.Tick()
	if c.Waiting() || c.Press(st.ID) || ran {
		t.Fatal("ran after the window closed")
	}
	if got, _ := c.Lookup(st.ID); got.State != StateExpired {
		t.Fatalf("state %q, want expired", got.State)
	}

	a := c.Request("settings.reset", "delete all settings and restart", "", func() (any, error) { ran = true; return nil, nil })
	b := c.Request("ssh.auth", "turn SSH on", "", func() (any, error) { return nil, errors.New("no key") })
	if _, ok := c.Lookup(a.ID); ok {
		t.Fatal("replaced change still visible")
	}
	if c.Press(a.ID) || ran {
		t.Fatal("a press begun for the replaced change did something")
	}
	if id, sum := c.Current(); id != b.ID || sum != "turn SSH on" {
		t.Fatalf("current: %q %q", id, sum)
	}
	if !c.Press(b.ID) || ran {
		t.Fatal("press ran the replaced change, or nothing")
	}
	if got, _ := c.Lookup(b.ID); got.State != StateFailed || got.Error != "no key" {
		t.Fatalf("failed change: %+v", got)
	}

	d := c.Request("ssh.auth", "turn SSH on", "", func() (any, error) { ran = true; return nil, nil })
	c.Cancel(d.ID)
	if c.Press(d.ID) || ran {
		t.Fatal("cancelled change ran")
	}
	for _, ev := range []string{"confirm_expired", "confirm_replaced", "confirm_failed", "confirm_cancelled"} {
		found := false
		for _, e := range r.events {
			found = found || strings.HasPrefix(e, ev)
		}
		if !found {
			t.Errorf("no %s in the audit log %q", ev, r.events)
		}
	}
}

func TestPINInsteadOfButton(t *testing.T) {
	c, r, _ := newTest(t)
	runs := 0
	run := func() (any, error) { runs++; return nil, nil }
	c.Request("ssh.auth", "turn SSH on", "", run)
	st := c.RequestPIN("lock.off", "turn the PIN lock off", "", run)
	if !st.PIN || !c.Waiting() {
		t.Fatalf("%+v", st)
	}
	if got := r.notes[len(r.notes)-1]; got != "" {
		t.Errorf("the display asks for the button: %q", got)
	}
	if id, _ := c.Current(); id != "" {
		t.Error("offered to the button")
	}
	if c.Press(st.ID) || runs != 0 {
		t.Fatal("the button confirmed what needs the PIN")
	}
	if !c.Approve(st.ID) || runs != 1 {
		t.Fatal("the PIN did not confirm it")
	}
	st = c.Request("ssh.auth", "turn SSH on", "", run)
	if c.Approve(st.ID) || runs != 1 {
		t.Fatal("the PIN confirmed what needs the button")
	}
}

// The audit log says how a change was confirmed.
func TestAuditSaysHow(t *testing.T) {
	c, r, _ := newTest(t)
	run := func() (any, error) { return nil, nil }
	last := func() string { return r.events[len(r.events)-1] }
	want := func(text string) {
		t.Helper()
		if !strings.Contains(last(), text) {
			t.Errorf("audit log %q, want %q", last(), text)
		}
	}
	st := c.Request("ssh.auth", "turn SSH on", "", run)
	want("waiting for the reset button")
	c.Press(st.ID)
	want("confirmed with the reset button")

	c.OnScreen = true
	st = c.Request("ssh.auth", "turn SSH on", "", run)
	want("waiting for the touch screen")
	c.Touch(st.ID)
	want("confirmed with the touch screen")
	st = c.Request("ssh.auth", "turn SSH on", "", run)
	c.Press(st.ID)
	want("confirmed with the reset button")
}
