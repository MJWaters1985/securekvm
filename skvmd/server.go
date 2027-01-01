// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"skvmd/about"
	"skvmd/audit"
	"skvmd/auth"
	"skvmd/certs"
	"skvmd/enroll"
	"skvmd/hid"
	"skvmd/imgstream"
	"skvmd/pinlock"
	"skvmd/redirect"
	"skvmd/settings"
	"skvmd/stream"
	"skvmd/viewer"
	"skvmd/vmedia"
	"skvmd/wifi"
	"skvmd/wol"
)

//go:embed web
var webFS embed.FS

var errServerClosed = http.ErrServerClosed

const sessionCookie = "skvm_session"

type server struct {
	auth     *auth.Auth
	hub      *stream.Hub
	audit    *audit.Log
	log      *log.Logger
	certs    *certs.Store
	priv     *privAPI // root helper: device settings, USB gadget, LED
	redirect *redirect.Redirector
	enroll   *enroll.Store
	media    *vmedia.Store
	stream   *imgstream.Manager // images that stay in the browser; nil: not on this device
	// streamOnly: this model has no room for images, so never offer or take uploads
	streamOnly bool
	// inputMode describes the HDMI input ("1920×1080 at 60 Hz"), "" if unknown.
	inputMode func() string
	// updateTesting: a new version runs that skvm-update has not accepted yet; nil: not on this device
	updateTesting func() bool
	legal         *about.Legal
	typer         *hid.Typer // nil without a USB keyboard
	viewer        *viewer.Store
	bitrate       int // the video bitrate at 1080p60 that the qualities scale
	// setRelative adds or removes the relative mouse (USB reconnects).
	setRelative func(on bool) error
	// frontTouch: computers can be chosen on the front display (RM4PE)
	frontTouch bool
	// firmwareMu: one firmware upload or install at a time
	firmwareMu sync.Mutex
}

// staticHandler serves the embedded page. The files carry no modification
// time, so each gets a content-hash ETag and "no-cache": browsers keep a
// copy but check it on every load, and pick up a new firmware's page at once.
func staticHandler(static fs.FS) http.Handler {
	etags := map[string]string{}
	_ = fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, err := fs.ReadFile(static, p); err == nil {
				sum := sha256.Sum256(b)
				etags["/"+p] = `"` + hex.EncodeToString(sum[:12]) + `"`
			}
		}
		return nil
	})
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasSuffix(p, "/") {
			p += "index.html"
		}
		if tag, ok := etags[p]; ok {
			w.Header().Set("ETag", tag)
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func newServer(addr string, s *server) *http.Server {
	static, _ := fs.Sub(webFS, "web")

	mux := http.NewServeMux()
	mux.Handle("GET /", staticHandler(static))
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/logout", s.requireAuth(s.handleLogout))
	mux.HandleFunc("GET /api/status", s.requireAuth(s.handleStatus))
	mux.HandleFunc("POST /api/activity", s.requireAuth(s.handleActivity))
	mux.HandleFunc("POST /api/settings/session", s.requireAuth(s.handleSetSession))
	mux.HandleFunc("POST /api/webrtc", s.requireAuth(s.handleWebRTC))

	// Virtual media
	mux.HandleFunc("GET /api/type", s.requireAuth(s.handleTypeStatus))
	mux.HandleFunc("POST /api/type", s.requireAuth(s.handleType))
	mux.HandleFunc("POST /api/type/cancel", s.requireAuth(s.handleTypeCancel))
	mux.HandleFunc("POST /api/keys", s.requireAuth(s.handleKeys))
	mux.HandleFunc("GET /api/media", s.requireAuth(s.handleMedia))
	mux.HandleFunc("PUT /api/media/files/{name}", s.requireAuth(s.handleMediaUpload))
	mux.HandleFunc("DELETE /api/media/files/{name}", s.requireAuth(s.handleMediaDelete))
	mux.HandleFunc("POST /api/media/attach", s.requireAuth(s.handleMediaAttach))
	mux.HandleFunc("GET /api/media/stream", s.handleMediaStream) // checks the login itself
	mux.HandleFunc("POST /api/media/detach", s.requireAuth(s.handleMediaDetach))

	// Viewer settings: shortcuts, layout, quality, settings for each computer
	mux.HandleFunc("GET /api/viewer", s.requireAuth(s.handleViewer))
	mux.HandleFunc("POST /api/viewer", s.requireAuth(s.handleSetViewer))

	// Port switch (RM4PE)
	mux.HandleFunc("GET /api/switch", s.requireAuth(s.handleSwitch))
	mux.HandleFunc("POST /api/switch", s.requireAuth(s.handleSetSwitch))
	mux.HandleFunc("POST /api/switch/shown", s.requireAuth(s.handleSwitchShown))
	mux.HandleFunc("POST /api/wake", s.requireAuth(s.handleWake))

	// Settings, grouped as on the settings page.
	mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleSettings))
	mux.HandleFunc("POST /api/settings/network", s.requireAuth(s.handleSetNetwork))
	mux.HandleFunc("POST /api/settings/network/confirm", s.requireAuth(s.handleNetworkConfirm))
	mux.HandleFunc("POST /api/settings/network/revert", s.requireAuth(s.handleNetworkRevert))
	mux.HandleFunc("GET /api/settings/wifi", s.requireAuth(s.handleWifi))
	mux.HandleFunc("POST /api/settings/wifi", s.requireAuth(s.handleWifiJoin))
	mux.HandleFunc("POST /api/settings/wifi/scan", s.requireAuth(s.handleWifiScan))
	mux.HandleFunc("POST /api/settings/wifi/confirm", s.requireAuth(s.handleWifiConfirm))
	mux.HandleFunc("POST /api/settings/wifi/revert", s.requireAuth(s.handleWifiRevert))
	mux.HandleFunc("POST /api/settings/ntp", s.requireAuth(s.handleSetNTP))
	mux.HandleFunc("POST /api/settings/password", s.requireAuth(s.handlePassword))
	mux.HandleFunc("POST /api/settings/totp/begin", s.requireAuth(s.handleTOTPBegin))
	mux.HandleFunc("GET /api/settings/totp/qr.png", s.requireAuth(s.handleTOTPQR))
	mux.HandleFunc("POST /api/settings/totp/confirm", s.requireAuth(s.handleTOTPConfirm))
	mux.HandleFunc("POST /api/settings/totp/disable", s.requireAuth(s.handleTOTPDisable))
	mux.HandleFunc("POST /api/settings/tls/self-signed", s.requireAuth(s.handleTLSSelfSigned))
	mux.HandleFunc("POST /api/settings/tls/request", s.requireAuth(s.handleTLSRequest))
	mux.HandleFunc("POST /api/settings/tls/request/cancel", s.requireAuth(s.handleTLSCancel))
	mux.HandleFunc("POST /api/settings/tls/install", s.requireAuth(s.handleTLSInstall))
	mux.HandleFunc("POST /api/settings/http-redirect", s.requireAuth(s.handleHTTPRedirect))
	mux.HandleFunc("POST /api/settings/audio", s.requireAuth(s.handleSetAudio))
	mux.HandleFunc("POST /api/settings/display", s.requireAuth(s.handleSetDisplay))
	mux.HandleFunc("POST /api/settings/timezone", s.requireAuth(s.handleSetTimezone))
	mux.HandleFunc("POST /api/settings/screen", s.requireAuth(s.handleSetScreen))
	mux.HandleFunc("POST /api/settings/led", s.requireAuth(s.handleSetLED))
	mux.HandleFunc("POST /api/settings/restart", s.requireAuth(s.handleRestart))
	mux.HandleFunc("POST /api/settings/computers", s.requireAuth(s.handleSetComputers))
	mux.HandleFunc("POST /api/settings/button", s.requireAuth(s.handleSetButton))
	mux.HandleFunc("POST /api/settings/lock/pin", s.requireAuth(s.handleLockPIN))
	mux.HandleFunc("POST /api/settings/lock/off", s.requireAuth(s.handleLockOff))
	mux.HandleFunc("POST /api/settings/lock/timeout", s.requireAuth(s.handleLockTimeout))
	mux.HandleFunc("POST /api/settings/lock/now", s.requireAuth(s.handleLockNow))
	mux.HandleFunc("POST /api/settings/reset", s.requireAuth(s.handleReset))
	mux.HandleFunc("PUT /api/settings/firmware", s.requireAuth(s.handleFirmwareUpload))
	mux.HandleFunc("POST /api/settings/firmware/install", s.requireAuth(s.handleFirmwareInstall))
	mux.HandleFunc("POST /api/settings/firmware/discard", s.requireAuth(s.handleFirmwareDiscard))
	mux.HandleFunc("GET /api/about", s.requireAuth(s.handleAbout))
	mux.HandleFunc("GET /api/about/text/{id}", s.requireAuth(s.handleAboutText))
	mux.HandleFunc("POST /api/settings/ssh/auth", s.requireAuth(s.handleSSHAuth))
	mux.HandleFunc("POST /api/settings/ssh/keys/add", s.requireAuth(s.handleSSHKeysAdd))
	mux.HandleFunc("POST /api/settings/ssh/keys/remove", s.requireAuth(s.handleSSHKeyRemove))
	mux.HandleFunc("POST /api/settings/ssh/root-password", s.requireAuth(s.handleRootPassword))
	mux.HandleFunc("GET /api/confirm/{id}", s.requireAuth(s.handleConfirmStatus))
	mux.HandleFunc("POST /api/confirm/{id}/cancel", s.requireAuth(s.handleConfirmCancel))
	mux.HandleFunc("GET /api/audit", s.requireAuth(s.handleAudit))

	return &http.Server{
		Addr:              addr,
		Handler:           securityHeaders(sameOrigin(mux)),
		TLSConfig:         s.certs.TLSConfig(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(s.log.Writer(), "", 0),
	}
}

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
	"media-src 'self' blob:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin rejects state-changing requests that are not from our own page:
// they must carry the custom header (which a cross-site form cannot set
// without a CORS preflight we never grant) and, if present, a matching Origin.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("X-Requested-With") != "skvm" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if o := r.Header.Get("Origin"); o != "" && o != "https://"+r.Host {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) token(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *server) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return authed(s.auth, s.token, h, func(w http.ResponseWriter) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
	})
}

// handleActivity is asked for while somebody uses the page.
func (s *server) handleActivity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSetSession sets after how long without activity a session ends.
func (s *server) handleSetSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.auth.SetIdleMinutes(req.Minutes); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("settings_session", clientAddr(r), fmt.Sprintf("logged out after %d minutes without activity", req.Minutes))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

// credentialError reports a failed re-authentication the same way login does.
func (s *server) credentialError(w http.ResponseWriter, r *http.Request, err error, event string) {
	addr := clientAddr(r)
	switch {
	case errors.Is(err, auth.ErrThrottled):
		s.audit.Record("login_throttled", addr, event)
		writeErr(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, auth.ErrClockNotSet):
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, auth.ErrBadLogin):
		s.audit.Record(event+"_failed", addr, "wrong credentials")
		msg := "wrong password"
		if s.auth.TOTPEnabled() {
			msg = "wrong password or code"
		}
		writeErr(w, http.StatusForbidden, msg)
	default:
		writeErr(w, http.StatusBadRequest, err.Error())
	}
}

func (s *server) handleSession(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"authenticated": s.auth.Valid(s.token(r)),
		"passwordSet":   s.auth.PasswordSet(),
		"totp":          s.auth.TOTPEnabled(),
	}
	if left := s.auth.Remaining(s.token(r)); left > 0 {
		resp["idleSeconds"] = int(left.Seconds())
	}
	if left := s.auth.SetupRemaining(); left > 0 {
		resp["setupSeconds"] = int(left.Seconds())
	}
	// While a new version is still being tested after its restart, the page
	// that installed it waits, logged out.
	if s.updateTesting != nil && s.updateTesting() {
		resp["updateTesting"] = true
	}
	// A pending network change must be visible right after logging in at
	// the new address, so it can be confirmed there.
	if resp["authenticated"] == true {
		if p, dl := s.priv.NetPending(); p != nil {
			resp["networkPending"] = map[string]any{"deadline": dl}
		} else if w := s.priv.Wifi(); w.Trial != "" {
			resp["networkPending"] = map[string]any{"deadline": w.Deadline}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	addr := clientAddr(r)
	tok, err := s.auth.Login(addr, req.Password, req.Code)
	switch {
	case err == nil:
		s.audit.Record("login_ok", addr, "")
		// The same browser again, after its session idled out: an image it
		// still provides belongs to the new session, and the old one is over.
		if old := s.token(r); s.auth.Attached(old) {
			if s.stream != nil {
				s.stream.Adopt(old, tok)
			}
			s.auth.Logout(old)
		}
	case errors.Is(err, auth.ErrThrottled):
		s.audit.Record("login_throttled", addr, "")
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, auth.ErrNoPassword), errors.Is(err, auth.ErrClockNotSet):
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	case errors.Is(err, auth.ErrBadLogin):
		s.audit.Record("login_failed", addr, "")
		msg := "wrong password"
		if s.auth.TOTPEnabled() {
			msg = "wrong password or code"
		}
		writeErr(w, http.StatusUnauthorized, msg)
		return
	default:
		s.log.Printf("login: %v", err)
		writeErr(w, http.StatusInternalServerError, "login unavailable")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSetup creates the admin password during the setup window (see
// auth.Setup). It is the only state-changing request that needs no login.
func (s *server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	addr := clientAddr(r)
	tok, err := s.auth.Setup(req.Password)
	switch {
	case err == nil:
	case errors.Is(err, auth.ErrAlreadySet), errors.Is(err, auth.ErrSetupClosed):
		writeErr(w, http.StatusConflict, err.Error())
		return
	default:
		if auth.ValidatePassword(req.Password) != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.log.Printf("setup: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not save the password")
		return
	}
	s.audit.Record("setup_completed", addr, "admin password created in the setup window")
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Logout(s.token(r))
	s.enroll.Drop(s.token(r))
	s.audit.Record("logout", clientAddr(r), "")
	s.hub.CheckSessions() // this session's video and keyboard end too
	s.endStreams()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st := map[string]any{"video": s.hub.Status(), "audio": s.hub.AudioStatus(),
		"viewers": s.hub.Viewers()}
	// RM4PE: the port selector follows which ports have a computer.
	if sw, err := s.switchState(); err != nil {
		s.log.Printf("port switch: %v", err)
	} else if sw.Present {
		st["switch"] = sw
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) handleWebRTC(w http.ResponseWriter, r *http.Request) {
	var offer webrtc.SessionDescription
	if !readJSON(w, r, 64<<10, &offer) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// The stream lives only as long as this login session (stream.Hub).
	tok := s.token(r)
	answer, err := s.hub.Answer(ctx, offer, clientAddr(r), func() bool { return s.auth.Valid(tok) })
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, stream.ErrBusy) {
			code = http.StatusServiceUnavailable
		}
		s.log.Printf("webrtc from %s: %v", clientAddr(r), err)
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.audit.Recent(200))
}

func (s *server) handleSettings(w http.ResponseWriter, r *http.Request) {
	custom, servers, defaults := s.priv.NTP()
	netw := map[string]any{"saved": s.priv.NetSaved(), "status": s.priv.CurrentStatus()}
	if p, dl := s.priv.NetPending(); p != nil {
		netw["pending"] = p
		netw["deadline"] = dl
	}
	ci := s.certs.Info()
	writeJSON(w, http.StatusOK, map[string]any{
		"network": netw,
		"wifi":    s.priv.Wifi(),
		"time": map[string]any{
			"ntp":      map[string]any{"custom": custom, "servers": servers, "defaults": defaults},
			"sync":     s.priv.TimeSync(),
			"now":      time.Now().UTC(),
			"timezone": s.priv.Timezone(),
		},
		"security": map[string]any{
			"totp":         s.auth.TOTPEnabled(),
			"certificate":  ci,
			"uncovered":    s.certs.Missing(certs.DefaultNames()),
			"httpRedirect": s.redirect.Enabled(),
			"idleMinutes":  s.auth.IdleMinutes(),
			"idleChoices":  auth.IdleChoices,
			"ssh":          s.priv.SSH(),
		},
		"video": map[string]any{
			"input":       s.inputMode(),
			"stream":      s.hub.Status(),
			"audio":       s.priv.AudioEnabled(),
			"audioStatus": s.hub.AudioStatus(),
			"viewers":     s.hub.Viewers(),
			"display":     s.priv.Display(),
		},
		"system":   s.priv.System(),
		"firmware": s.firmwareInfo(),
		"led":      s.priv.LED(),
		"button":   s.priv.Button(),
		"lock":     s.priv.Lock(),
		"names":    s.priv.SwitchNames(),
		"screen":   s.priv.Screen(),
	})
}

// ---- network ----

func (s *server) handleSetNetwork(w http.ResponseWriter, r *http.Request) {
	var n settings.Network
	if !readJSON(w, r, 4<<10, &n) {
		return
	}
	trial, err := s.priv.NetApply(n)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	detail := n.Hostname + " " + n.Mode
	if n.Mode == "static" {
		detail += " " + n.Address + " gw " + n.Gateway
	}
	if len(n.DNS) > 0 {
		detail += " dns " + strings.Join(n.DNS, ",")
	}
	if trial {
		detail += " (trial)"
	}
	s.audit.Record("settings_network", clientAddr(r), detail)
	resp := map[string]any{"trial": trial}
	if trial {
		_, dl := s.priv.NetPending()
		resp["deadline"] = dl
		resp["timeout"] = int(settings.TrialTimeout.Seconds())
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) handleNetworkConfirm(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.NetConfirm(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.audit.Record("network_confirmed", clientAddr(r), "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleNetworkRevert(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.NetRevert(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- Wi-Fi (RMQ1) ----

func (s *server) handleWifi(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.priv.Wifi())
}

func (s *server) handleWifiScan(w http.ResponseWriter, r *http.Request) {
	l, err := s.priv.WifiScan()
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"networks": l})
}

// handleWifiJoin starts joining a network; it has to be confirmed over the
// new network, like an address change.
func (s *server) handleWifiJoin(w http.ResponseWriter, r *http.Request) {
	var c wifi.Config
	if !readJSON(w, r, 4<<10, &c) {
		return
	}
	if err := s.priv.WifiJoin(c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("settings_wifi", clientAddr(r), wifi.Name(c.SSID)+" ("+string(c.Security)+") (trial)")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleWifiConfirm(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.WifiConfirm(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.audit.Record("wifi_confirmed", clientAddr(r), "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleWifiRevert(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.WifiRevert(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- time ----

func (s *server) handleSetNTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Servers []settings.NTPServer `json:"servers"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.priv.SetNTP(req.Servers); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var hosts []string
	for _, sv := range req.Servers {
		hosts = append(hosts, sv.Host)
	}
	detail := "defaults"
	if len(hosts) > 0 {
		detail = strings.Join(hosts, ",")
	}
	s.audit.Record("settings_ntp", clientAddr(r), detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- security: password and two-factor ----

func (s *server) handlePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		Code    string `json:"code"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := auth.ValidatePassword(req.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.auth.ChangePassword(clientAddr(r), req.Current, req.Code, req.New, s.token(r)); err != nil {
		s.credentialError(w, r, err, "password_change")
		return
	}
	s.audit.Record("password_changed", clientAddr(r), "via web; other sessions ended")
	s.hub.CheckSessions() // and their video and keyboard
	s.endStreams()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleTOTPBegin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if s.auth.TOTPEnabled() {
		writeErr(w, http.StatusConflict, "two-factor login is already on")
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.Password, ""); err != nil {
		s.credentialError(w, r, err, "totp_enable")
		return
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create a secret")
		return
	}
	s.enroll.Put(s.token(r), secret)
	host := s.priv.CurrentStatus().Hostname
	writeJSON(w, http.StatusOK, map[string]string{"secret": secret, "uri": auth.TOTPURI(secret, "admin@"+host)})
}

func (s *server) handleTOTPQR(w http.ResponseWriter, r *http.Request) {
	secret := s.enroll.Get(s.token(r))
	if secret == "" {
		http.NotFound(w, r)
		return
	}
	png, err := enroll.QRPNG(auth.TOTPURI(secret, "admin@"+s.priv.CurrentStatus().Hostname))
	if err != nil {
		http.Error(w, "qr", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (s *server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	secret := s.enroll.Get(s.token(r))
	if secret == "" {
		writeErr(w, http.StatusConflict, "start again: the setup expired")
		return
	}
	if !auth.VerifyTOTP(secret, strings.TrimSpace(req.Code)) {
		writeErr(w, http.StatusBadRequest, "that code does not match; check the app and the KVM's clock")
		return
	}
	if err := auth.SetTOTP(s.auth.Dir(), secret); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.enroll.Drop(s.token(r))
	s.audit.Record("totp_enabled", clientAddr(r), "via web")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.Password, req.Code); err != nil {
		s.credentialError(w, r, err, "totp_disable")
		return
	}
	if err := auth.SetTOTP(s.auth.Dir(), ""); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit.Record("totp_disabled", clientAddr(r), "via web")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- security: HTTPS ----

type namesReq struct {
	Names []string `json:"names"`
}

func (s *server) handleTLSSelfSigned(w http.ResponseWriter, r *http.Request) {
	var req namesReq
	if !readJSON(w, r, 8<<10, &req) {
		return
	}
	names := req.Names
	if len(names) == 0 {
		names = nil // device defaults
	}
	if err := s.certs.SelfSign(names); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	inf := s.certs.Info()
	s.audit.Record("tls_self_signed", clientAddr(r), strings.Join(inf.Names, ",")+" sha256 "+inf.Fingerprint)
	writeJSON(w, http.StatusOK, inf)
}

func (s *server) handleTLSRequest(w http.ResponseWriter, r *http.Request) {
	var req namesReq
	if !readJSON(w, r, 8<<10, &req) {
		return
	}
	csr, err := s.certs.CreateRequest(req.Names)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("tls_request", clientAddr(r), strings.Join(req.Names, ","))
	writeJSON(w, http.StatusOK, map[string]string{"csr": string(csr)})
}

func (s *server) handleTLSCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.certs.CancelRequest(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleTLSInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Certificate string `json:"certificate"`
		Key         string `json:"key"`
	}
	if !readJSON(w, r, 160<<10, &req) {
		return
	}
	inf, err := s.certs.Install([]byte(req.Certificate), []byte(req.Key))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("tls_installed", clientAddr(r), inf.Subject+" sha256 "+inf.Fingerprint)
	writeJSON(w, http.StatusOK, inf)
}

func (s *server) handleHTTPRedirect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.redirect.Set(req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	state := "off"
	if req.Enabled {
		state = "on"
	}
	s.audit.Record("settings_http_redirect", clientAddr(r), state)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- video & audio ----

func (s *server) handleSetAudio(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.priv.SetAudio(req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	state := "off"
	if req.Enabled {
		state = "on"
	}
	s.audit.Record("settings_audio", clientAddr(r), state)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleSetLED(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.priv.SetLED(req.Enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	state := "off"
	if req.Enabled {
		state = "on"
	}
	s.audit.Record("settings_led", clientAddr(r), state)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- viewer settings ----

// handleViewer returns the viewer settings and the choices for them.
func (s *server) handleViewer(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":      s.viewer.Get(),
		"layouts":       hid.Layouts(),
		"qualities":     viewer.Qualities(s.bitrate),
		"max_shortcuts": viewer.MaxShortcuts,
	})
}

// handleSetViewer saves the parts it is sent. The audit log records which
// parts changed, not the names or key combinations.
func (s *server) handleSetViewer(w http.ResponseWriter, r *http.Request) {
	var req viewer.Change
	if !readJSON(w, r, 32<<10, &req) {
		return
	}
	before := s.viewer.Get().Relative
	changed, err := s.viewer.Update(req)
	var se *viewer.SaveError
	switch {
	case errors.As(err, &se):
		s.log.Print(err)
		writeErr(w, http.StatusInternalServerError, "the settings could not be saved")
		return
	case err != nil:
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if slices.Contains(changed, "relative mouse") {
		if err := s.setRelative(s.viewer.AnyRelative()); err != nil {
			s.log.Printf("relative mouse: %v", err)
			_, _ = s.viewer.Update(viewer.Change{Relative: &before})
			writeErr(w, http.StatusInternalServerError, "the mouse could not be changed: "+err.Error())
			return
		}
	}
	if len(changed) > 0 {
		s.audit.Record("settings_viewer", clientAddr(r), strings.Join(changed, ", "))
	}
	if slices.Contains(changed, "quality") {
		s.hub.Reopen()
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.viewer.Get()})
}

func (s *server) handleSetButton(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Switch bool `json:"switch"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.priv.SetButtonSwitch(req.Switch); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	state := "a tap does nothing"
	if req.Switch {
		state = "a tap changes computers"
	}
	s.audit.Record("settings_button", clientAddr(r), state)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- PIN lock (skvmd/pinlock) ----

// lockRequest changes the lock. It needs the web password as well as the PIN
// on the device: a browser that was left logged in isn't enough to have
// someone type a new PIN.
type lockRequest struct {
	PIN         string `json:"pin"`
	WebPassword string `json:"webPassword"`
	Code        string `json:"code"`
}

// handleLockPIN turns the lock on or changes its PIN, once the PIN has been
// typed on the device. The PIN is never logged.
func (s *server) handleLockPIN(w http.ResponseWriter, r *http.Request) {
	var req lockRequest
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	// Before the authenticator code, which works only once.
	if err := settings.CheckPIN(req.PIN); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "lock_pin")
		return
	}
	s.requestConfirm(w, r, confirmArgs{Op: "lock.set", PIN: req.PIN})
}

func (s *server) handleLockOff(w http.ResponseWriter, r *http.Request) {
	var req lockRequest
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "lock_off")
		return
	}
	s.requestConfirm(w, r, confirmArgs{Op: "lock.off"})
}

func (s *server) handleLockTimeout(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Minutes int `json:"minutes"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.priv.SetLockTimeout(req.Minutes); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	detail := "the device doesn't lock by itself"
	if req.Minutes > 0 {
		detail = fmt.Sprintf("the device locks after %d minutes", req.Minutes)
	}
	s.audit.Record("settings_lock", clientAddr(r), detail)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleLockNow(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.LockNow(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("lock_requested", clientAddr(r), "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// reportViewers tells the root helper how many watch, at once when
// that changes and well within pinlock.Lease while it lasts.
func (s *server) reportViewers() {
	var last int
	var sent time.Time
	for range time.Tick(200 * time.Millisecond) {
		n := s.hub.Viewers()
		if n == last && (n == 0 || time.Since(sent) < pinlock.Lease/4) {
			continue
		}
		if err := s.priv.ReportViewers(n); err != nil {
			time.Sleep(time.Second) // privd is restarting
			continue
		}
		last, sent = n, time.Now()
	}
}

// handleSetComputers names the computers on the port switch.
func (s *server) handleSetComputers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names []string `json:"names"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.priv.SetSwitchNames(req.Names); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	names := s.priv.SwitchNames()
	labels := make([]string, len(names))
	for i := range names {
		labels[i] = portLabel(names, i+1)
	}
	s.audit.Record("settings_computers", clientAddr(r), strings.Join(labels, ", "))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "names": names})
}

// ---- port switch (RM4PE) ----

// switchState is the port switch with the computers' names.
func (s *server) switchState() (settings.SwitchState, error) {
	st, err := settings.Switch()
	if err == nil && st.Present {
		st.Names = s.priv.SwitchNames()
	}
	return st, err
}

// inputHold is how long viewers' keys and clicks, pastes and combinations
// stay blocked after a switch: until a viewer can see that it is another
// computer.
const inputHold = 2 * time.Second

// switchTo connects the screen, keyboard and mouse to another computer. A
// paste or key combination still being typed ends first, so the rest of it
// doesn't go to the new computer.
func (s *server) switchTo(port int) (redetect bool, err error) {
	if s.typer != nil {
		s.typer.Stop()
		defer s.typer.Resume(inputHold)
	}
	s.hub.Switching(true)
	defer s.hub.Switching(false)
	start := time.Now()
	redetect, err = s.priv.SetSwitchPort(port)
	s.log.Printf("switch: to port %d, done in %d ms, display data loaded %t", port, time.Since(start).Milliseconds(), redetect)
	return redetect, err
}

// followButton makes the switches chosen with the button on the device.
func (s *server) followButton() {
	for {
		port, err := s.priv.WaitSwitch()
		if err != nil {
			time.Sleep(time.Second) // privd is restarting
			continue
		}
		if port == 0 {
			continue
		}
		if _, err := s.switchTo(port); err != nil {
			s.log.Printf("port switch: %v", err)
			continue
		}
		s.audit.Record("port_switched", "", portByButton(s.priv.SwitchNames(), port))
	}
}

func (s *server) handleSwitch(w http.ResponseWriter, r *http.Request) {
	st, err := s.switchState()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) handleSetSwitch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port int `json:"port"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if req.Port < 1 || req.Port > settings.SwitchPorts {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("port must be 1 to %d", settings.SwitchPorts))
		return
	}
	redetect, err := s.switchTo(req.Port)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit.Record("port_switched", clientAddr(r), portLabel(s.priv.SwitchNames(), req.Port))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "redetect": redetect})
}

// handleSwitchShown logs how long a switch took in the browser, in
// milliseconds from the click (or from when the page noticed a switch made
// elsewhere). 0: the browser can't tell, or it didn't happen.
func (s *server) handleSwitchShown(w http.ResponseWriter, r *http.Request) {
	var t struct {
		Port     int  `json:"port"`
		Clicked  bool `json:"clicked"`
		Reply    int  `json:"reply"`    // the KVM said that it had switched
		Received int  `json:"received"` // the first picture arrived
		Shown    int  `json:"shown"`    // it was on the screen
		Bright   int  `json:"bright"`   // the first one that wasn't black
	}
	if !readJSON(w, r, 1<<10, &t) {
		return
	}
	const most = 60_000
	bad := t.Port < 1 || t.Port > settings.SwitchPorts
	for _, ms := range []int{t.Reply, t.Received, t.Shown, t.Bright} {
		bad = bad || ms < 0 || ms > most
	}
	if bad {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	s.log.Printf("switch: page: port %d, clicked %t, reply %d ms, picture received %d ms, shown %d ms, not black %d ms",
		t.Port, t.Clicked, t.Reply, t.Received, t.Shown, t.Bright)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// followFront switches to the computers chosen on the front display. privd
// offers a choice only while the owner has turned that on.
func (s *server) followFront() {
	failed := false
	for {
		port, err := s.priv.ScreenPick()
		if err == nil && port != 0 {
			if _, err = s.switchTo(port); err == nil {
				s.audit.Record("port_switched", "", portLabel(s.priv.SwitchNames(), port)+", on the front display")
			}
		}
		if err != nil {
			if !failed {
				s.log.Printf("front display: %v", err)
			}
			time.Sleep(2 * time.Second)
		}
		failed = err != nil
	}
}

// moveNames takes over the names that versions up to v0.1.2-48 kept with the
// viewer's settings, once.
func (s *server) moveNames() {
	old := s.viewer.OldNames()
	names := s.priv.SwitchNames()
	if len(old) == 0 || len(names) == 0 {
		return
	}
	if slices.ContainsFunc(names, func(n string) bool { return n != "" }) {
		old = nil // there are newer ones
	}
	// One at a time, so a name that isn't allowed any more doesn't take the
	// others with it.
	for i := range names {
		if i >= len(old) || old[i] == "" {
			continue
		}
		names[i] = old[i]
		if err := s.priv.SetSwitchNames(names); err != nil {
			s.log.Printf("the name of computer %d: %v", i+1, err)
			names[i] = ""
		}
	}
	if err := s.viewer.NamesMoved(); err != nil {
		s.log.Print(err)
	}
}

// handleWake sends the Wake-on-LAN packets for the computer on a port. The
// address always comes from the saved settings, never from the request.
func (s *server) handleWake(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port int `json:"port"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	mac := s.viewer.WakeMAC(req.Port)
	if mac == "" {
		writeErr(w, http.StatusBadRequest, "no MAC address is saved for this computer")
		return
	}
	if err := wol.Send(r.Context(), settings.NetInterface(), mac); err != nil {
		s.log.Printf("wake-on-lan: %v", err)
		writeErr(w, http.StatusInternalServerError, "the wake signal could not be sent")
		return
	}
	s.audit.Record("wake_on_lan", clientAddr(r), fmt.Sprintf("port %d, %s", req.Port, mac))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- video: display mode (EDID) ----

func (s *server) handleSetDisplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port int    `json:"port"`
		Mode string `json:"mode"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if !settings.ValidMode(req.Mode) {
		writeErr(w, http.StatusBadRequest, "unknown display mode")
		return
	}
	redetect, err := s.priv.SetDisplayMode(req.Port, req.Mode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("settings_display", clientAddr(r), fmt.Sprintf("computer %d: %s", req.Port, req.Mode))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "redetect": redetect})
}

// ---- time zone ----

func (s *server) handleSetTimezone(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Zone string `json:"zone"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.priv.SetTimezone(req.Zone); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("settings_timezone", clientAddr(r), req.Zone)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- front display (RM4PE) ----

func (s *server) handleSetScreen(w http.ResponseWriter, r *http.Request) {
	var c settings.ScreenConfig
	if !readJSON(w, r, 4<<10, &c) {
		return
	}
	if err := c.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.priv.SetScreen(c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	periods := make([]string, len(c.Dim))
	for i, p := range c.Dim {
		periods[i] = fmt.Sprintf("%s-%s %d%%", p.From, p.To, p.Level)
	}
	onOff := map[bool]string{true: "on", false: "off"}
	s.audit.Record("settings_screen", clientAddr(r), fmt.Sprintf("time %s, date %s, brightness %d%%, rotation %d°, off after: %s, dim [%s], touch to switch %s, scrambled PIN keys %s",
		c.TimeFormat, c.DateFormat, c.Brightness, c.Rotation, settings.TimeoutText(c.OffAfter), strings.Join(periods, ", "), onOff[c.TouchSwitch], onOff[c.ScramblePIN]))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- about ----

func (s *server) handleAbout(w http.ResponseWriter, r *http.Request) {
	sys := s.priv.System()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    sys.Version,
		"copyright":  about.Copyright,
		"license":    about.License,
		"sourceURL":  about.SourceURL,
		"supportURL": about.SupportURL,
		"components": s.legal.Items,
	})
}

func (s *server) handleAboutText(w http.ResponseWriter, r *http.Request) {
	b, err := s.legal.Text(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such license text")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(b)
}

// ---- security: SSH ----

// handleRestart restarts the device (privd does it, unless an update is in
// progress). Settings are kept; sessions end.
func (s *server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.Restart(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	s.audit.Record("restart", clientAddr(r), "from the web page")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleReset deletes every setting and restarts the device into first-run
// setup (privd does it). Needs the password (and code) again.
func (s *server) handleReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WebPassword string `json:"webPassword"`
		Code        string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "settings_reset")
		return
	}
	// privd resets (and restarts) only after a press of the reset button.
	s.requestConfirm(w, r, confirmArgs{Op: "settings.reset"})
}

// requestConfirm hands a root-level change to privd, which holds it until
// the reset button on the device is pressed (skvmd/confirm), and tells the
// page to wait for that: 202 with the change's status.
func (s *server) requestConfirm(w http.ResponseWriter, r *http.Request, a confirmArgs) {
	a.From = clientAddr(r)
	st, err := s.priv.RequestConfirm(a)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"confirm": st})
}

func (s *server) handleConfirmStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.priv.ConfirmStatus(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) handleConfirmCancel(w http.ResponseWriter, r *http.Request) {
	if err := s.priv.ConfirmCancel(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleSSHAuth(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled       bool   `json:"enabled"`
		PasswordLogin bool   `json:"passwordLogin"`
		KeyLogin      bool   `json:"keyLogin"`
		WebPassword   string `json:"webPassword"`
		Code          string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "ssh_auth")
		return
	}
	// Turning SSH on or allowing password login gives root access: privd
	// does it only after a press of the reset button.
	if cur := s.priv.SSH(); (req.Enabled && !cur.Enabled) || (req.PasswordLogin && !cur.PasswordAuth) {
		s.requestConfirm(w, r, confirmArgs{Op: "ssh.auth", Enabled: req.Enabled,
			Password: req.PasswordLogin, Pubkey: req.KeyLogin})
		return
	}
	// Turning off: stop SSH first. Turning on: set the methods first, so
	// SSH only starts with a way to log in.
	if !req.Enabled {
		if err := s.priv.SetSSHEnabled(false); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := s.priv.SetSSHAuth(req.PasswordLogin, req.KeyLogin); err != nil {
		if !req.Enabled { // SSH is off all the same: record it and say so
			s.audit.Record("settings_ssh_auth", clientAddr(r), "SSH off; login methods not changed: "+err.Error())
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "note": "The login methods were not changed: " + err.Error() + "."})
			return
		}
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enabled {
		if err := s.priv.SetSSHEnabled(true); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	onOff := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	s.audit.Record("settings_ssh_auth", clientAddr(r), "SSH "+onOff(req.Enabled)+"; password "+onOff(req.PasswordLogin)+", keys "+onOff(req.KeyLogin))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSSHKeysAdd authorizes more SSH keys; handleSSHKeyRemove stops
// authorizing one. Both need the web password (and code) again.
func (s *server) handleSSHKeysAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys        string `json:"keys"`
		WebPassword string `json:"webPassword"`
		Code        string `json:"code"`
	}
	if !readJSON(w, r, 80<<10, &req) {
		return
	}
	if _, _, err := settings.ParseKeys(req.Keys); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "ssh_keys")
		return
	}
	// A new key gives root access: privd adds it only after a press of the
	// reset button (and logs it).
	s.requestConfirm(w, r, confirmArgs{Op: "ssh.keys.add", Text: req.Keys})
}

func (s *server) handleSSHKeyRemove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fingerprint string `json:"fingerprint"`
		WebPassword string `json:"webPassword"`
		Code        string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "ssh_keys")
		return
	}
	gone, err := s.priv.RemoveSSHKey(req.Fingerprint)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("ssh_key_removed", clientAddr(r), gone.Fingerprint+" "+gone.Comment)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleRootPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		Code    string `json:"code"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := settings.ValidateRootPassword(req.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.auth.Verify(clientAddr(r), req.Current, req.Code); err != nil {
		s.credentialError(w, r, err, "root_password_change")
		return
	}
	// privd sets it only after a press of the reset button (and logs it).
	s.requestConfirm(w, r, confirmArgs{Op: "ssh.rootpw", RootPassword: req.New})
}

// ---- virtual media ----

func (s *server) handleMedia(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"available": s.media.Available(), "attached": s.media.Attached(),
		"uploading": s.media.Uploading()}
	if list, err := s.media.List(); err == nil {
		resp["images"] = list
	} else {
		resp["images"] = []vmedia.Image{}
	}
	if sp, err := s.media.Space(); err == nil {
		resp["space"] = sp
	}
	resp["streaming"] = s.streamOnly
	if s.streamOnly {
		resp["available"] = s.stream != nil
	}
	if s.stream != nil {
		resp["stream"] = s.stream.Status(s.token(r))
	}
	writeJSON(w, http.StatusOK, resp)
}

func mediaErrCode(err error) int {
	switch {
	case errors.Is(err, vmedia.ErrBusy), errors.Is(err, vmedia.ErrExists), errors.Is(err, vmedia.ErrAttached):
		return http.StatusConflict
	case errors.Is(err, vmedia.ErrNoSpace):
		return http.StatusInsufficientStorage
	case errors.Is(err, vmedia.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, vmedia.ErrUnavailable):
		return http.StatusServiceUnavailable
	}
	return http.StatusBadRequest
}

func (s *server) handleMediaUpload(w http.ResponseWriter, r *http.Request) {
	if s.streamOnly {
		writeErr(w, http.StatusNotFound, "this device does not store images")
		return
	}
	name := r.PathValue("name")
	if err := vmedia.ValidName(name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.ContentLength <= 0 {
		writeErr(w, http.StatusLengthRequired, "upload size unknown")
		return
	}
	// Large images take a while: lift the server's short timeouts for this
	// request only.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(12 * time.Hour))
	_ = rc.SetWriteDeadline(time.Now().Add(12 * time.Hour))
	start := time.Now()
	if err := s.media.Upload(name, r.ContentLength, r.Body); err != nil {
		s.log.Printf("media upload %q from %s: %v", name, clientAddr(r), err)
		writeErr(w, mediaErrCode(err), err.Error())
		return
	}
	s.audit.Record("media_uploaded", clientAddr(r),
		fmt.Sprintf("%s (%d bytes, %s)", name, r.ContentLength, time.Since(start).Round(time.Second)))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleMediaDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.media.Delete(name); err != nil {
		writeErr(w, mediaErrCode(err), err.Error())
		return
	}
	s.audit.Record("media_deleted", clientAddr(r), name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- typing pasted text ----

func (s *server) handleTypeStatus(w http.ResponseWriter, r *http.Request) {
	if s.typer == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"unavailable": true})
		return
	}
	writeJSON(w, http.StatusOK, s.typer.Status())
}

// handleType types text on the managed computer. The audit log records the
// length only: pasted text is often a password.
func (s *server) handleType(w http.ResponseWriter, r *http.Request) {
	if s.typer == nil {
		writeErr(w, http.StatusServiceUnavailable, "the USB keyboard is not available")
		return
	}
	var req struct {
		Text   string `json:"text"`
		Layout string `json:"layout"` // "" for the saved one
		Slow   bool   `json:"slow"`
	}
	if !readJSON(w, r, 8*hid.MaxTypeLen+1024, &req) {
		return
	}
	if req.Layout == "" {
		req.Layout = s.viewer.Get().Layout
	}
	addr := clientAddr(r)
	total, err := s.typer.Start(req.Text, req.Layout, req.Slow, func(st hid.TypeStatus) {
		switch {
		case st.Cancelled:
			s.audit.Record("paste_cancelled", addr, fmt.Sprintf("after %d of %d characters", st.Done, st.Total))
		case st.Error != "":
			s.audit.Record("paste_failed", addr, fmt.Sprintf("after %d of %d characters: %s", st.Done, st.Total, st.Error))
		}
	})
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, hid.ErrBusy) || errors.Is(err, hid.ErrSwitching) {
			code = http.StatusConflict
		}
		writeErr(w, code, err.Error())
		return
	}
	s.audit.Record("paste_typed", addr, fmt.Sprintf("%d characters", total))
	writeJSON(w, http.StatusAccepted, s.typer.Status())
}

// handleKeys presses a key combination the browser or the viewer's own
// computer would otherwise keep (Ctrl+Alt+Delete, Alt+Tab, the Windows key).
// Like live keystrokes, combinations are not audited.
func (s *server) handleKeys(w http.ResponseWriter, r *http.Request) {
	if s.typer == nil {
		writeErr(w, http.StatusServiceUnavailable, "the USB keyboard is not available")
		return
	}
	var req struct {
		Keys []int `json:"keys"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	usages := make([]byte, 0, len(req.Keys))
	for _, k := range req.Keys {
		if k < 0 || k > 0xff {
			writeErr(w, http.StatusBadRequest, "bad key")
			return
		}
		usages = append(usages, byte(k))
	}
	if err := s.typer.Combo(usages); err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, hid.ErrBusy), errors.Is(err, hid.ErrSwitching):
			code = http.StatusConflict
		case hid.ValidCombo(usages) == nil:
			code = http.StatusServiceUnavailable // the computer isn't reading input
		}
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleTypeCancel(w http.ResponseWriter, r *http.Request) {
	if s.typer != nil {
		s.typer.Cancel()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleMediaAttach(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, 1<<10, &req) {
		return
	}
	if err := s.media.Attach(req.Name); err != nil {
		s.log.Printf("media attach %q: %v", req.Name, err)
		writeErr(w, mediaErrCode(err), err.Error())
		return
	}
	kind := "USB disk (read-only)"
	if vmedia.IsCDROM(req.Name) {
		kind = "CD-ROM (read-only)"
	}
	s.audit.Record("media_attached", clientAddr(r), req.Name+" as "+kind)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleMediaDetach(w http.ResponseWriter, r *http.Request) {
	if s.stream != nil {
		name, err := s.stream.Eject()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if name != "" {
			s.audit.Record("media_detached", clientAddr(r), name)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	name := s.media.Attached()
	if err := s.media.Detach(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit.Record("media_detached", clientAddr(r), name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
