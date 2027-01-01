// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Virtual media: a read-only USB mass-storage function is added to the gadget
// only while an image is attached, and removed again on detach, so the managed
// computer sees a storage device only while one is in use. Changing the
// function set needs a re-enumeration: the keyboard and mouse disconnect for
// about a second.

const msFunc = "mass_storage.usb0"

func gadgetDir() string { return filepath.Join(configfsRoot, "usb_gadget", gadgetName) }

// rebind unbinds the gadget, runs change, and binds it again. If the change
// fails, or the device controller doesn't take the result (it has a limited
// number of endpoints), undo puts the functions back and the gadget is bound
// as before: the keyboard and mouse must always come back.
func rebind(change, undo func(g string) error) error {
	g := gadgetDir()
	b, err := os.ReadFile(filepath.Join(g, "UDC"))
	if err != nil {
		return fmt.Errorf("usb gadget not set up: %w", err)
	}
	udc := strings.TrimSpace(string(b))
	if udc == "" {
		udcs, err := os.ReadDir("/sys/class/udc")
		if err != nil || len(udcs) == 0 {
			return errors.New("no USB device controller (UDC) found")
		}
		udc = udcs[0].Name()
	} else if err := os.WriteFile(filepath.Join(g, "UDC"), []byte("\n"), 0o644); err != nil {
		return fmt.Errorf("unbind: %w", err)
	}
	bind := func() error {
		if err := os.WriteFile(filepath.Join(g, "UDC"), []byte(udc), 0o644); err != nil {
			return fmt.Errorf("bind: %w", err)
		}
		return nil
	}
	if err = change(g); err == nil {
		if err = bind(); err == nil {
			return nil
		}
	}
	return errors.Join(err, undo(g), bind())
}

func removeStorage(g string) error {
	link := filepath.Join(g, "configs/c.1", msFunc)
	if err := os.Remove(link); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fn := filepath.Join(g, "functions", msFunc)
	if _, err := os.Stat(fn); err == nil {
		_ = os.WriteFile(filepath.Join(fn, "lun.0/file"), []byte("\n"), 0o644)
		if err := os.Remove(fn); err != nil {
			return fmt.Errorf("remove %s: %w", msFunc, err)
		}
	}
	return nil
}

// StorageAttached reports whether the mass-storage function is present.
func StorageAttached() bool {
	_, err := os.Lstat(filepath.Join(gadgetDir(), "configs/c.1", msFunc))
	return err == nil
}

// AttachStorage presents the image at path as a read-only CD-ROM (cdrom) or
// read-only removable disk.
func AttachStorage(path string, cdrom bool) error {
	return rebind(func(g string) error {
		if err := removeStorage(g); err != nil {
			return err
		}
		fn := filepath.Join(g, "functions", msFunc)
		if err := os.Mkdir(fn, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", msFunc, err)
		}
		cd := "0"
		if cdrom {
			cd = "1"
		}
		for _, kv := range [][2]string{
			{"stall", "1"},
			{"lun.0/removable", "1"},
			{"lun.0/ro", "1"},
			{"lun.0/cdrom", cd},
			{"lun.0/nofua", "1"},
			{"lun.0/inquiry_string", "SecureKVM Virtual Media 1.0"},
			{"lun.0/file", path},
		} {
			if err := os.WriteFile(filepath.Join(fn, kv[0]), []byte(kv[1]), 0o644); err != nil {
				_ = removeStorage(g)
				return fmt.Errorf("configfs %s: %w", kv[0], err)
			}
		}
		if err := os.Symlink(fn, filepath.Join(g, "configs/c.1", msFunc)); err != nil {
			_ = removeStorage(g)
			return err
		}
		return nil
	}, removeStorage)
}

// StoragePresent reports whether the mass-storage function exists (linked
// or not), i.e. whether DetachStorage would re-bind the gadget.
func StoragePresent() bool {
	_, err := os.Stat(filepath.Join(gadgetDir(), "functions", msFunc))
	return err == nil
}

// DetachStorage removes the mass-storage function (no-op if absent).
func DetachStorage() error {
	if !StoragePresent() {
		return nil
	}
	return rebind(removeStorage, removeStorage)
}
