// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"net/http"
	"time"

	"skvmd/auth"
)

// uploadTouch: how often an upload under way counts as activity.
var uploadTouch = time.Minute

// authed lets only live sessions reach h, and counts activity: changes are
// made by people, but what is only asked for may come from the page itself,
// and so may /api/webrtc (it reconnects) and /api/switch/shown (it measures
// a switch, whoever made it). The page says when somebody uses it
// (/api/activity).
func authed(a *auth.Auth, token func(*http.Request) string, h http.HandlerFunc, refuse func(http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := token(r)
		if !a.Valid(tok) {
			refuse(w)
			return
		}
		if r.Method != http.MethodGet && r.URL.Path != "/api/webrtc" && r.URL.Path != "/api/switch/shown" {
			a.Touch(tok)
		}
		if r.Method == http.MethodPut { // an upload can take longer than the idle time
			done := make(chan struct{})
			defer close(done)
			go func() {
				t := time.NewTicker(uploadTouch)
				defer t.Stop()
				for {
					select {
					case <-t.C:
						a.Touch(tok)
					case <-done:
						return
					}
				}
			}()
		}
		h(w, r)
	}
}
