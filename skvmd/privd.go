// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/syslog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"skvmd/hid"
	"skvmd/led"
	"skvmd/priv"
	"skvmd/sandbox"
	"skvmd/settings"
	"skvmd/vmedia"
)

// privd is the root helper (see package priv). It owns the device settings,
// the USB gadget and the status LED, and answers only the skvm user.
func privd(args []string) {
	fs := flag.NewFlagSet("privd", flag.ExitOnError)
	useSyslog := fs.Bool("syslog", false, "log to syslog instead of stderr")
	enableHID := fs.Bool("hid", true, "set up the USB keyboard and mouse gadget")
	mediaDir := fs.String("media", "/run/vmedia", "mounted storage for virtual-media images")
	ledSpec := fs.String("led", "gpio5:26,27", "status LED GPIO lines chip:blue,white, each lit when low (\"\" for none)")
	_ = fs.Parse(args)

	logger := log.New(os.Stderr, "skvm-privd: ", log.LstdFlags)
	if *useSyslog {
		w, err := syslog.New(syslog.LOG_DAEMON|syslog.LOG_INFO, "skvm-privd")
		if err != nil {
			logger.Fatalf("syslog: %v", err)
		}
		logger = log.New(w, "", 0)
	}
	if os.Geteuid() != 0 {
		logger.Fatal("privd must run as root")
	}
	uid, gid, err := sandbox.Lookup(priv.User)
	if err != nil {
		logger.Fatalf("user %s: %v", priv.User, err)
	}

	var (
		evMu   sync.Mutex
		events []priv.Event
	)
	event := func(name, detail string) {
		evMu.Lock()
		defer evMu.Unlock()
		if len(events) < 100 {
			events = append(events, priv.Event{Time: time.Now().UTC(), Event: name, Detail: detail})
		}
	}

	hidReady := false
	if *enableHID {
		if err := hid.Setup(); err != nil {
			logger.Printf("usb gadget: %v (keyboard/mouse disabled)", err)
		} else {
			hidReady = true
			_ = hid.DetachStorage() // nothing stays attached across restarts
		}
	}

	var statusLED *led.LED
	if *ledSpec != "" {
		if sp, err := led.ParseSpec(*ledSpec); err != nil {
			logger.Print(err)
		} else if l, err := led.Open(sp, led.Blue); err != nil {
			logger.Printf("status led: %v", err)
		} else {
			statusLED = l
		}
	}

	net := settings.NewNetworkManager(func(reason string) { event("network_reverted", reason) })
	if net.RecoverStaleTrial() {
		event("network_reverted", "unconfirmed change found at start")
	}

	ledShow := func() error {
		if statusLED == nil {
			return nil
		}
		c := led.Off
		if settings.LEDEnabled() {
			c = led.White
		}
		return statusLED.Set(c)
	}

	type onOff struct {
		On bool `json:"on"`
	}
	none := func(f func() any) priv.Handler {
		return func(json.RawMessage) (any, error) { return f(), nil }
	}
	h := map[string]priv.Handler{
		"ping": none(func() any { return true }),

		// Network
		"net.status": none(func() any { return settings.CurrentStatus() }),
		"net.saved":  none(func() any { return net.Saved() }),
		"net.pending": none(func() any {
			p, dl := net.Pending()
			return pendingNet{Network: p, Deadline: dl}
		}),
		"net.apply": func(raw json.RawMessage) (any, error) {
			var n settings.Network
			if err := priv.Args(raw, &n); err != nil {
				return nil, err
			}
			trial, err := net.Apply(n) // validates
			return trial, err
		},
		"net.confirm": func(json.RawMessage) (any, error) { return nil, net.Confirm() },
		"net.revert":  func(json.RawMessage) (any, error) { return nil, net.Revert() },

		// Time
		"ntp.get": none(func() any {
			c, s, d := settings.NTP()
			return ntpState{Custom: c, Servers: s, Defaults: d}
		}),
		"ntp.set": func(raw json.RawMessage) (any, error) {
			var s []settings.NTPServer
			if err := priv.Args(raw, &s); err != nil {
				return nil, err
			}
			return nil, settings.SetNTP(s) // validates
		},
		"time.sync": none(func() any { return settings.TimeSync() }),
		"system":    none(func() any { return settings.System() }),

		// SSH and the root account
		"ssh.get": none(func() any { return settings.SSH() }),
		"ssh.enable": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return nil, settings.SetSSHEnabled(a.On)
		},
		"ssh.auth": func(raw json.RawMessage) (any, error) {
			var a struct {
				Password bool `json:"password"`
				Pubkey   bool `json:"pubkey"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return nil, settings.SetSSHAuth(a.Password, a.Pubkey)
		},
		"ssh.keys": func(raw json.RawMessage) (any, error) {
			var a struct {
				Text  string `json:"text"`
				Reset bool   `json:"reset"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return settings.SetSSHKeys(a.Text, a.Reset) // parses and validates
		},
		"ssh.rootpw": func(raw json.RawMessage) (any, error) {
			var a struct {
				Password string `json:"password"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return nil, settings.SetRootPassword(a.Password) // validates
		},

		// Flags
		"audio.get": none(func() any { return settings.AudioEnabled() }),
		"audio.set": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return nil, settings.SetAudio(a.On)
		},
		"led.get": none(func() any { return ledState{Present: statusLED != nil, Enabled: settings.LEDEnabled()} }),
		"led.set": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if statusLED == nil {
				return nil, errors.New("this device has no status LED")
			}
			if err := settings.SetLED(a.On); err != nil {
				return nil, err
			}
			return nil, ledShow()
		},
		"led.ready": func(json.RawMessage) (any, error) { return nil, ledShow() },

		// USB gadget (virtual media)
		"gadget.attach": func(raw json.RawMessage) (any, error) {
			var a struct {
				Name  string `json:"name"`
				CDROM bool   `json:"cdrom"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if !hidReady {
				return nil, errors.New("the USB gadget is not available")
			}
			path, err := mediaPath(*mediaDir, a.Name)
			if err != nil {
				return nil, err
			}
			return nil, hid.AttachStorage(path, a.CDROM)
		},
		"gadget.detach": func(json.RawMessage) (any, error) {
			if !hidReady {
				return nil, nil
			}
			return nil, hid.DetachStorage()
		},
		"gadget.present": none(func() any { return hidReady && hid.StoragePresent() }),

		"events": none(func() any {
			evMu.Lock()
			defer evMu.Unlock()
			out := events
			events = nil
			return out
		}),
	}

	l, err := priv.Listen(priv.Socket, priv.SocketDir, gid)
	if err != nil {
		logger.Fatal(err)
	}
	logger.Printf("ready (serving uid %d)", uid)
	srv := &priv.Server{Handlers: h, UID: uid, Log: logger}
	if err := srv.Serve(l); err != nil {
		logger.Fatal(err)
	}
}

// mediaPath resolves an image name to a regular file directly in dir. The
// name is checked as for uploads, and symlinks are refused, so the web
// service cannot have privd present some other file as a USB disk.
func mediaPath(dir, name string) (string, error) {
	if err := vmedia.ValidName(name); err != nil {
		return "", err
	}
	p := filepath.Join(dir, name)
	if filepath.Dir(p) != filepath.Clean(dir) {
		return "", errors.New("bad image name")
	}
	st, err := os.Lstat(p)
	if err != nil {
		return "", vmedia.ErrNotFound
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", name)
	}
	return p, nil
}

type pendingNet struct {
	Network  *settings.Network `json:"network,omitempty"`
	Deadline time.Time         `json:"deadline"`
}

type ntpState struct {
	Custom   bool                 `json:"custom"`
	Servers  []settings.NTPServer `json:"servers"`
	Defaults []settings.NTPServer `json:"defaults"`
}

type ledState struct {
	Present bool `json:"present"`
	Enabled bool `json:"enabled"`
}
