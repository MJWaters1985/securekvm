// SPDX-License-Identifier: GPL-2.0-only

package settings

import "testing"

func TestValidHost(t *testing.T) {
	good := []string{"pool.ntp.org", "time.cloudflare.com", "ntp1", "192.0.2.10", "2001:db8::1", "a-b.example"}
	bad := []string{"", "-bad.example", "bad-.example", "a..b", "host name", "x;rm -rf /", "a/b", "$(id)",
		"exa_mple.com", "example.com\nserver evil"}
	for _, h := range good {
		if !ValidHost(h) {
			t.Errorf("rejected %q", h)
		}
	}
	for _, h := range bad {
		if ValidHost(h) {
			t.Errorf("accepted %q", h)
		}
	}
}
