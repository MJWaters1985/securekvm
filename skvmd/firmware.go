// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Firmware update from the web page (Settings → System). The upload is
// saved to firmwareUpload and checked by privd, which shows what it is;
// installing it needs the web password (and code), and privd installs only
// the bundle it checked. The service itself never judges a bundle: privd
// verifies the signature, as the service is the less trusted side.

// firmwareReserve is kept free on /data besides the upload (the staged
// slot-A kernel, settings, logs).
const firmwareReserve = 48 << 20

// firmwareInfo is shown on the System page, with the outcome of the last
// update from the audit log.
func (s *server) firmwareInfo() map[string]any {
	roots, _ := filepath.Glob(filepath.Join(updateRootsDir, "*.pem"))
	info := map[string]any{"acceptsUpdates": len(roots) > 0}
	if b, err := os.ReadFile(releaseFile); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "SECUREKVM_ROLLBACK="); ok {
				info["rollback"] = v
			}
		}
	}
	for _, e := range s.audit.Recent(500) {
		if e.Event == "update_installed" || e.Event == "update_failed" {
			info["last"] = e
			break
		}
	}
	return info
}

// discardFirmware removes an upload (on start, after an install, on cancel).
func discardFirmware() {
	_ = os.Remove(firmwareUpload)
	_ = os.Remove(firmwareUpload + ".part")
}

func (s *server) handleFirmwareUpload(w http.ResponseWriter, r *http.Request) {
	if !s.firmwareMu.TryLock() {
		writeErr(w, http.StatusConflict, "an update is already being uploaded or installed")
		return
	}
	defer s.firmwareMu.Unlock()
	n := r.ContentLength
	if n <= 0 {
		writeErr(w, http.StatusLengthRequired, "upload size unknown")
		return
	}
	if n > maxBundle {
		writeErr(w, http.StatusRequestEntityTooLarge, "that file is too large to be an update bundle")
		return
	}
	discardFirmware()
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(firmwareUpload), &st); err == nil {
		if free := int64(st.Bavail) * int64(st.Bsize); free < n+firmwareReserve {
			writeErr(w, http.StatusInsufficientStorage, fmt.Sprintf("not enough free space for the update (%d MB free)", free>>20))
			return
		}
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(30 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Minute))
	addr := clientAddr(r)
	if err := saveUpload(firmwareUpload, r.Body, n); err != nil {
		discardFirmware()
		s.log.Printf("firmware upload from %s: %v", addr, err)
		writeErr(w, http.StatusBadRequest, "upload failed: "+err.Error())
		return
	}
	info, err := s.priv.VerifyUpdate()
	if err != nil {
		discardFirmware()
		s.audit.Record("firmware_refused", addr, err.Error())
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit.Record("firmware_uploaded", addr, fmt.Sprintf("version %s, signed by %s", info.Version, info.Signer))
	writeJSON(w, http.StatusOK, info)
}

func saveUpload(path string, body io.Reader, n int64) error {
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	got, err := io.Copy(f, io.LimitReader(body, n))
	if err == nil && got != n {
		err = fmt.Errorf("received %d of %d bytes", got, n)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *server) handleFirmwareInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Digest      string `json:"digest"`
		WebPassword string `json:"webPassword"`
		Code        string `json:"code"`
	}
	if !readJSON(w, r, 4<<10, &req) {
		return
	}
	if !s.firmwareMu.TryLock() {
		writeErr(w, http.StatusConflict, "an update is already being uploaded or installed")
		return
	}
	defer s.firmwareMu.Unlock()
	if err := s.auth.Verify(clientAddr(r), req.WebPassword, req.Code); err != nil {
		s.credentialError(w, r, err, "firmware_install")
		return
	}
	if _, err := os.Stat(firmwareUpload); err != nil {
		writeErr(w, http.StatusBadRequest, "no update has been uploaded (or it was discarded); upload it again")
		return
	}
	s.audit.Record("firmware_install", clientAddr(r), "installing the uploaded update")
	// Writing ~45 MB and reading it back takes a little while.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Minute))
	version, err := s.priv.InstallUpdate(req.Digest)
	discardFirmware()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": version})
}

func (s *server) handleFirmwareDiscard(w http.ResponseWriter, r *http.Request) {
	if !s.firmwareMu.TryLock() {
		writeErr(w, http.StatusConflict, "an update is being uploaded or installed")
		return
	}
	defer s.firmwareMu.Unlock()
	discardFirmware()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
