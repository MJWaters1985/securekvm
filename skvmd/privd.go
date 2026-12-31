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
	"skvmd/imgstream"
	"skvmd/led"
	"skvmd/pinlock"
	"skvmd/portbutton"
	"skvmd/priv"
	"skvmd/roundui"
	"skvmd/sandbox"
	"skvmd/screen"
	"skvmd/settings"
	"skvmd/touch"
	"skvmd/update"
	"skvmd/vmedia"
	"skvmd/wifi"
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
	settings.Logf = logger.Printf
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

	stream := &imageStream{log: logger}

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

	if settings.System().Board == "rmq1" {
		reportStart(event)
	}

	net := settings.NewNetworkManager(func(reason string) { event("network_reverted", reason) })
	if net.RecoverStaleTrial() {
		event("network_reverted", "unconfirmed change found at start")
	}

	// RMQ1: Wi-Fi in place of Ethernet. The service itself (wpa_supplicant)
	// is started by S39wifi.
	var wlan *wifi.Manager
	if board := settings.System().Board; settings.BoardHasWifi(board) {
		wlan = wifi.New(settings.BoardIface(board))
		wlan.Event = event
		wlan.Renew = func() {
			if err := net.Renew(); err != nil {
				logger.Printf("Wi-Fi: new address: %v", err)
			}
		}
		if wlan.Recover(context.Background()) {
			event("wifi_reverted", "unconfirmed change found at start")
		}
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
	var remote viewers
	if front.Round() {
		go saveRotation(logger) // set by a version that didn't do this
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

	// Settings reset: from the web page (skvmd audits it) or by holding the
	// reset button (audited here, with the time held). Wipes the settings and
	// restarts into first-run setup.
	var resetOnce sync.Once
	reset := func(held time.Duration) {
		resetOnce.Do(func() {
			if held > 0 {
				audit.Open("/data/skvmd", logger).Record("settings_reset", "", fmt.Sprintf("reset button held for %.0f seconds", held.Seconds()))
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
	// Restart from the web page (skvmd audits it). It needs no button press: it
	// changes nothing, and is refused during an update.
	restart := func() error {
		release, err := update.Claim(updateLock, updateDir)
		if err != nil {
			return err
		}
		go func() {
			time.Sleep(time.Second) // let the page get its answer
			logger.Print("restarting, from the web page")
			syscall.Sync()
			if err := exec.Command("/sbin/reboot").Run(); err != nil {
				logger.Printf("restart: %v", err)
				release()
				return
			}
			// Hold the lock until the device is down: a file nothing uses any
			// more is closed by the garbage collector.
			time.Sleep(5 * time.Minute)
			release() // still up, so the restart didn't happen
		}()
		return nil
	}
	// Root-level changes wait for a press of the button (skvmd/confirm): the
	// front display says which change, the LED is blue.
	var ui *roundui.UI // RMQ1: the touch screen
	if front.Round() && wlan != nil {
		ui = roundui.New()
	}
	pending := confirm.New(func(summary string) {
		front.Prompt(summary)
		if ui != nil {
			ui.Changed()
		}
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
	pending.OnScreen = ui != nil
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
		lock.Order = func() string {
			if settings.Screen().ScramblePIN {
				return screen.Scrambled()
			}
			return screen.InOrder
		}
		if front != nil {
			lock.CanPick, lock.OpenPicker = front.CanPick, front.OpenPicker
		}
		lock.Start()
		front.Run(lock)
	} else {
		front.Run(nil)
	}
	if ui != nil {
		front.SetHome(func() screen.Home {
			h := wifiHome(wlan)
			h.Remote = remote.now(time.Now())
			return h
		})
		ui.Scan, ui.Page = wlan.Scan, front.Page
		ui.Version = settings.System().Version
		ui.Join = func(ctx context.Context, c wifi.Config) (string, error) {
			if err := wlan.Join(ctx, c); err != nil {
				return "", err
			}
			event("settings_wifi", wifi.Name(c.SSID)+" ("+string(c.Security)+"), on the device's screen")
			front.Refresh()
			return waitAddress(15 * time.Second), nil
		}
		ui.Rotation = func() int { return settings.Screen().Rotation }
		ui.Rotate = func(deg int) error {
			if err := settings.SetScreenRotation(deg); err != nil {
				logger.Printf("screen rotation: %v", err)
				return err
			}
			event("settings_screen", fmt.Sprintf("rotation %d°, on the device's screen", deg))
			front.Refresh()
			go saveRotation(logger)
			return nil
		}
		ui.Timeout = func() int { return settings.Screen().OffAfter }
		ui.SetTimeout = func(sec int) error {
			if err := settings.SetScreenOffAfter(sec); err != nil {
				logger.Printf("screen timeout: %v", err)
				return err
			}
			event("settings_screen", "screen off after: "+settings.TimeoutText(sec)+", on the device's screen")
			front.Refresh()
			return nil
		}
		ui.Pending = pending.Current
		ui.Press = func(id string) {
			if pending.Touch(id) {
				logger.Print("touch screen: confirmed the waiting change")
			}
		}
		ui.Cancel = pending.Cancel
		go ui.Run(context.Background())
		go readTouch(front, func(e touch.Event) {
			e.At = front.FromPanel(e.At)
			ui.Touch(e)
		}, logger)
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
				pending: pending, ports: ports, reset: reset, log: logger}).run()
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
			// start.replace
			Digest string `json:"digest"`
		}
		if err := priv.Args(raw, &a); err != nil {
			return nil, err
		}
		if a.Op == "lock.set" || a.Op == "lock.off" {
			if lock == nil || !front.Touch() {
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
		if !buttonOK && ui == nil {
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
			// Refuse now what would only fail after the press.
			if err := settings.CheckSSHAuth(a.Password, a.Pubkey); err != nil {
				return nil, err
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
		case "start.replace":
			pol, err := devicePolicy()
			if err != nil {
				return nil, err
			}
			info, err := prepareStart(firmwareUpload, pol, a.Digest)
			if err != nil {
				return nil, err
			}
			summary = fmt.Sprintf("replace the start program with number %d. Don't unplug the KVM until it's done", info.Rollback)
			digest := a.Digest
			run = func() (any, error) {
				err := storeStart(firmwareUpload, pol, audit.Open("/data/skvmd", logger), digest, func(status string, percent int) {
					front.Progress(&screen.Progress{Title: "Updating", Status: status, Note: "Don't unplug it", Percent: percent})
				})
				if err != nil {
					front.Progress(nil)
				}
				_ = os.Remove(firmwareUpload)
				chownAudit("/data/skvmd")
				return map[string]string{"version": info.Version}, err
			}
		case "settings.reset":
			summary = "delete all settings and restart"
			run = func() (any, error) {
				go func() {
					time.Sleep(time.Second) // let the page see it was confirmed
					reset(0)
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

		// Wi-Fi (RMQ1). A network joined from the web page is on trial until
		// confirmed; one joined on the device's screen is not.
		"wifi.get": none(func() any {
			if wlan == nil {
				return wifiState{}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return wifiState{Present: true, Touch: ui != nil, State: wlan.State(ctx)}
		}),
		"wifi.scan": func(json.RawMessage) (any, error) {
			if wlan == nil {
				return nil, errNoWifi
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			l, err := wlan.Scan(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]wifiNetwork, len(l))
			for i, n := range l {
				out[i] = wifiNetwork{SSID: n.SSID, Name: wifi.Name(n.SSID), Security: n.Security, Bars: n.Bars()}
			}
			return out, nil
		},
		"wifi.join": func(raw json.RawMessage) (any, error) {
			var c wifi.Config
			if err := priv.Args(raw, &c); err != nil {
				return nil, err
			}
			if wlan == nil {
				return nil, errNoWifi
			}
			return nil, wlan.Try(c, time.Second) // validates
		},
		"wifi.confirm": func(json.RawMessage) (any, error) {
			if wlan == nil {
				return nil, errNoWifi
			}
			return nil, wlan.Keep()
		},
		"wifi.revert": func(json.RawMessage) (any, error) {
			if wlan == nil {
				return nil, errNoWifi
			}
			return nil, wlan.Revert()
		},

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
		"system":         none(func() any { return settings.System() }),
		"system.restart": func(json.RawMessage) (any, error) { return nil, restart() },
		// GL-RMQ1: the start program; replacing it goes through confirm.request.
		"start.get": none(func() any { return currentStart(settings.System().Board) }),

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
			return screenState{Present: front != nil, Touch: front.Touch(), Round: front.Round(), Config: settings.Screen(),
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
			if (c.Rotation != 0 || c.OffAfter != 0) && !front.Round() {
				return nil, errors.New("this device's screen can't be turned, and has no timeout")
			}
			if err := settings.SetScreen(c); err != nil {
				return nil, err
			}
			front.Refresh()
			if front.Round() {
				saveRotation(logger)
			}
			return nil, nil
		},
		// Waits until someone chooses a computer there; 0 when nobody did.
		// skvmd then switches with switch.set.
		"screen.pick": func(json.RawMessage) (any, error) {
			if !front.Touch() {
				return nil, errors.New("this device has no touch display")
			}
			return front.WaitPick(pickWait), nil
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
			if lock == nil || !front.Touch() {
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
		"viewers": func(raw json.RawMessage) (any, error) {
			var a struct {
				Count int `json:"count"`
			}
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if lock != nil {
				lock.Viewers(a.Count > 0)
			}
			if front.Round() {
				if changed, began := remote.set(a.Count, time.Now()); began {
					front.Wake() // whoever is there should see it
				} else if changed {
					front.Refresh()
				}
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
			if stream.active() {
				return nil, imgstream.ErrBusy
			}
			path, err := mediaPath(*mediaDir, a.Name)
			if err != nil {
				return nil, err
			}
			return nil, hid.AttachStorage(path, a.CDROM)
		},
		"gadget.stream.present": func(json.RawMessage) (any, error) { return nil, stream.present() },
		"gadget.detach": func(json.RawMessage) (any, error) {
			if !hidReady {
				return nil, nil
			}
			return nil, hid.DetachStorage()
		},
		// The relative mouse (skvmd/hid/relative.go): a fixed second function.
		"gadget.relative": func(raw json.RawMessage) (any, error) {
			var a onOff
			if err := priv.Args(raw, &a); err != nil {
				return nil, err
			}
			if !hidReady {
				return nil, errors.New("the USB gadget is not available")
			}
			return nil, hid.SetRelative(a.On)
		},
		"gadget.relative.present": none(func() any { return hidReady && hid.RelativePresent() }),
		"gadget.present":          none(func() any { return hidReady && hid.StoragePresent() }),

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
			v, err := installBundle(firmwareUpload, pol, audit.Open("/data/skvmd", logger), a.Digest, "from the web page", func(status string, percent int) {
				front.Progress(&screen.Progress{Title: "Updating", Status: status, Note: "Keep it plugged in", Percent: percent})
			})
			if err != nil {
				front.Progress(nil)
			}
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
	if hidReady && imgstream.Supported() {
		srv.Streams = map[string]priv.StreamHandler{"gadget.stream": stream.open}
	}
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

// readTouch passes touches of the front screen, in the panel's own
// coordinates, to f.
func readTouch(front *screen.Screen, f func(touch.Event), logger *log.Logger) {
	for failed := false; ; time.Sleep(5 * time.Second) {
		in, err := touch.Open()
		if err == nil {
			failed = false
			skip := false // the rest of a touch that did something else
			err = touch.Events(in, func(e touch.Event) {
				if e.Kind == touch.Down && !e.Again {
					skip = false
				}
				if front.Busy() {
					skip = true
				} else if front.Touched() {
					skip = true // it only turned the screen on
				} else if e.Kind == touch.Down && !e.Again && front.Dismiss() && front.Round() {
					skip = true // it covered the keys
				}
				if !skip {
					f(e)
				}
			})
			in.Close()
		}
		if !failed {
			logger.Printf("front touch screen: %v", err)
		}
		failed = true
	}
}

var errNoWifi = errors.New("this device has no Wi-Fi")

// wifiState is the Wi-Fi state for the web page.
type wifiState struct {
	Present bool `json:"present"`
	Touch   bool `json:"touch"` // changes are confirmed on the touch screen
	wifi.State
}

// wifiNetwork is a network found by a scan. Name is for display only: the
// real name can hold anything.
type wifiNetwork struct {
	SSID     []byte        `json:"ssid"`
	Name     string        `json:"name"`
	Security wifi.Security `json:"security"`
	Bars     int           `json:"bars"`
}

// wifiHome is what the round screen shows about the network.
func wifiHome(m *wifi.Manager) screen.Home {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var h screen.Home
	if st, err := m.Status(ctx); err == nil && st.Connected {
		h.Network, h.Address = wifi.Name(st.SSID), address()
	}
	_, err := os.Stat(m.Saved)
	h.Setup = err != nil
	return h
}

// address is the device's first IPv4 address, "" for none.
func address() string {
	if a := settings.CurrentStatus().Addresses; len(a) > 0 {
		ip, _, _ := strings.Cut(a[0], "/")
		return ip
	}
	return ""
}

func waitAddress(d time.Duration) string {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if a := address(); a != "" {
			return a
		}
	}
	return ""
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
	Touch       bool                    `json:"touch"` // it can switch computers
	Round       bool                    `json:"round"` // RMQ1: can be turned, and turns itself off
	Config      settings.ScreenConfig   `json:"config"`
	TimeFormats []settings.FormatChoice `json:"time_formats"`
	DateFormats []settings.FormatChoice `json:"date_formats"`
	Controller  *screen.Controller      `json:"controller,omitempty"`
}
