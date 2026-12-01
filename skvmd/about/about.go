// SPDX-License-Identifier: GPL-2.0-only

// Package about serves the About page: copyright, license, links, and the
// license of every component in the image. The component list and license
// texts are collected at build time (scripts/collect-licenses.py) into
// /usr/share/securekvm/legal.
package about

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// Project details shown on the About page.
const (
	Copyright  = "Copyright © 2026 Mike Waters"
	License    = "GPL-2.0-only"
	SourceURL  = "https://github.com/MJWaters1985/securekvm"
	SupportURL = "https://buymeacoffee.com/mjwaters1985"
)

// Text is one license file of a component.
type Text struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// Component is one piece of software in the image.
type Component struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license"`
	Source  string `json:"source"`
	Texts   []Text `json:"texts"`
}

// Legal is the build-time license index.
type Legal struct {
	dir   string
	Items []Component `json:"components"`
	ids   map[string]bool
}

var idRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ErrNotFound is returned for an unknown license text.
var ErrNotFound = errors.New("no such license text")

// Load reads dir/index.json. A missing index gives an empty list (e.g. a
// development build without collected licenses).
func Load(dir string) (*Legal, error) {
	l := &Legal{dir: dir, ids: map[string]bool{}}
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, l); err != nil {
		return nil, err
	}
	for _, c := range l.Items {
		for _, t := range c.Texts {
			if idRE.MatchString(t.ID) {
				l.ids[t.ID] = true
			}
		}
	}
	return l, nil
}

// Text returns a license text by its ID from the index (never a path the
// client chose).
func (l *Legal) Text(id string) ([]byte, error) {
	if !idRE.MatchString(id) || !l.ids[id] {
		return nil, ErrNotFound
	}
	return os.ReadFile(filepath.Join(l.dir, "texts", id+".txt"))
}
