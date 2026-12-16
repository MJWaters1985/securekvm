// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/syslog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"skvmd/audit"
	"skvmd/button"
	"skvmd/confirm"
	"skvmd/hid"
	"skvmd/led"
	"skvmd/priv"
	"skvmd/sandbox"
	"skvmd/screen"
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
	buttonSpec := fs.String("button", "auto", "reset button GPIO line chip:line, pressed when low (\"\" for none, auto: the board's)")
	ledSpec := fs.String("led", "auto", "status LED GPIO lines chip:blue,white, each lit when low (\"\" for none, auto: the board's)")
	_ = fs.Parse(args)
	boardButton, boardLED := settings.BoardGPIO(settings.System().Board)
	if *buttonSpec == "auto" {
		*buttonSpec = boardButton
	}
	if *ledSpec == "auto" {
		*ledSpec = boardLED
	}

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

	// RM4PE: select the port that was in use before the restart (and load
	// that computer's EDID). Then the display mode (EDID) of the connected
	// computer: loaded into RAM on the RM4PE, written to the HDMI bridge's
	// flash on the RM1PE only if the setting changed.
	if err := settings.RestoreSwitchPort(); err != nil {
		logger.Printf("port switch: %v", err)
	}
	if err := settings.RestoreDisplay(); err != nil {
		logger.Printf("display mode: %v", err)
	}
	// RM4PE front display: the boot screen until skvmd serves, then the clock.
	front := screen.Start(logger)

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

	// Settings reset: from the web page (skvmd audits it) or by holding the
	// reset button for resetHold (audited here). Wipes the settings and
	// restarts into first-run setup.
	var resetOnce sync.Once
	reset := func(byButton bool) {
		resetOnce.Do(func() {
			if byButton {
				audit.Open("/data/skvmd", logger).Record("settings_reset", "", "reset button held for 10 seconds")
			}
			if statusLED != nil {
				_ = statusLED.Set(led.Blue)
			}
			logger.Print("settings reset: deleting all settings and restarting")
			if err := settings.ResetAll(); err != nil {
				logger.Printf("settings reset: %v", err)
			}
			syscall.Sync()
			if err := exec.Command("/sbin/reboot").Run(); err != nil {
				logger.Printf("settings reset: reboot: %v", err)
			}
		})
	}
	// Root-level changes wait for a short press of the reset button
	// (skvmd/confirm): the front display says which change, the LED is blue.
	pending := confirm.New(func(summary string) {
		front.Prompt(summary)
		if statusLED != nil {
			if summary != "" {
				_ = statusLED.Set(led.Blue)
			} else {
				_ = ledShow()
			}
		}
	}, func(event, detail string) {
		audit.Open("/data/skvmd", logger).Record(event, "", detail)
		chownAudit("/data/skvmd")
	})
	go func() {
		for range time.Tick(time.Second) {
			pending.Tick()
		}
	}()
	buttonOK := false
	if *buttonSpec != "" {
		if sp, err := button.ParseSpec(*buttonSpec); err != nil {
			logger.Print(err)
		} else if b, err := button.Open(sp); err != nil {
			logger.Printf("reset button: %v", err)
		} else {
			buttonOK = true
			ledBack := func() error { // after the hold blink: blue while a change waits
				if pending.Waiting() && statusLED != nil {
					return statusLED.Set(led.Blue)
				}
				return ledShow()
			}
			go watchResetButton(b, statusLED, ledBack, func() { reset(true) }, func() {
				if pending.Press() {
					logger.Print("reset button: confirmed the waiting change")
				}
			}, logger)
		}
	}
	// confirmRequest checks a requested change now (so a mistake is
	// reported at once, not after the press) and makes it wait for the
	// button. The summary is built here from the checked arguments, not
	// taken from the web service, and is what the front display shows.
	confirmRequest := func(raw json.RawMessage) (any, error) {
		var a struct {
			Op   string `json:"op"`
			From string `json:"from"`
			// ssh.auth
			Enabled  bool `json:"enabled"`
			Password bool `json:"password"`
			Pubkey   bool `json:"pubkey"`
			// ssh.keys.add
			Text string `json:"text"`
			// ssh.rootpw
			RootPassword string `json:"rootPassword"`
		}
		if err := priv.Args(raw, &a); err != nil {
			return nil, err
		}
		if !buttonOK {
			return nil, errors.New("the reset button can't be read on this device, so this change can't be confirmed")
		}
		var summary string
		var run func() (any, error)
		switch a.Op {
		case "ssh.auth":
			cur := settings.SSH()
			var parts []string
			if a.Enabled && !cur.Enabled {
				parts = append(parts, "turn SSH on")
			}
			if a.Password && !cur.PasswordAuth {
				parts = append(parts, "allow SSH password login")
			}
			if len(parts) == 0 {
				return nil, errors.New("nothing here needs confirming; save it directly")
			}
			summary = strings.Join(parts, ", ")
			enabled, password, pubkey := a.Enabled, a.Password, a.Pubkey
			run = func() (any, error) {
				if err := settings.SetSSHAuth(password, pubkey); err != nil {
					return nil, err
				}
				if enabled {
					return nil, settings.SetSSHEnabled(true)
				}
				return nil, nil
			}
		case "ssh.keys.add":
			_, keys, err := settings.ParseKeys(a.Text)
			if err != nil {
				return nil, err
			}
			if len(keys) == 0 {
				return nil, errors.New("no key to add: paste one public key per line")
			}
			if len(keys) == 1 {
				summary = "add SSH key " + keys[0].Fingerprint
				if keys[0].Comment != "" {
					summary += " (" + keys[0].Comment + ")"
				}
			} else {
				fps := make([]string, len(keys))
				for i, k := range keys {
					fps[i] = k.Fingerprint
				}
				summary = fmt.Sprintf("add %d SSH keys: %s", len(keys), strings.Join(fps, ", "))
			}
			text := a.Text
			run = func() (any, error) { return settings.AddSSHKeys(text) }
		case "ssh.rootpw":
			if err := settings.ValidateRootPassword(a.RootPassword); err != nil {
				return nil, err
			}
			summary = "set the root password"
			pw := a.RootPassword
			run = func() (any, error) { return nil, settings.SetRootPassword(pw) }
		case "settings.reset":
			summary = "delete all settings and restart"
			run = func() (any, error) {
				go func() {
					time.Sleep(time.Second) // let the page see it was confirmed
					reset(false)
				}()
				return nil, nil
			}
		default:
			return nil, fmt.Errorf("unknown change %q", a.Op)
		}
		return pending.Request(a.Op, summary, a.From, run), nil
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
		"tz.get":    none(func() any { return settings.Timezone() }),
		"tz.set": func(raw json.RawMessage) (any, error) {
			var a struct {
				Zone string `json:"zone"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			err := settings.SetTimezone(a.Zone) // validates
			front.Refresh()
			return nil, err
		},
		"system": none(func() any { return settings.System() }),

		// SSH and the root account
		"ssh.get": none(func() any { return settings.SSH() }),
		"ssh.enable": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if a.On && !settings.SSH().Enabled {
				return nil, confirm.ErrNeeded // turning it on: confirm.request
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
			if a.Password && !settings.SSH().PasswordAuth {
				return nil, confirm.ErrNeeded // allowing password login: confirm.request
			}
			return nil, settings.SetSSHAuth(a.Password, a.Pubkey)
		},
		// Adding a key, the root password and a reset from the web page
		// only through confirm.request.
		"ssh.keys.add": func(json.RawMessage) (any, error) { return nil, confirm.ErrNeeded },
		"ssh.keys.remove": func(raw json.RawMessage) (any, error) {
			var a struct {
				Fingerprint string `json:"fingerprint"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			return settings.RemoveSSHKey(a.Fingerprint)
		},
		"ssh.rootpw": func(json.RawMessage) (any, error) { return nil, confirm.ErrNeeded },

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
		"led.ready": func(json.RawMessage) (any, error) { front.Ready(); return nil, ledShow() },

		// Front display (RM4PE): date and time formats, backlight levels.
		"screen.get": none(func() any {
			return screenState{Present: front != nil, Config: settings.Screen(),
				TimeFormats: settings.TimeFormats, DateFormats: settings.DateFormats,
				Controller: front.Controller()}
		}),
		"screen.set": func(raw json.RawMessage) (any, error) {
			var c settings.ScreenConfig
			if err := priv.Args(raw, &c); err != nil {
				return nil, err
			}
			if front == nil {
				return nil, errors.New("this device has no front display")
			}
			if err := settings.SetScreen(c); err != nil {
				return nil, err
			}
			front.Refresh()
			return nil, nil
		},

		// Port switch (RM4PE): which computer gets the HDMI capture and USB.
		// skvmd reads the state itself (settings.Switch: world-readable sysfs).
		"switch.set": func(raw json.RawMessage) (any, error) {
			var a struct {
				Port int `json:"port"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			redetect, err := settings.SetSwitchPort(a.Port)
			return redetect, err
		},

		// Display mode (EDID): per computer on the RM4PE, one on the RM1PE.
		"display.get": none(func() any { return settings.Display() }),
		"display.set": func(raw json.RawMessage) (any, error) {
			var a struct {
				Port int    `json:"port"`
				Mode string `json:"mode"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			redetect, err := settings.SetDisplayMode(a.Port, a.Mode) // validates
			return redetect, err
		},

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

		// Settings reset: from the web page only through confirm.request.
		"settings.reset": func(json.RawMessage) (any, error) { return nil, confirm.ErrNeeded },

		// Changes confirmed with the reset button (skvmd/confirm).
		"confirm.request": confirmRequest,
		"confirm.status": func(raw json.RawMessage) (any, error) {
			var a struct {
				ID string `json:"id"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			st, ok := pending.Lookup(a.ID)
			if !ok {
				return nil, errors.New("no such change (it was replaced by a newer one)")
			}
			return st, nil
		},
		"confirm.cancel": func(raw json.RawMessage) (any, error) {
			var a struct {
				ID string `json:"id"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			pending.Cancel(a.ID)
			return nil, nil
		},

		// Firmware update: the service saves an uploaded bundle to
		// firmwareUpload; privd verifies it itself (it does not trust the
		// service), and installs it only if it is the bundle the owner
		// confirmed (same manifest digest).
		"update.verify": func(json.RawMessage) (any, error) {
			pol, err := devicePolicy()
			if err != nil {
				return nil, err
			}
			return verifyBundle(firmwareUpload, pol)
		},
		"update.install": func(raw json.RawMessage) (any, error) {
			var a struct {
				Digest string `json:"digest"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if a.Digest == "" {
				return nil, errors.New("missing bundle digest")
			}
			pol, err := devicePolicy()
			if err != nil {
				return nil, err
			}
			v, err := installBundle(firmwareUpload, pol, audit.Open("/data/skvmd", logger), a.Digest, "from the web page")
			chownAudit("/data/skvmd")
			return v, err
		},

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

// resetHold is how long the reset button must be held for a settings reset;
// a press shorter than shortPress confirms a change waiting for it
// (skvmd/confirm).
const (
	resetHold  = 10 * time.Second
	shortPress = 3 * time.Second
)

// watchResetButton watches the reset button. Held for resetHold, it resets
// the settings: from two seconds in, the LED blinks blue and white so the
// owner knows it is counting, and letting go earlier puts the LED back
// (ledBack). Released within shortPress, it calls short.
func watchResetButton(b *button.Button, l *led.LED, ledBack func() error, reset, short func(), logger *log.Logger) {
	const tick = 100 * time.Millisecond
	blinking := false
	var last time.Duration
	progress := func(held time.Duration) {
		if held == 0 && last > 0 && last < shortPress {
			go short()
		}
		last = held
		if l == nil {
			return
		}
		switch {
		case held >= 2*time.Second:
			blinking = true
			c := led.Blue
			if (held/(250*time.Millisecond))%2 == 1 {
				c = led.White
			}
			_ = l.Set(c)
		case blinking:
			blinking = false
			_ = ledBack()
		}
	}
	err := button.WaitHeld(context.Background(), b.Pressed, resetHold, tick, time.Now, progress)
	if err != nil {
		logger.Printf("reset button: %v", err)
		return
	}
	reset()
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

type screenState struct {
	Present     bool                    `json:"present"`
	Config      settings.ScreenConfig   `json:"config"`
	TimeFormats []settings.FormatChoice `json:"time_formats"`
	DateFormats []settings.FormatChoice `json:"date_formats"`
	Controller  *screen.Controller      `json:"controller,omitempty"`
}
