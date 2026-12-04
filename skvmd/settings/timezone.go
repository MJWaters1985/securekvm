// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Time zone: /etc/localtime in the image links to /data/localtime, which
// links to the chosen zone in /usr/share/zoneinfo (no link: UTC). The C
// library, so the system log and the shell, read it from there; the web
// page shows the device's times in this zone.
var (
	localtimeLink = "/data/localtime"
	zoneinfoDir   = "/usr/share/zoneinfo"
	// The system log formats its timestamps with the zone it read at start.
	restartSyslog = func() error { return runScript("/etc/init.d/S01syslogd", "restart") }
)

// DefaultTimezone is the zone without a setting.
const DefaultTimezone = "UTC"

var zoneNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9][A-Za-z0-9_+-]*){0,2}$`)

// Timezone is the device's time zone (an IANA name such as Europe/Berlin).
func Timezone() string {
	target, err := os.Readlink(localtimeLink)
	if err != nil {
		return DefaultTimezone
	}
	name, ok := strings.CutPrefix(target, zoneinfoDir+"/")
	if !ok || validZone(name) != nil {
		return DefaultTimezone
	}
	return name
}

// validZone checks the name and that the image has a zone file for it.
func validZone(name string) error {
	if !zoneNameRE.MatchString(name) || strings.Contains(name, "..") {
		return fmt.Errorf("%q is not a time zone name", name)
	}
	p := filepath.Join(zoneinfoDir, name)
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("unknown time zone %q", name)
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	magic := make([]byte, 4)
	if _, err := f.Read(magic); err != nil || !bytes.Equal(magic, []byte("TZif")) {
		return fmt.Errorf("unknown time zone %q", name)
	}
	return nil
}

// SetTimezone sets the device's time zone; "UTC" (or "") removes the setting.
func SetTimezone(name string) error {
	if name == "" || name == DefaultTimezone || name == "Etc/UTC" {
		if err := os.Remove(localtimeLink); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		if err := validZone(name); err != nil {
			return err
		}
		tmp := localtimeLink + ".tmp"
		_ = os.Remove(tmp)
		if err := os.Symlink(filepath.Join(zoneinfoDir, name), tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, localtimeLink); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := restartSyslog(); err != nil {
		return fmt.Errorf("time zone saved; restarting the system log: %w", err)
	}
	return nil
}
