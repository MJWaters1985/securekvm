// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"skvmd/about"
	"skvmd/audit"
	"skvmd/auth"
	"skvmd/certs"
	"skvmd/enroll"
	"skvmd/imgstream"
	"skvmd/priv"
	"skvmd/redirect"
	"skvmd/settings"
	"skvmd/stream"
	"skvmd/viewer"
	"skvmd/vmedia"
)

const testPassword = "correct horse battery"

// testKVM is the web service with a privd that only knows the given methods.
type testKVM struct {
	s *server
	h http.Handler

	mu    sync.Mutex
	calls []string // the methods called on privd
}

func newTestKVM(t *testing.T, handlers map[string]priv.Handler) *testKVM {
	t.Helper()
	dir := t.TempDir()
	logger := log.New(io.Discard, "", 0)
	k := &testKVM{}

	// Unix socket paths have a length limit that t.TempDir can exceed.
	sockDir, err := os.MkdirTemp("", "skvm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sock := filepath.Join(sockDir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	hs := map[string]priv.Handler{}
	for name, h := range handlers {
		hs[name] = func(args json.RawMessage) (any, error) {
			k.mu.Lock()
			k.calls = append(k.calls, name)
			k.mu.Unlock()
			return h(args)
		}
	}
	go (&priv.Server{Handlers: hs, UID: os.Getuid(), Log: logger}).Serve(l)

	if err := auth.SetPassword(filepath.Join(dir, "password"), testPassword); err != nil {
		t.Fatal(err)
	}
	a, err := auth.Load(filepath.Join(dir, "password"))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := certs.Open(dir, logger)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := stream.NewHub(func() (stream.Source, error) { return nil, errors.New("no video here") }, 0, logger)
	if err != nil {
		t.Fatal(err)
	}
	legal, _ := about.Load(filepath.Join(dir, "none"))
	k.s = &server{
		auth: a, hub: hub, audit: audit.Open(dir, nil), log: logger, certs: cs,
		priv: &privAPI{c: &priv.Client{Path: sock}, log: logger}, redirect: redirect.New(dir, "", logger),
		enroll: enroll.New(), media: vmedia.Open(filepath.Join(dir, "none"), noGadget{}),
		inputMode: func() string { return "" }, legal: legal, viewer: viewer.Open(dir, logger),
		setRelative: func(bool) error { return nil },
		stream:      &imgstream.Manager{}, // so that its login check is tested
	}
	k.h = newServer("", k.s).Handler
	return k
}

// do sends a request as the page does.
func (k *testKVM) do(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://kvm.example"+path, strings.NewReader(body))
	r.Header.Set("X-Requested-With", "skvm")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	k.h.ServeHTTP(w, r)
	return w
}

func (k *testKVM) login(t *testing.T) *http.Cookie {
	t.Helper()
	w := k.do("POST", "/api/login", `{"password":"`+testPassword+`"}`, nil)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	return w.Result().Cookies()[0]
}

// Every API request needs a login, except the few that can't have one. The
// list comes from the source, so a request added later is checked too.
func TestEveryRequestNeedsALogin(t *testing.T) {
	open := map[string]bool{"GET /api/session": true, "POST /api/login": true, "POST /api/setup": true}
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	k := newTestKVM(t, nil)
	n := 0
	for _, m := range regexp.MustCompile(`mux\.Handle(?:Func)?\("(\w+) (/api/[^"]*)"`).FindAllStringSubmatch(string(src), -1) {
		if open[m[1]+" "+m[2]] {
			continue
		}
		n++
		path := strings.NewReplacer("{name}", "x", "{id}", "x").Replace(m[2])
		if w := k.do(m[1], path, "{}", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a login: %d, want 401", m[1], m[2], w.Code)
		}
		if w := k.do(m[1], path, "{}", &http.Cookie{Name: sessionCookie, Value: strings.Repeat("0", 64)}); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a made-up session: %d, want 401", m[1], m[2], w.Code)
		}
	}
	if n < 50 {
		t.Fatalf("found only %d requests in server.go", n)
	}
	if len(k.calls) != 0 {
		t.Errorf("privd was asked without a login: %v", k.calls)
	}
}

// Other web sites can't use the login of a browser that is logged in here.
func TestOtherSitesAreRefused(t *testing.T) {
	k := newTestKVM(t, map[string]priv.Handler{"system.restart": func(json.RawMessage) (any, error) { return nil, nil }})
	c := k.login(t)
	send := func(change func(*http.Request)) int {
		r := httptest.NewRequest("POST", "https://kvm.example/api/settings/restart", nil)
		r.AddCookie(c)
		change(r)
		w := httptest.NewRecorder()
		k.h.ServeHTTP(w, r)
		return w.Code
	}
	if code := send(func(*http.Request) {}); code != http.StatusForbidden {
		t.Errorf("without the page's header: %d", code)
	}
	if code := send(func(r *http.Request) {
		r.Header.Set("X-Requested-With", "skvm")
		r.Header.Set("Origin", "https://other.example")
	}); code != http.StatusForbidden {
		t.Errorf("from another site: %d", code)
	}
	if len(k.calls) != 0 {
		t.Fatalf("a refused request reached privd: %v", k.calls)
	}
	if code := send(func(r *http.Request) {
		r.Header.Set("X-Requested-With", "skvm")
		r.Header.Set("Origin", "https://kvm.example")
	}); code != http.StatusOK || len(k.calls) != 1 {
		t.Errorf("from the page: %d, privd %v", code, k.calls)
	}
}

func TestLoginAndLogout(t *testing.T) {
	k := newTestKVM(t, nil)
	if w := k.do("POST", "/api/login", `{"password":"not the password"}`, nil); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatalf("wrong password: %d", w.Code)
	}
	c := k.login(t)
	if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie %+v", c)
	}
	if w := k.do("GET", "/api/status", "", c); w.Code != http.StatusOK {
		t.Fatalf("status: %d", w.Code)
	}
	if w := k.do("POST", "/api/logout", "", c); w.Code != http.StatusOK {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := k.do("GET", "/api/status", "", c); w.Code != http.StatusUnauthorized {
		t.Fatalf("status after the logout: %d", w.Code)
	}
}

// A settings reset asks for the password again, and privd then waits for the
// button on the device.
func TestResetNeedsThePassword(t *testing.T) {
	k := newTestKVM(t, map[string]priv.Handler{"confirm.request": func(a json.RawMessage) (any, error) {
		if !strings.Contains(string(a), `"op":"settings.reset"`) {
			t.Errorf("asked privd for %s", a)
		}
		return map[string]any{"id": "1"}, nil
	}})
	c := k.login(t)
	if w := k.do("POST", "/api/settings/reset", `{"webPassword":"not the password"}`, c); w.Code != http.StatusForbidden || len(k.calls) != 0 {
		t.Fatalf("wrong password: %d, privd %v", w.Code, k.calls)
	}
	if w := k.do("POST", "/api/settings/reset", `{"webPassword":"`+testPassword+`"}`, c); w.Code != http.StatusAccepted || len(k.calls) != 1 {
		t.Fatalf("right password: %d %s, privd %v", w.Code, w.Body, k.calls)
	}
}

// The page hides the Install button only if the server says that the uploaded
// bundle is gone, and not after a wrong password.
func TestInstallSaysIfTheBundleIsGone(t *testing.T) {
	old := firmwareUpload
	firmwareUpload = filepath.Join(t.TempDir(), "update.skvm")
	t.Cleanup(func() { firmwareUpload = old })
	k := newTestKVM(t, map[string]priv.Handler{"update.install": func(json.RawMessage) (any, error) {
		return nil, errors.New("another update is being installed")
	}})
	c := k.login(t)
	for _, tc := range []struct {
		what, password string
		upload         bool
		status         int
		code           string
		left           bool
	}{
		{"wrong password", "not the password", true, http.StatusForbidden, "", true},
		{"refused by privd", testPassword, true, http.StatusBadRequest, "bundle_gone", false},
		{"nothing uploaded", testPassword, false, http.StatusBadRequest, "bundle_gone", false},
	} {
		if tc.upload {
			if err := os.WriteFile(firmwareUpload, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		w := k.do("POST", "/api/settings/firmware/install", `{"digest":"d","webPassword":"`+tc.password+`"}`, c)
		var got struct{ Error, Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != tc.status || got.Code != tc.code || got.Error == "" {
			t.Errorf("%s: %d %s", tc.what, w.Code, w.Body)
		}
		if _, err := os.Stat(firmwareUpload); (err == nil) != tc.left {
			t.Errorf("%s: bundle left on the device: %v", tc.what, err == nil)
		}
	}
}

// Without privd the page still answers, and changes fail with an error.
func TestWithoutPrivd(t *testing.T) {
	k := newTestKVM(t, nil)
	c := k.login(t)
	k.s.priv.c.Path = "/nonexistent"
	if w := k.do("GET", "/api/session", "", c); w.Code != http.StatusOK {
		t.Errorf("session: %d", w.Code)
	}
	if w := k.do("POST", "/api/settings/restart", "", c); w.Code != http.StatusConflict {
		t.Errorf("restart: %d", w.Code)
	}
}

// The lock's PIN needs the web password too, and only privd gets it.
func TestLockNeedsThePassword(t *testing.T) {
	k := newTestKVM(t, map[string]priv.Handler{"confirm.request": func(a json.RawMessage) (any, error) {
		return map[string]any{"id": "1", "pin": true}, nil
	}})
	c := k.login(t)
	for _, tc := range []struct {
		path, pin, password string
		want                int
	}{
		{"pin", "2580", "", http.StatusForbidden},
		{"pin", "2580", "not the password", http.StatusForbidden},
		{"pin", "1234", testPassword, http.StatusBadRequest},
		{"off", "", "", http.StatusForbidden},
		{"off", "", "not the password", http.StatusForbidden},
	} {
		w := k.do("POST", "/api/settings/lock/"+tc.path, `{"pin":"`+tc.pin+`","webPassword":"`+tc.password+`"}`, c)
		if w.Code != tc.want || len(k.calls) != 0 {
			t.Errorf("%+v: %d %s, privd %v", tc, w.Code, w.Body, k.calls)
		}
	}
	for _, path := range []string{"pin", "off"} {
		if w := k.do("POST", "/api/settings/lock/"+path, `{"pin":"2580","webPassword":"`+testPassword+`"}`, c); w.Code != http.StatusAccepted {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if len(k.calls) != 2 {
		t.Errorf("privd %v", k.calls)
	}
}

// The names from an older version move to privd once; one that isn't
// allowed there any more is left out.
func TestMoveNames(t *testing.T) {
	saved := []string{"", "", "", ""}
	k := newTestKVM(t, map[string]priv.Handler{
		"switch.names.get": func(json.RawMessage) (any, error) { return saved, nil },
		"switch.names.set": func(a json.RawMessage) (any, error) {
			var n []string
			if err := json.Unmarshal(a, &n); err != nil {
				return nil, err
			}
			n, err := settings.CheckSwitchNames(n)
			if err == nil {
				saved = n
			}
			return nil, err
		},
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "viewer.json"), []byte(`{"port_names":["NAS","nas","","Work"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	k.s.viewer = viewer.Open(dir, k.s.log)
	k.s.moveNames()
	if !slices.Equal(saved, []string{"NAS", "", "", "Work"}) {
		t.Fatalf("names %q", saved)
	}
	saved = []string{"", "", "", ""} // the owner removes them
	k.s.moveNames()
	if saved[0] != "" {
		t.Errorf("they came back: %q", saved)
	}
}
