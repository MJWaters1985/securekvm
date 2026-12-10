// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"errors"
	"log"
	"path/filepath"
	"time"

	"skvmd/confirm"
	"skvmd/priv"
	"skvmd/settings"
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
// or settings.reset, with that change's fields.
type confirmArgs struct {
	Op           string `json:"op"`
	From         string `json:"from"`
	Enabled      bool   `json:"enabled,omitempty"`
	Password     bool   `json:"password,omitempty"`
	Pubkey       bool   `json:"pubkey,omitempty"`
	Text         string `json:"text,omitempty"`
	RootPassword string `json:"rootPassword,omitempty"`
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
type privGadget struct {
	p   *privAPI
	dev hidSuspender
}

type hidSuspender interface {
	Suspend()
	Resume() error
}

func (g privGadget) Attach(path string, cdrom bool) error {
	g.dev.Suspend()
	err := g.p.c.Call("gadget.attach", map[string]any{"name": filepath.Base(path), "cdrom": cdrom}, nil)
	return errors.Join(err, g.dev.Resume())
}

func (g privGadget) Detach() error {
	var present bool
	if err := g.p.c.Call("gadget.present", nil, &present); err != nil || !present {
		return err // nothing to remove: no re-bind
	}
	g.dev.Suspend()
	return errors.Join(g.p.c.Call("gadget.detach", nil, nil), g.dev.Resume())
}

// Screen is the front display setting (RM4PE).
func (p *privAPI) Screen() (s screenState) { p.get("screen.get", &s); return }
func (p *privAPI) SetScreen(c settings.ScreenConfig) error {
	return p.c.Call("screen.set", c, nil)
}
