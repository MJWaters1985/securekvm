// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"skvmd/audit"
	"skvmd/auth"
	"skvmd/settings"
	"skvmd/stream"
)

//go:embed web
var webFS embed.FS

var errServerClosed = http.ErrServerClosed

const sessionCookie = "skvm_session"

type server struct {
	auth  *auth.Auth
	hub   *stream.Hub
	audit *audit.Log
	log   *log.Logger
}

func newServer(addr string, tlsCfg *tls.Config, a *auth.Auth, hub *stream.Hub, al *audit.Log, logger *log.Logger) *http.Server {
	s := &server{auth: a, hub: hub, audit: al, log: logger}
	static, _ := fs.Sub(webFS, "web")

	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(static)))
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.requireAuth(s.handleLogout))
	mux.HandleFunc("GET /api/status", s.requireAuth(s.handleStatus))
	mux.HandleFunc("POST /api/webrtc", s.requireAuth(s.handleWebRTC))
	mux.HandleFunc("GET /api/audit", s.requireAuth(s.handleAudit))
	mux.HandleFunc("GET /api/settings", s.requireAuth(s.handleSettings))
	mux.HandleFunc("POST /api/settings/ntp", s.requireAuth(s.handleSetNTP))

	return &http.Server{
		Addr:              addr,
		Handler:           securityHeaders(sameOrigin(mux)),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(logger.Writer(), "", 0),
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
		if len(r.URL.Path) >= 5 && r.URL.Path[:5] == "/api/" {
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
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.Valid(s.token(r)) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
			return
		}
		h(w, r)
	}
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

func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
		return false
	}
	return true
}

func (s *server) handleSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"authenticated": s.auth.Valid(s.token(r)),
		"passwordSet":   s.auth.PasswordSet(),
		"totp":          s.auth.TOTPEnabled(),
	})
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
	case errors.Is(err, auth.ErrThrottled):
		s.audit.Record("login_throttled", addr, "")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, auth.ErrNoPassword), errors.Is(err, auth.ErrClockNotSet):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	case errors.Is(err, auth.ErrBadLogin):
		s.audit.Record("login_failed", addr, "")
		msg := "wrong password"
		if s.auth.TOTPEnabled() {
			msg = "wrong password or code"
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": msg})
		return
	default:
		s.log.Printf("login: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "login unavailable"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.Logout(s.token(r))
	s.audit.Record("logout", clientAddr(r), "")
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"video": s.hub.Status(), "viewers": s.hub.Viewers()})
}

func (s *server) handleWebRTC(w http.ResponseWriter, r *http.Request) {
	var offer webrtc.SessionDescription
	if !readJSON(w, r, 64<<10, &offer) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	answer, err := s.hub.Answer(ctx, offer, clientAddr(r))
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, stream.ErrBusy) {
			code = http.StatusServiceUnavailable
		}
		s.log.Printf("webrtc from %s: %v", clientAddr(r), err)
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.audit.Recent(200))
}

func (s *server) handleSettings(w http.ResponseWriter, r *http.Request) {
	custom, servers, defaults := settings.NTP()
	writeJSON(w, http.StatusOK, map[string]any{
		"ntp":  map[string]any{"custom": custom, "servers": servers, "defaults": defaults},
		"totp": s.auth.TOTPEnabled(),
		"time": time.Now().UTC(),
	})
}

func (s *server) handleSetNTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Servers []settings.NTPServer `json:"servers"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if err := settings.SetNTP(req.Servers); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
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

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
