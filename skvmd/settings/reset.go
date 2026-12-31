// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"errors"
	"os"
	"path/filepath"
)

// DataDir is the persistent settings area (see S01data).
var DataDir = "/data"

// keptOnReset are kept through a settings reset, relative to DataDir: the
// audit log, so the owner can see that a reset happened and what came
// before it.
var keptOnReset = map[string]bool{
	"skvmd/audit.log":   true,
	"skvmd/audit.log.1": true,
}

// updateFolder is kept as well (skvm-update's). It holds no settings, only the
// images of an update that isn't finished: after the restart the update then
// goes on, or is dropped, as after a power cut. Without it, a reset during the
// copy to slot A would leave that slot half-written for good.
const updateFolder = "update"

// ResetAll deletes every setting: the web password and two-factor secret,
// SSH keys, root password, SSH host keys, network, time, LED and audio
// settings, and the TLS certificate. Kept are the audit log and an unfinished
// update. The device
// should restart right after, into first-run setup.
func ResetAll() error {
	var errs []error
	entries, err := os.ReadDir(DataDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(DataDir, e.Name())
		if e.Name() == "skvmd" && e.IsDir() {
			sub, err := os.ReadDir(p)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			for _, s := range sub {
				if !keptOnReset["skvmd/"+s.Name()] {
					errs = append(errs, os.RemoveAll(filepath.Join(p, s.Name())))
				}
			}
			continue
		}
		if e.Name() == updateFolder {
			continue
		}
		errs = append(errs, os.RemoveAll(p))
	}
	return errors.Join(errs...)
}
