// SPDX-License-Identifier: GPL-2.0-only

// Package redirect answers plain HTTP with a redirect to HTTPS (optional).
package redirect

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Redirector optionally answers plain HTTP on port 80 with a redirect to
// HTTPS. It serves nothing else. The setting is a flag file in the state
// directory; off by default.
type Redirector struct {
	flag string
	addr string
	log  *log.Logger

	mu  sync.Mutex
	srv *http.Server
}

func New(dataDir, addr string, logger *log.Logger) *Redirector {
	return &Redirector{flag: filepath.Join(dataDir, "http-redirect"), addr: addr, log: logger}
}

func (r *Redirector) Enabled() bool {
	_, err := os.Stat(r.flag)
	return err == nil
}

// Start runs the listener if the setting is on.
func (r *Redirector) Start() {
	if r.Enabled() {
		if err := r.listen(); err != nil {
			r.log.Printf("http redirect: %v", err)
		}
	}
}

func (r *Redirector) Set(on bool) error {
	if on {
		if err := os.WriteFile(r.flag, nil, 0o600); err != nil {
			return err
		}
		return r.listen()
	}
	if err := os.Remove(r.flag); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = r.srv.Shutdown(ctx)
		r.srv = nil
	}
	return nil
}

var redirectHostRE = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)$`)

func handler(w http.ResponseWriter, req *http.Request) {
	host := req.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
		if net.ParseIP(h) != nil && net.ParseIP(h).To4() == nil {
			host = "[" + h + "]"
		}
	}
	if !redirectHostRE.MatchString(host) {
		http.Error(w, "bad host", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, req, "https://"+host+"/", http.StatusMovedPermanently)
}

func (r *Redirector) listen() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.srv != nil {
		return nil
	}
	ln, err := net.Listen("tcp", r.addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       10 * time.Second,
		MaxHeaderBytes:    4 << 10,
		ErrorLog:          log.New(r.log.Writer(), "", 0),
	}
	r.srv = srv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			r.log.Printf("http redirect: %v", err)
		}
	}()
	return nil
}
