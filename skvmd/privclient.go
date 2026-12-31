// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"errors"
	"io"
	"log"
	"path/filepath"
	"sync"
	"time"

	"skvmd/confirm"
	"skvmd/pinlock"
	"skvmd/priv"
	"skvmd/settings"
	"skvmd/wifi"
)

// privAPI is the web service's view of privd: the same operations as the
// settings package, done by the root helper. Getters log a failure and
// return a zero value (the page shows what it can); setters return it.
type privAPI struct {
	c   *priv.Client
	log *log.Logger
}

func (p *privAPI) get(method string, out any) {
	if err := p.c.Call(method, nil, out); err != nil {
		p.log.Printf("privd %s: %v", method, err)
	}
}

func (p *privAPI) CurrentStatus() (s settings.NetStatus) { p.get("net.status", &s); return }
func (p *privAPI) NetSaved() (n settings.Network)        { p.get("net.saved", &n); return }

func (p *privAPI) NetPending() (*settings.Network, time.Time) {
	var r pendingNet
	p.get("net.pending", &r)
	return r.Network, r.Deadline
}

func (p *privAPI) NetApply(n settings.Network) (trial bool, err error) {
	err = p.c.Call("net.apply", n, &trial)
	return
}
func (p *privAPI) NetConfirm() error { return p.c.Call("net.confirm", nil, nil) }
func (p *privAPI) NetRevert() error  { return p.c.Call("net.revert", nil, nil) }

// Wifi is the Wi-Fi state; Present is false on devices with Ethernet.
func (p *privAPI) Wifi() (s wifiState) { p.get("wifi.get", &s); return }
func (p *privAPI) WifiScan() (l []wifiNetwork, err error) {
	err = p.c.Call("wifi.scan", nil, &l)
	return
}
func (p *privAPI) WifiJoin(c wifi.Config) error { return p.c.Call("wifi.join", c, nil) }
func (p *privAPI) WifiConfirm() error           { return p.c.Call("wifi.confirm", nil, nil) }
func (p *privAPI) WifiRevert() error            { return p.c.Call("wifi.revert", nil, nil) }

func (p *privAPI) NTP() (bool, []settings.NTPServer, []settings.NTPServer) {
	var r ntpState
	p.get("ntp.get", &r)
	return r.Custom, r.Servers, r.Defaults
}
func (p *privAPI) SetNTP(s []settings.NTPServer) error {
	if s == nil {
		s = []settings.NTPServer{}
	}
	return p.c.Call("ntp.set", s, nil)
}
func (p *privAPI) TimeSync() (s settings.SyncStatus) { p.get("time.sync", &s); return }
func (p *privAPI) System() (s settings.SystemInfo)   { p.get("system", &s); return }

// Restart has privd restart the device a second from now.
func (p *privAPI) Restart() error { return p.c.Call("system.restart", nil, nil) }

func (p *privAPI) SSH() (s settings.SSHStatus) { p.get("ssh.get", &s); return }
func (p *privAPI) SetSSHEnabled(on bool) error {
	return p.c.Call("ssh.enable", map[string]bool{"on": on}, nil)
}
func (p *privAPI) SetSSHAuth(password, pubkey bool) error {
	return p.c.Call("ssh.auth", map[string]bool{"password": password, "pubkey": pubkey}, nil)
}
func (p *privAPI) RemoveSSHKey(fingerprint string) (gone settings.SSHKey, err error) {
	err = p.c.Call("ssh.keys.remove", map[string]string{"fingerprint": fingerprint}, &gone)
	return
}

// confirmArgs is a root-level change for privd to hold until the reset
// button is pressed (skvmd/confirm): Op is ssh.auth, ssh.keys.add, ssh.rootpw
// settings.reset or start.replace, with that change's fields. lock.set and lock.off wait
// for the PIN on the front screen instead (skvmd/pinlock).
type confirmArgs struct {
	Op           string `json:"op"`
	From         string `json:"from"`
	Enabled      bool   `json:"enabled,omitempty"`
	Password     bool   `json:"password,omitempty"`
	Pubkey       bool   `json:"pubkey,omitempty"`
	Text         string `json:"text,omitempty"`
	RootPassword string `json:"rootPassword,omitempty"`
	PIN          string `json:"pin,omitempty"`
	Digest       string `json:"digest,omitempty"`
}

func (p *privAPI) RequestConfirm(a confirmArgs) (st confirm.Status, err error) {
	err = p.c.Call("confirm.request", a, &st)
	return
}
func (p *privAPI) ConfirmStatus(id string) (st confirm.Status, err error) {
	err = p.c.Call("confirm.status", map[string]string{"id": id}, &st)
	return
}
func (p *privAPI) ConfirmCancel(id string) error {
	return p.c.Call("confirm.cancel", map[string]string{"id": id}, nil)
}

func (p *privAPI) AudioEnabled() (on bool) {
	on = true
	p.get("audio.get", &on)
	return
}
func (p *privAPI) SetAudio(on bool) error {
	return p.c.Call("audio.set", map[string]bool{"on": on}, nil)
}

func (p *privAPI) LED() (s ledState)    { p.get("led.get", &s); return }
func (p *privAPI) SetLED(on bool) error { return p.c.Call("led.set", map[string]bool{"on": on}, nil) }
func (p *privAPI) LEDReady() error      { return p.c.Call("led.ready", nil, nil) }

// SetSwitchPort selects a computer; redetect: its EDID was loaded, so it
// takes a few seconds longer to show a picture.
func (p *privAPI) SetSwitchPort(port int) (redetect bool, err error) {
	err = p.c.Call("switch.set", map[string]int{"port": port}, &redetect)
	return
}

// WaitSwitch waits for a computer chosen with the front button; 0 for none yet.
func (p *privAPI) WaitSwitch() (port int, err error) {
	err = p.c.Call("switch.wait", nil, &port)
	return
}

func (p *privAPI) SwitchNames() (names []string) { p.get("switch.names.get", &names); return }
func (p *privAPI) SetSwitchNames(names []string) error {
	return p.c.Call("switch.names.set", names, nil)
}

func (p *privAPI) Button() (s buttonState) { p.get("button.get", &s); return }
func (p *privAPI) SetButtonSwitch(on bool) error {
	return p.c.Call("button.set", map[string]bool{"on": on}, nil)
}

func (p *privAPI) Lock() (s pinlock.Status) { p.get("lock.get", &s); return }
func (p *privAPI) LockNow() error           { return p.c.Call("lock.now", nil, nil) }
func (p *privAPI) SetLockTimeout(minutes int) error {
	return p.c.Call("lock.timeout", map[string]int{"minutes": minutes}, nil)
}

// ReportViewers says how many watch remotely: the GL-RMQ1's screen shows it,
// and the output for a
// monitor on the KVM can't be off then.
func (p *privAPI) ReportViewers(n int) error {
	return p.c.Call("viewers", map[string]int{"count": n}, nil)
}

func (p *privAPI) Display() (s settings.DisplayState) { p.get("display.get", &s); return }
func (p *privAPI) SetDisplayMode(port int, mode string) (redetect bool, err error) {
	err = p.c.Call("display.set", map[string]any{"port": port, "mode": mode}, &redetect)
	return
}

func (p *privAPI) Timezone() (tz string) {
	tz = settings.DefaultTimezone
	p.get("tz.get", &tz)
	return
}
func (p *privAPI) SetTimezone(zone string) error {
	return p.c.Call("tz.set", map[string]string{"zone": zone}, nil)
}

// VerifyUpdate has privd check the uploaded bundle (firmwareUpload).
func (p *privAPI) VerifyUpdate() (info bundleInfo, err error) {
	err = p.c.Call("update.verify", nil, &info)
	return
}

// Start is the GL-RMQ1's start program.
func (p *privAPI) Start() (s startInfo) { p.get("start.get", &s); return }

// InstallUpdate has privd install the uploaded bundle if its digest is
// digest; the device then restarts into the new version to check it.
func (p *privAPI) InstallUpdate(digest string) (version string, err error) {
	err = p.c.Call("update.install", map[string]string{"digest": digest}, &version)
	return
}

func (p *privAPI) Events() (ev []priv.Event) { p.get("events", &ev); return }

// privGadget attaches virtual media through privd. Each change re-binds the
// gadget, which deletes and recreates the keyboard and mouse nodes: they are
// closed first and reopened after (also when the change failed).
// One change at a time.
type privGadget struct {
	p   *privAPI
	dev hidSuspender
	mu  sync.Mutex
}

type hidSuspender interface {
	Suspend()
	Resume() error
}

func (g *privGadget) Attach(path string, cdrom bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dev.Suspend()
	err := g.p.c.Call("gadget.attach", map[string]any{"name": filepath.Base(path), "cdrom": cdrom}, nil)
	return errors.Join(err, g.dev.Resume())
}

func (g *privGadget) Detach() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var present bool
	if err := g.p.c.Call("gadget.present", nil, &present); err != nil || !present {
		return err // nothing to remove: no re-bind
	}
	g.dev.Suspend()
	return errors.Join(g.p.c.Call("gadget.detach", nil, nil), g.dev.Resume())
}

// SetRelative adds or removes the relative mouse.
func (g *privGadget) SetRelative(on bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var present bool
	if err := g.p.c.Call("gadget.relative.present", nil, &present); err != nil || present == on {
		return err // as it should be: no re-bind
	}
	g.dev.Suspend()
	return errors.Join(g.p.c.Call("gadget.relative", map[string]bool{"on": on}, nil), g.dev.Resume())
}

// streamGadget presents an image that stays in the browser (GL-RMQ1).
type streamGadget struct{ *privGadget }

func (g streamGadget) Stream(size int64, cdrom bool) (io.ReadWriteCloser, error) {
	c, err := g.p.c.Stream("gadget.stream", map[string]any{"size": size, "cdrom": cdrom})
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (g streamGadget) Present() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dev.Suspend()
	return errors.Join(g.p.c.Call("gadget.stream.present", nil, nil), g.dev.Resume())
}

// Screen is the front display setting (RM4PE).
func (p *privAPI) Screen() (s screenState) { p.get("screen.get", &s); return }
func (p *privAPI) SetScreen(c settings.ScreenConfig) error {
	return p.c.Call("screen.set", c, nil)
}

// ScreenPick waits for someone to choose a computer on the front display
// and returns its port, 0 if nobody did for a while.
func (p *privAPI) ScreenPick() (port int, err error) {
	err = p.c.Call("screen.pick", nil, &port)
	return
}
