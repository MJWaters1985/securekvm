// SPDX-License-Identifier: GPL-2.0-only

package slots

import (
	"bytes"
	"errors"
	"io"
)

// Replacement is a new start program on its way into place. Firmware puts
// the signed file into StartVolume and notes it here; the start program does
// the rest at the next start (cmd/starter/replace.go) and leaves the outcome.
type Replacement struct {
	Phase   string `json:"phase"`
	Digest  string `json:"digest"`  // of the signed manifest
	Version string `json:"version"` // the build it came from
	Number  int    `json:"number"`
	Note    string `json:"note,omitempty"`
}

const (
	ReplaceReady   = "ready"   // the file is in the volume
	ReplaceTried   = "tried"   // it was started from memory, which happens once
	ReplaceWritten = "written" // it is in its place and has to start from there
	ReplaceDone    = "done"
	ReplaceFailed  = "failed" // Note says why; the old one is still there
)

// HasStart reports whether the flash has the volume for a new start program.
func HasStart() bool {
	_, err := volume(StartVolume)
	return err == nil
}

// WriteStart stores a start file and reads it back.
func WriteStart(file []byte) error {
	if err := writeVolume(StartVolume, int64(len(file)), bytes.NewReader(file)); err != nil {
		return err
	}
	r, err := OpenStart()
	if err != nil {
		return err
	}
	defer r.Close()
	got := make([]byte, len(file))
	if _, err := io.ReadFull(r, got); err != nil {
		return err
	}
	if !bytes.Equal(got, file) {
		return errors.New("the start program did not read back correctly")
	}
	return nil
}

func OpenStart() (io.ReadCloser, error) { return readVolume(StartVolume) }
func ClearStart() error                 { return writeVolume(StartVolume, 0, nil) }
