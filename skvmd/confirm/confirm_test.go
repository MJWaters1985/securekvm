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
	if c.Press() {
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
	if !c.Press() || runs != 1 {
		t.Fatal("press did not run it")
	}
	if c.Press() || runs != 1 {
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
	if c.Waiting() || c.Press() || ran {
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
	if !c.Press() || ran {
		t.Fatal("press ran the replaced change, or nothing")
	}
	if got, _ := c.Lookup(b.ID); got.State != StateFailed || got.Error != "no key" {
		t.Fatalf("failed change: %+v", got)
	}

	d := c.Request("ssh.auth", "turn SSH on", "", func() (any, error) { ran = true; return nil, nil })
	c.Cancel(d.ID)
	if c.Press() || ran {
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
