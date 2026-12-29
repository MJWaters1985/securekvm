// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"skvmd/audit"
	"skvmd/slots"
	"skvmd/update"
)

// Replacing the GL-RMQ1's start program, which firmware updates leave alone.
// The owner uploads a signed start file on the page for firmware updates and
// confirms it on the device's screen. This puts the file into its own flash
// volume; the start program does the rest (cmd/starter/replace.go).

// startInfo is what the web page is told about the start program.
type startInfo struct {
	Present bool `json:"present"`
	Number  int  `json:"number"` // 0: unknown
}

func currentStart(board string) startInfo {
	if board != "rmq1" {
		return startInfo{}
	}
	defer lockSlots()()
	s, err := slots.Load()
	return startInfo{Present: err == nil, Number: s.Start}
}

// readStart checks a start file and returns it whole.
func readStart(path string, p update.Policy) (*update.Bundle, []byte, error) {
	if p.Board != "rmq1" {
		return nil, nil, &update.Error{Msg: "this file replaces the start program of a GL-RMQ1, which this device is not"}
	}
	if !slots.HasStart() {
		return nil, nil, &update.Error{Msg: "this device's flash has no room set aside for a new start program (it was installed with a test version); install SecureKVM again to get it"}
	}
	p.Rollback = currentStart(p.Board).Number
	f, err := openBundleFile(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	// The unprivileged service can change its file at any time, so what is
	// checked and what is stored are the same bytes in memory.
	file, err := io.ReadAll(io.LimitReader(f, maxStartFile+1))
	if err != nil {
		return nil, nil, err
	}
	if len(file) > maxStartFile {
		return nil, nil, &update.Error{Msg: "the file is too large for a start program"}
	}
	b, _, err := update.OpenStart(bytes.NewReader(file), p)
	return b, file, err
}

const maxStartFile = 13 << 20

func isStartFile(path string) bool {
	f, err := openBundleFile(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return update.IsStart(bufio.NewReader(f))
}

func verifyStart(path string, p update.Policy) (bundleInfo, error) {
	b, _, err := readStart(path, p)
	if err != nil {
		return bundleInfo{}, err
	}
	m := b.Manifest
	return bundleInfo{Version: m.Version, Board: m.Board, Rollback: m.Rollback, Created: m.Created,
		Signer: signerName(b.Signer), Digest: b.Digest, Start: true}, nil
}

// canReplaceStart reports why the start program can't be replaced now. The
// device restarts into the slot that runs, so that one must be known to work.
func canReplaceStart(s *slots.State) error {
	run := slots.Running()
	switch _, err := os.Stat(filepath.Join(updateDir, "state")); {
	case err == nil:
		return errors.New("a firmware update is in progress; try again when it is done")
	case run < 0:
		return errors.New("can't tell which slot is running")
	case s.Preferred != run || s.Slot[run].Tries > 0:
		return errors.New("the device started a short while ago and is still checking itself; try again in a few minutes")
	}
	return nil
}

// prepareStart checks a requested replacement before the owner is asked.
func prepareStart(path string, p update.Policy, digest string) (bundleInfo, error) {
	info, err := verifyStart(path, p)
	if err != nil {
		return info, err
	}
	if digest == "" || info.Digest != digest {
		return info, errors.New("the uploaded file changed after it was checked; upload it again")
	}
	defer lockSlots()()
	s, err := slots.Load()
	if err != nil {
		return info, fmt.Errorf("reading the slot state: %w", err)
	}
	return info, canReplaceStart(s)
}

// storeStart puts the confirmed file where the start program finds it, and
// restarts the device.
func storeStart(path string, p update.Policy, log *audit.Log, digest string, show func(status string, percent int)) error {
	lock, err := os.OpenFile(updateLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return errors.New("an update is being installed")
	}
	show("Checking the file", 10)
	b, file, err := readStart(path, p)
	if err == nil && b.Digest != digest {
		err = errors.New("the uploaded file changed after it was confirmed; upload it again")
	}
	if err != nil {
		log.Record("start_program_refused", "", err.Error())
		return err
	}
	m := b.Manifest
	defer lockSlots()()
	s, err := slots.Load()
	if err != nil {
		return fmt.Errorf("reading the slot state: %w", err)
	}
	if err := canReplaceStart(s); err != nil {
		return err
	}
	show("Storing the start program", 40)
	if err := slots.WriteStart(file); err != nil {
		return err
	}
	s.Replace = &slots.Replacement{Phase: slots.ReplaceReady, Digest: b.Digest, Version: m.Version, Number: m.Rollback}
	if err := s.Save(); err != nil {
		return err
	}
	log.Record("start_program_staged", "", fmt.Sprintf("number %d, version %s, signed by %s; restarting to put it in place", m.Rollback, m.Version, signerName(b.Signer)))
	show("Restarting…", 100)
	restart := exec.Command("/bin/sh", "-c", "sleep 3; sync; reboot") // the web page sees the answer first
	restart.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return restart.Start()
}

// reportStart records how a replacement ended, once.
func reportStart(event func(event, detail string)) {
	defer lockSlots()()
	s, err := slots.Load()
	if err != nil || s.Replace == nil {
		return
	}
	name, detail := startResult(s.Replace)
	s.Replace = nil
	if err := s.Save(); err != nil {
		return // then it is reported at the next start
	}
	event(name, detail)
}

func startResult(r *slots.Replacement) (event, detail string) {
	what := fmt.Sprintf("start program number %d (version %s)", r.Number, r.Version)
	if r.Phase == slots.ReplaceDone {
		return "start_program_replaced", what + " is in place, " + r.Note
	}
	why := r.Note
	if r.Phase != slots.ReplaceFailed {
		why = "the installed one did not act on it"
	}
	return "start_program_failed", what + " was not installed: " + why + "; the previous one is still in use"
}
