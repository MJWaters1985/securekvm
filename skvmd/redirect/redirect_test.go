// SPDX-License-Identifier: GPL-2.0-only

package redirect

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRedirect(t *testing.T) {
	cases := map[string]string{
		"kvm.example":      "https://kvm.example/",
		"192.0.2.10:80":    "https://192.0.2.10/",
		"[2001:db8::1]:80": "https://[2001:db8::1]/",
	}
	for host, want := range cases {
		req := httptest.NewRequest("GET", "http://x/some/path?q=1", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != want {
			t.Errorf("%s: %d %q", host, rec.Code, rec.Header().Get("Location"))
		}
	}
	req := httptest.NewRequest("GET", "http://x/", nil)
	req.Host = "evil.example/@other"
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad host: %d", rec.Code)
	}
}
