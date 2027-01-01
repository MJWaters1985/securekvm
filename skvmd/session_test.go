// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"skvmd/auth"
)

// Which requests keep a session from idling out.
func TestAuthedActivity(t *testing.T) {
	uploadTouch = 20 * time.Millisecond
	path := filepath.Join(t.TempDir(), "password")
	if err := auth.SetPassword(path, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	a, err := auth.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, path string
		counts       bool
	}{
		{"GET", "/api/status", false},
		{"GET", "/api/session", false},
		{"GET", "/api/media", false},
		{"POST", "/api/webrtc", false},
		{"POST", "/api/switch/shown", false},
		{"POST", "/api/activity", true},
		{"POST", "/api/settings/led", true},
		{"DELETE", "/api/media/files/x", true},
		{"PUT", "/api/media/files/x", true},
	} {
		tok, err := a.Login("192.0.2.1", "correct horse battery", "")
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(120 * time.Millisecond)
		before := a.Remaining(tok)
		ran := false
		h := authed(a, func(*http.Request) string { return tok },
			func(http.ResponseWriter, *http.Request) {
				ran = true
				if c.method == "PUT" { // still under way much later
					time.Sleep(200 * time.Millisecond)
				}
			},
			func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
		h(httptest.NewRecorder(), httptest.NewRequest(c.method, c.path, nil))
		if !ran {
			t.Errorf("%s %s: refused", c.method, c.path)
		}
		if got := a.Remaining(tok) > before; got != c.counts {
			t.Errorf("%s %s: counts as activity: %v", c.method, c.path, got)
		}
		a.Logout(tok)
		ran = false
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(c.method, c.path, nil))
		if ran || w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: let in after logging out", c.method, c.path)
		}
	}
}
