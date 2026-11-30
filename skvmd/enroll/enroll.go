// SPDX-License-Identifier: GPL-2.0-only

// Package enroll keeps two-factor secrets that are being set up, and
// renders them as QR codes for authenticator apps.
package enroll

import (
	"sync"
	"time"

	"rsc.io/qr"
)

// Store holds two-factor secrets being set up, per session, until
// the owner proves their app produces matching codes.
type Store struct {
	mu sync.Mutex
	m  map[string]enrollment
}

type enrollment struct {
	secret  string
	expires time.Time
}

const enrollTTL = 10 * time.Minute

func New() *Store { return &Store{m: map[string]enrollment{}} }

func (e *Store) Put(tok, secret string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	for k, v := range e.m {
		if now.After(v.expires) {
			delete(e.m, k)
		}
	}
	e.m[tok] = enrollment{secret, now.Add(enrollTTL)}
}

func (e *Store) Get(tok string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, ok := e.m[tok]
	if !ok || time.Now().After(v.expires) {
		return ""
	}
	return v.secret
}

func (e *Store) Drop(tok string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.m, tok)
}

// QRPNG renders text as a QR code image.
func QRPNG(text string) ([]byte, error) {
	c, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	c.Scale = 6
	return c.PNG(), nil
}
