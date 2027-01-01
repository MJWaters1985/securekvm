// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"bufio"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"skvmd/audit"
	"skvmd/priv"
	"skvmd/sandbox"
	"skvmd/slots"
	"skvmd/update"
)

const (
	updateRootsDir = "/etc/securekvm/update-roots" // trusted root certificates (*.pem)
	updateRevoked  = "/etc/securekvm/update-revoked"
	releaseFile    = "/etc/securekvm-release"
	updateDir      = "/data/update" // shared with skvm-update
	updateLock     = "/run/skvm-update.lock"
)

// firmwareUpload is written by the service and read by privd. Only the tests
// change it.
var firmwareUpload = "/data/skvmd/firmware.skvm"

// updateCmd: skvmd update verify|install [-allow-downgrade] <bundle>
func updateCmd(args []string) {
	if len(args) < 1 || (args[0] != "verify" && args[0] != "install") {
		fmt.Fprintln(os.Stderr, "usage: skvmd update verify|install [-allow-downgrade] <bundle>")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("update "+args[0], flag.ExitOnError)
	downgrade := fs.Bool("allow-downgrade", false, "accept a bundle with a lower rollback index than the installed version")
	data := fs.String("data", "/data/skvmd", "state directory (audit log)")
	_ = fs.Parse(args[1:])
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: skvmd update verify|install [-allow-downgrade] <bundle>")
		os.Exit(2)
	}
	pol, err := devicePolicy()
	if err != nil {
		fatal(err)
	}
	pol.AllowDowngrade = *downgrade
	path := fs.Arg(0)
	if args[0] == "verify" {
		m, err := verifyBundle(path, pol)
		if err != nil {
			fatal(err)
		}
		if m.Start {
			fmt.Printf("valid: start program number %d (%s) for %s, signed by %q\n", m.Rollback, m.Version, m.Board, m.Signer)
			return
		}
		fmt.Printf("valid: SecureKVM %s for %s (rollback index %d), signed by %q\n", m.Version, m.Board, m.Rollback, m.Signer)
		return
	}
	v, err := installBundle(path, pol, audit.Open(*data, nil), "", "via ssh", func(string, int) {})
	chownAudit(*data)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("version %s written to the spare slot; the device restarts into it, checks it, and installs it or returns to the installed version\n", v)
}

func chownAudit(dir string) {
	if uid, gid, err := sandbox.Lookup(priv.User); err == nil { // keep the log the service's
		for _, f := range []string{"audit.log", "audit.log.1"} {
			_ = os.Chown(filepath.Join(dir, f), uid, gid)
		}
	}
}

// devicePolicy is what this device accepts: its trusted roots and revoked
// signers (built into the image), board, hardware and rollback index.
func devicePolicy() (update.Policy, error) {
	p := update.Policy{Revoked: map[string]bool{}}
	certs, _ := filepath.Glob(filepath.Join(updateRootsDir, "*.pem"))
	for _, f := range certs {
		b, err := os.ReadFile(f)
		if err != nil {
			return p, err
		}
		for blk, rest := pem.Decode(b); blk != nil; blk, rest = pem.Decode(rest) {
			c, err := x509.ParseCertificate(blk.Bytes)
			if err != nil {
				return p, fmt.Errorf("%s: %w", f, err)
			}
			if p.Roots == nil {
				p.Roots = x509.NewCertPool()
			}
			p.Roots.AddCert(c)
		}
	}
	if b, err := os.ReadFile(updateRevoked); err == nil {
		for _, l := range strings.Fields(string(b)) {
			p.Revoked[strings.ToLower(l)] = true
		}
	}
	rel, err := os.ReadFile(releaseFile)
	if err != nil {
		return p, err
	}
	for _, l := range strings.Split(string(rel), "\n") {
		k, v, _ := strings.Cut(l, "=")
		switch k {
		case "SECUREKVM_BOARD":
			p.Board = v
		case "SECUREKVM_ROLLBACK":
			p.Rollback, _ = strconv.Atoi(v)
		}
	}
	if dt, err := os.ReadFile("/proc/device-tree/compatible"); err == nil {
		for _, c := range strings.Split(string(dt), "\x00") {
			if c != "" {
				p.Compatible = append(p.Compatible, c)
			}
		}
	}
	// The clock may not be set yet (no network time): never judge
	// certificates by a time before this image was built.
	p.Now = time.Now()
	if st, err := os.Stat(releaseFile); err == nil && st.ModTime().After(p.Now) {
		p.Now = st.ModTime()
	}
	return p, nil
}

func signerName(c *x509.Certificate) string {
	fp := sha256.Sum256(c.Raw)
	return fmt.Sprintf("%s, %s", c.Subject.CommonName, hex.EncodeToString(fp[:8]))
}

// bundleInfo describes a verified bundle, for the web page.
type bundleInfo struct {
	Version  string `json:"version"`
	Board    string `json:"board"`
	Rollback int    `json:"rollback"`
	Created  string `json:"created"`
	Signer   string `json:"signer"`
	Digest   string `json:"digest"`
	Start    bool   `json:"start,omitempty"` // it replaces the start program (startcmd.go)
}

// maxBundle bounds an uploaded bundle (both kernels and the root
// filesystem are ~45 MB today).
const maxBundle = 256 << 20

// openBundleFile opens a bundle without following a symlink: privd opens
// a file the unprivileged service wrote.
func openBundleFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxBundle {
		f.Close()
		return nil, &update.Error{Msg: "not an update bundle (not a regular file of a plausible size)"}
	}
	return f, nil
}

func verifyBundle(path string, p update.Policy) (bundleInfo, error) {
	if isStartFile(path) {
		return verifyStart(path, p)
	}
	f, err := openBundleFile(path)
	if err != nil {
		return bundleInfo{}, err
	}
	defer f.Close()
	b, err := update.Open(bufio.NewReaderSize(f, 1<<20), p)
	if err != nil {
		return bundleInfo{}, err
	}
	for {
		_, r, err := b.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				m := b.Manifest
				return bundleInfo{Version: m.Version, Board: m.Board, Rollback: m.Rollback, Created: m.Created,
					Signer: signerName(b.Signer), Digest: b.Digest}, nil
			}
			return bundleInfo{}, err
		}
		if _, err := io.Copy(io.Discard, r); err != nil {
			return bundleInfo{}, err
		}
	}
}

// partition finds /dev/mmcblk0pN by its GPT name.
func partition(name string) (string, error) {
	us, _ := filepath.Glob("/sys/class/block/mmcblk0p*/uevent")
	for _, u := range us {
		b, err := os.ReadFile(u)
		if err != nil {
			continue
		}
		if strings.Contains("\n"+string(b), "\nPARTNAME="+name+"\n") {
			return "/dev/" + filepath.Base(filepath.Dir(u)), nil
		}
	}
	return "", fmt.Errorf("partition %s not found", name)
}

// inUse: mounted, or held by another device (dm-verity maps the running
// root partition, so /proc/mounts names only the mapped device).
func inUse(dev string) bool {
	b, _ := os.ReadFile("/proc/mounts")
	if strings.Contains("\n"+string(b), "\n"+dev+" ") {
		return true
	}
	holders, _ := os.ReadDir(filepath.Join("/sys/class/block", filepath.Base(dev), "holders"))
	return len(holders) > 0
}

// runningRoot is the partition the running system's root filesystem is on:
// skvm.root= (root= is the dm-verity device), or root= on older images.
func runningRoot() string {
	b, _ := os.ReadFile("/proc/cmdline")
	root := ""
	for _, f := range strings.Fields(string(b)) {
		if v, ok := strings.CutPrefix(f, "skvm.root="); ok {
			return v
		}
		if v, ok := strings.CutPrefix(f, "root="); ok && strings.HasPrefix(v, "/dev/mmcblk") {
			root = v
		}
	}
	return root
}

// openForInstall opens a bundle and checks its manifest and, if given, that
// it is the one with this digest.
func openForInstall(path string, p update.Policy, log *audit.Log, digest, via string) (*os.File, *update.Bundle, error) {
	f, err := openBundleFile(path)
	if err != nil {
		return nil, nil, err
	}
	b, err := update.Open(bufio.NewReaderSize(f, 1<<20), p)
	if err != nil {
		f.Close()
		log.Record("update_refused", "", err.Error()+" ("+via+")")
		return nil, nil, err
	}
	if digest != "" && b.Digest != digest {
		f.Close()
		err := &update.Error{Msg: "the uploaded bundle changed after it was checked; upload it again"}
		log.Record("update_refused", "", err.Msg)
		return nil, nil, err
	}
	return f, b, nil
}

// installSlot is installBundle on the GL-RMQ1: two equal slots and a start
// program that goes back to the old one by itself (package slots). The slot
// that isn't running gets the update and becomes the next to start. show is
// told how far it is.
func installSlot(path string, p update.Policy, log *audit.Log, digest, via string, show func(status string, percent int)) (string, error) {
	run := slots.Running()
	if run < 0 {
		return "", errors.New("can't tell which slot is running")
	}
	st, err := slots.Load()
	if err != nil {
		return "", fmt.Errorf("reading the slot state: %w", err)
	}
	if _, err := os.Stat(filepath.Join(updateDir, "state")); err == nil {
		return "", errors.New("an update is already in progress (skvm-update status)")
	}
	show("Checking the firmware", 2)
	f, b, err := openForInstall(path, p, log, digest, via)
	if err != nil {
		return "", err
	}
	defer f.Close()
	show("Writing the new version", 5)
	spare, m := 1-run, b.Manifest
	name := strings.ToUpper(slots.Name(spare))
	log.Record("update_verified", "", fmt.Sprintf("version %s, signed by %s (%s); writing it to slot %s", m.Version, signerName(b.Signer), via, name))
	store := update.Counted(slots.Volumes(spare), b, slots.Name(spare), func(done float64) { show("Writing the new version", 5+int(done*90)) })
	if err := update.InstallSlot(b, store, slots.Name(spare), p); err != nil {
		log.Record("update_failed", "", fmt.Sprintf("writing version %s to slot %s: %v", m.Version, name, err))
		return "", err
	}
	cmd := exec.Command("/usr/sbin/skvm-update", "stage", m.Version)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.RemoveAll(updateDir)
		return "", fmt.Errorf("staging the update: %w", err)
	}
	unlock := lockSlots()
	defer unlock()
	if st, err = slots.Load(); err != nil { // the rotation may have changed
		os.RemoveAll(updateDir)
		return "", fmt.Errorf("reading the slot state: %w", err)
	}
	st.Try(spare)
	if err := st.Save(); err != nil {
		os.RemoveAll(updateDir)
		return "", fmt.Errorf("choosing the new slot: %w", err)
	}
	show("Restarting…", 100)
	// Return first, so whoever started it sees the answer.
	restart := exec.Command("/bin/sh", "-c", "sleep 2; sync; reboot")
	restart.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return m.Version, restart.Start()
}

// installBundle verifies the bundle, writes it to slot B and hands over to
// skvm-update, which restarts into slot B to check it. A non-empty digest
// must match the bundle's (the one the owner was shown and confirmed).
func installBundle(path string, p update.Policy, log *audit.Log, digest, via string, show func(status string, percent int)) (string, error) {
	lock, err := os.OpenFile(updateLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return "", errors.New("another update is being installed")
	}
	if p.Board == "rmq1" {
		return installSlot(path, p, log, digest, via, show)
	}
	rootfs, err := partition("rootfs")
	if err != nil {
		return "", err
	}
	backup, err := partition("backup")
	if err != nil {
		return "", err
	}
	recovery, err := partition("recovery")
	if err != nil {
		return "", err
	}
	if runningRoot() != rootfs {
		return "", errors.New("updates are installed from the installed version (slot A); this is the test slot")
	}
	if inUse(backup) {
		return "", fmt.Errorf("slot B's root filesystem (%s) is in use", backup)
	}
	if _, err := os.Stat(filepath.Join(updateDir, "state")); err == nil {
		return "", errors.New("an update is already in progress (skvm-update status)")
	}

	f, b, err := openForInstall(path, p, log, digest, via)
	if err != nil {
		return "", err
	}
	defer f.Close()
	m := b.Manifest
	log.Record("update_verified", "", fmt.Sprintf("version %s, signed by %s (%s); writing it to slot B", m.Version, signerName(b.Signer), via))
	if err := os.RemoveAll(updateDir); err != nil {
		return "", err
	}
	if err := os.Mkdir(updateDir, 0o700); err != nil {
		return "", err
	}
	w, err := update.Install(b, update.Targets{Rootfs: backup, BootB: recovery, BootA: filepath.Join(updateDir, "boot-a.img")})
	if err != nil {
		os.RemoveAll(updateDir)
		log.Record("update_failed", "", fmt.Sprintf("writing version %s to slot B: %v", m.Version, err))
		return "", err
	}
	syscall.Sync()
	cmd := exec.Command("/usr/sbin/skvm-update", "stage", m.Version, strconv.FormatInt(w.RootfsSize, 10), w.RootfsSHA256)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.RemoveAll(updateDir)
		return "", fmt.Errorf("staging the update: %w", err)
	}
	return m.Version, nil
}
