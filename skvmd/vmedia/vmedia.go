// SPDX-License-Identifier: GPL-2.0-only

// Package vmedia manages virtual-media images: uploaded over HTTPS into the
// device's media partition, listed, deleted, and attached to the managed
// computer as a read-only USB CD-ROM (.iso) or disk (other images).
//
// Uploads may never take the partition below a reserve of free space
// (10% of its size, at least 1 GiB), so the storage keeps working well.
package vmedia

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	reserveFraction = 10 // percent of the partition kept free
	minReserve      = 1 << 30
	partSuffix      = ".skvm-upload"
)

var (
	ErrBusy        = errors.New("another upload is in progress")
	ErrExists      = errors.New("a file with that name already exists")
	ErrNoSpace     = errors.New("not enough space: that would use the storage's reserve")
	ErrAttached    = errors.New("the image is attached; detach it first")
	ErrNotFound    = errors.New("no such image")
	ErrUnavailable = errors.New("virtual media storage is not available")
)

// Extensions accepted, and whether the image is presented as a CD-ROM.
var extensions = map[string]bool{".iso": true, ".img": false, ".ima": false, ".raw": false, ".dd": false}

// Names: letters, digits, space and ._-+()[] only; no leading dot or space.
var nameRE = regexp.MustCompile(`^[A-Za-z0-9_+()\[\]-][A-Za-z0-9 ._+()\[\]-]{0,199}$`)

// ValidName checks a file name for upload.
func ValidName(name string) error {
	if !nameRE.MatchString(name) || strings.Contains(name, "..") || strings.HasSuffix(name, " ") {
		return errors.New("use letters, digits, spaces and . _ - + ( ) [ ] only (up to 200 characters)")
	}
	if _, ok := extensions[strings.ToLower(filepath.Ext(name))]; !ok {
		return errors.New("supported image types: .iso (CD/DVD), .img, .ima, .raw, .dd (disk)")
	}
	return nil
}

// IsCDROM reports how an image is presented.
func IsCDROM(name string) bool { return extensions[strings.ToLower(filepath.Ext(name))] }

// Image is one stored file.
type Image struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
	CDROM    bool      `json:"cdrom"`
	Attached bool      `json:"attached"`
}

// Space describes the partition and what uploads may still use.
type Space struct {
	Total     int64 `json:"total"`
	Free      int64 `json:"free"`
	Reserve   int64 `json:"reserve"`
	Available int64 `json:"available"` // largest upload that fits
}

// Gadget is the USB side (hid.AttachStorage / DetachStorage in production).
type Gadget interface {
	Attach(path string, cdrom bool) error
	Detach() error
}

// Store is safe for concurrent use.
type Store struct {
	dir    string
	gadget Gadget

	mu        sync.Mutex
	attached  string // file name, "" if none
	uploading bool
	statfs    func(string) (total, free int64, err error)
}

// Open uses the mounted media directory dir. It detaches anything left
// attached by an earlier run and removes unfinished uploads.
func Open(dir string, g Gadget) *Store {
	s := &Store{dir: dir, gadget: g, statfs: statfs}
	if g != nil {
		_ = g.Detach()
	}
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), partSuffix) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	return s
}

func statfs(dir string) (int64, int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Blocks) * int64(st.Bsize), int64(st.Bavail) * int64(st.Bsize), nil
}

// Available reports whether the storage is mounted and usable.
func (s *Store) Available() bool {
	st, err := os.Stat(s.dir)
	return err == nil && st.IsDir()
}

// Space reports capacity and the upload allowance.
func (s *Store) Space() (Space, error) {
	total, free, err := s.statfs(s.dir)
	if err != nil {
		return Space{}, ErrUnavailable
	}
	reserve := total * reserveFraction / 100
	if reserve < minReserve {
		reserve = minReserve
	}
	avail := free - reserve
	if avail < 0 {
		avail = 0
	}
	return Space{Total: total, Free: free, Reserve: reserve, Available: avail}, nil
}

// List returns the stored images, newest first.
func (s *Store) List() ([]Image, error) {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	s.mu.Lock()
	att := s.attached
	s.mu.Unlock()
	var out []Image
	for _, e := range ents {
		if !e.Type().IsRegular() || ValidName(e.Name()) != nil {
			continue
		}
		inf, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, Image{Name: e.Name(), Size: inf.Size(), Modified: inf.ModTime().UTC(),
			CDROM: IsCDROM(e.Name()), Attached: strings.EqualFold(e.Name(), att)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified.After(out[j].Modified) })
	return out, nil
}

// Attached returns the attached image's name, if any.
func (s *Store) Attached() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attached
}

// Uploading reports whether an upload is running.
func (s *Store) Uploading() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploading
}

func (s *Store) exists(name string) bool {
	// exFAT is case-insensitive; compare that way on any filesystem.
	ents, _ := os.ReadDir(s.dir)
	for _, e := range ents {
		if strings.EqualFold(e.Name(), name) {
			return true
		}
	}
	return false
}

// Upload stores size bytes from r as name. The data goes to a temporary
// file that is renamed into place only when complete.
func (s *Store) Upload(name string, size int64, r io.Reader) error {
	if err := ValidName(name); err != nil {
		return err
	}
	if size <= 0 {
		return errors.New("empty upload")
	}
	s.mu.Lock()
	if s.uploading {
		s.mu.Unlock()
		return ErrBusy
	}
	s.uploading = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.uploading = false
		s.mu.Unlock()
	}()

	if !s.Available() {
		return ErrUnavailable
	}
	if s.exists(name) {
		return ErrExists
	}
	sp, err := s.Space()
	if err != nil {
		return err
	}
	if size > sp.Available {
		return fmt.Errorf("%w (%s available, %s needed)", ErrNoSpace, human(sp.Available), human(size))
	}

	rnd := make([]byte, 6)
	_, _ = rand.Read(rnd)
	tmp := filepath.Join(s.dir, "."+hex.EncodeToString(rnd)+partSuffix)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	buf := make([]byte, 1<<20)
	n, err := io.CopyBuffer(f, io.LimitReader(r, size+1), buf)
	if err != nil {
		return fmt.Errorf("upload interrupted: %w", err)
	}
	if n != size {
		return fmt.Errorf("upload incomplete: got %d of %d bytes", n, size)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if s.exists(name) {
		return ErrExists
	}
	if err := os.Rename(tmp, filepath.Join(s.dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

func (s *Store) lookup(name string) (string, error) {
	if ValidName(name) != nil {
		return "", ErrNotFound
	}
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return "", ErrUnavailable
	}
	for _, e := range ents {
		if e.Type().IsRegular() && e.Name() == name {
			return filepath.Join(s.dir, name), nil
		}
	}
	return "", ErrNotFound
}

// Delete removes an image that is not attached.
func (s *Store) Delete(name string) error {
	p, err := s.lookup(name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.EqualFold(s.attached, name) {
		return ErrAttached
	}
	return os.Remove(p)
}

// Attach presents an image to the managed computer (replacing any other).
func (s *Store) Attach(name string) error {
	p, err := s.lookup(name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.gadget.Attach(p, IsCDROM(name)); err != nil {
		s.attached = ""
		return err
	}
	s.attached = name
	return nil
}

// Detach removes the virtual drive.
func (s *Store) Detach() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.gadget.Detach(); err != nil {
		return err
	}
	s.attached = ""
	return nil
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
