// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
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
	"skvmd/pinlock"
	"skvmd/portbutton"
	"skvmd/priv"
	"skvmd/sandbox"
	"skvmd/screen"
	"skvmd/settings"
	"skvmd/touch"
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
	// Root-level changes wait for a press of the button (skvmd/confirm): the
	// front display says which change, the LED is blue.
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
	// RM4PE: a tap on the front button changes computers.
	var ports *portbutton.Switcher
	if settings.System().Board == "rm4pe" {
		ports = portbutton.New()
		ports.Log = logger
		ports.State = func() (settings.SwitchState, error) {
			st, err := settings.Switch()
			st.Names = settings.SwitchNames()
			return st, err
		}
		ports.Switch = func(port int) error { _, err := settings.SetSwitchPort(port); return err }
		ports.Fallback = func(port int) { event("port_switched", portByButton(settings.SwitchNames(), port)) }
		ports.Show = func(title, sub string, d time.Duration) {
			if !pending.Waiting() { // what waits for a confirmation stays visible
				front.Message(title, sub, d)
			}
		}
		go ports.Run()
	}
	// RM4PE: a PIN typed on the front screen locks the device for people at
	// it. The driver leaves the ports for a keyboard, mouse and monitor off
	// until the lock turns them on.
	var lock *pinlock.Lock
	if ports != nil {
		cfg, err := settings.LoadPINLock()
		if err != nil {
			logger.Printf("PIN lock: %v (locked; only a settings reset opens it)", err)
		}
		lock = pinlock.New(cfg, settings.PINFails())
		lock.Save, lock.SaveFails = settings.SavePINLock, settings.SavePINFails
		lock.Ports, lock.Page, lock.Shown = settings.SetLocalPorts, front.Page, front.Locked
		lock.Event, lock.Log = event, logger
		lock.Start()
		if front != nil {
			go readTouch(front, lock, logger)
		}
	}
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
			go (&buttonWatch{lock: lock, read: b.Pressed, led: statusLED, ledBack: ledBack, front: front,
				pending: pending, ports: ports, reset: func() { reset(true) }, log: logger}).run()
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
			// lock.set
			PIN string `json:"pin"`
		}
		if err := priv.Args(raw, &a); err != nil {
			return nil, err
		}
		if a.Op == "lock.set" || a.Op == "lock.off" {
			if lock == nil || front == nil {
				return nil, errors.New("this device has no touch screen for a PIN")
			}
			on := lock.Status().On
			c := pinlock.Change{Title: "Turn off the PIN lock"}
			summary := "turn the PIN lock off"
			switch {
			case a.Op == "lock.off" && !on:
				return nil, errors.New("the PIN lock is off")
			case a.Op == "lock.set":
				var err error
				if c.NewHash, err = settings.HashPIN(a.PIN); err != nil {
					return nil, err
				}
				c.Title, summary = "Turn on the PIN lock", "turn the PIN lock on"
				if on {
					c.Title, summary = "Change the PIN", "change the PIN"
				}
			}
			hash := c.NewHash
			st := pending.RequestPIN(a.Op, summary, a.From, func() (any, error) { return nil, lock.SetHash(hash) })
			c.Waiting = func() bool { s, ok := pending.Lookup(st.ID); return ok && s.State == confirm.StatePending }
			c.Approve = func() { pending.Approve(st.ID) }
			c.Cancel = func() { pending.Cancel(st.ID) }
			lock.Ask(c)
			return st, nil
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
		// The next computer chosen with the front button, 0 for none yet:
		// skvmd makes the switch, as it must stop typing first.
		"switch.wait": none(func() any {
			if ports == nil {
				time.Sleep(pickWait)
				return 0
			}
			return ports.Wait(pickWait)
		}),
		"switch.names.get": none(func() any {
			if ports == nil {
				return nil
			}
			return settings.SwitchNames()
		}),
		"switch.names.set": func(raw json.RawMessage) (any, error) {
			var names []string
			if err := priv.Args(raw, &names); err != nil {
				return nil, err
			}
			if ports == nil {
				return nil, errors.New("this device has no port switch")
			}
			for i, n := range names {
				if r, ok := screen.CanShow(n); !ok {
					return nil, fmt.Errorf("the name of computer %d has a character the front display can't show: %q", i+1, r)
				}
			}
			return nil, settings.SetSwitchNames(names) // validates
		},
		"button.get": none(func() any {
			return buttonState{Present: ports != nil && buttonOK, Switch: settings.ButtonSwitch()}
		}),
		"button.set": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if ports == nil {
				return nil, errors.New("this device has no port switch")
			}
			return nil, settings.SetButtonSwitch(a.On)
		},

		// PIN lock (RM4PE, skvmd/pinlock). Turning it on or off and changing
		// the PIN go through confirm.request.
		"lock.get": none(func() any {
			if lock == nil || front == nil {
				return pinlock.Status{}
			}
			return lock.Status()
		}),
		"lock.now": func(json.RawMessage) (any, error) {
			if lock == nil {
				return nil, errors.New("this device has no PIN lock")
			}
			return nil, lock.LockNow("from the web page")
		},
		"lock.timeout": func(raw json.RawMessage) (any, error) {
			var a struct {
				Minutes int `json:"minutes"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if lock == nil {
				return nil, errors.New("this device has no PIN lock")
			}
			return nil, lock.SetTimeout(a.Minutes) // validates
		},
		"lock.viewers": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if lock != nil {
				lock.Viewers(a.On)
			}
			return nil, nil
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

		// Changes confirmed with the button (skvmd/confirm).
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

// readTouch passes touches of the front screen to the lock.
func readTouch(front *screen.Screen, lock *pinlock.Lock, logger *log.Logger) {
	for failed := false; ; time.Sleep(5 * time.Second) {
		in, err := touch.Open()
		if err == nil {
			failed = false
			err = touch.Taps(in, func(p image.Point) {
				front.Message("", "", 0) // it may cover the keys
				lock.Tap(screen.FromPanel(p))
			})
			in.Close()
		}
		if !failed {
			logger.Printf("front touch screen: %v", err)
		}
		failed = true
	}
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

// buttonState is the front button's setting; Present on the RM4PE only.
type buttonState struct {
	Present bool `json:"present"`
	Switch  bool `json:"switch"` // a tap changes computers
}

type screenState struct {
	Present     bool                    `json:"present"`
	Config      settings.ScreenConfig   `json:"config"`
	TimeFormats []settings.FormatChoice `json:"time_formats"`
	DateFormats []settings.FormatChoice `json:"date_formats"`
	Controller  *screen.Controller      `json:"controller,omitempty"`
}
