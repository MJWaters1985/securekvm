// SPDX-License-Identifier: GPL-2.0-only

// skvmd is the securekvm KVM-over-IP service: HTTPS UI, login, live H.264
// video over WebRTC, USB keyboard/mouse, and device settings. It contacts
// no outside services. Everything is configured from the web settings page;
// the subcommands below are recovery paths over SSH.
//
//	skvmd serve [flags]   run the service
//	skvmd passwd          set the web password (reads it from stdin)
//	skvmd totp enable     require an authenticator code at login
//	skvmd totp disable    stop requiring it
//	skvmd boot-test-slot  restart into the test slot (B) once; the next
//	                      reboot or power cycle returns to the installed slot
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/syslog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/term"

	"skvmd/audit"
	"skvmd/auth"
	"skvmd/certs"
	"skvmd/enroll"
	"skvmd/hid"
	"skvmd/led"
	"skvmd/media"
	"skvmd/redirect"
	"skvmd/settings"
	"skvmd/stream"
	"skvmd/vmedia"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "passwd":
		passwd(os.Args[2:])
	case "totp":
		totp(os.Args[2:])
	case "boot-test-slot":
		bootTestSlot(os.Args[2:])
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: skvmd serve [flags] | skvmd passwd [-data dir] | skvmd totp enable|disable|status [-data dir] | skvmd boot-test-slot")
	os.Exit(2)
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory (password, TLS certificate)")
	listen := fs.String("listen", ":443", "HTTPS listen address")
	httpListen := fs.String("http-listen", ":80", "address for the optional HTTP-to-HTTPS redirect")
	udpPort := fs.Int("webrtc-port", 8443, "UDP port for WebRTC media")
	video := fs.String("video", "/dev/video0", "V4L2 capture device")
	bridge := fs.String("bridge", "auto", "V4L2 subdev of the HDMI bridge (capture follows its input mode); \"\" for a fixed mode")
	width := fs.Int("width", 1920, "capture width (fixed mode, or before a signal is detected)")
	height := fs.Int("height", 1080, "capture height (fixed mode, or before a signal is detected)")
	fps := fs.Int("fps", 60, "frame rate (fixed mode, or before a signal is detected)")
	ledSpec := fs.String("led", "gpio5:26,27", "status LED GPIO lines chip:blue,white, each lit when low (\"\" for none)")
	audioCard := fs.Int("audio-card", 0, "ALSA card of the HDMI audio input (-1: no audio)")
	audioBitrate := fs.Int("audio-bitrate", 128_000, "Opus bitrate (bits/s)")
	bitrate := fs.Int("bitrate", 6_000_000, "H.264 bitrate (bits/s) at 1080p60; scaled to the input's pixel rate")
	useSyslog := fs.Bool("syslog", false, "log to syslog instead of stderr")
	enableHID := fs.Bool("hid", true, "present a USB keyboard and mouse to the managed computer")
	mediaDir := fs.String("media", "/run/vmedia", "mounted storage for virtual-media images")
	_ = fs.Parse(args)

	logger := log.New(os.Stderr, "skvmd: ", log.LstdFlags)
	if *useSyslog {
		w, err := syslog.New(syslog.LOG_DAEMON|syslog.LOG_INFO, "skvmd")
		if err != nil {
			logger.Fatalf("syslog: %v", err)
		}
		logger = log.New(w, "", 0)
	}

	if err := os.MkdirAll(*data, 0o700); err != nil {
		logger.Fatal(err)
	}
	a, err := auth.Load(filepath.Join(*data, "password"))
	if err != nil {
		logger.Fatal(err)
	}
	if !a.PasswordSet() {
		logger.Print("no web password set: web login disabled until 'skvmd passwd' is run over SSH")
	}
	certStore, err := certs.Open(*data, logger)
	if err != nil {
		logger.Fatal(err)
	}

	if *bridge == "auto" {
		*bridge = media.FindBridge()
		if *bridge == "" {
			logger.Print("video: HDMI bridge not found; capturing at a fixed mode")
		}
	}
	fixed := media.Mode{Width: *width, Height: *height, MilliHz: *fps * 1000}
	open := func() (stream.Source, error) {
		if *bridge == "" {
			return media.Open(*video, fixed.Width, fixed.Height, fixed.FPS(), *bitrate)
		}
		return media.OpenFollower(*video, *bridge, fixed, *bitrate)
	}
	hub, err := stream.NewHub(open, *udpPort, logger)
	if err == nil && *audioCard >= 0 {
		hub.SetAudio(func() (stream.AudioSource, error) {
			return media.OpenAudio(*audioCard, 0, *audioBitrate)
		}, settings.AudioEnabled)
	}
	if err != nil {
		logger.Fatal(err)
	}
	var hidDev *hid.Device
	if *enableHID {
		// Video keeps working if the USB side cannot be set up.
		if err := hid.Setup(); err != nil {
			logger.Printf("usb hid: %v (keyboard/mouse disabled)", err)
		} else if dev, err := hid.Open(); err != nil {
			logger.Printf("usb hid: %v (keyboard/mouse disabled)", err)
		} else {
			defer dev.Close()
			hub.SetInput(func(m []byte) error { return hid.Dispatch(dev, m) }, dev.ReleaseAll)
			logger.Print("usb hid: keyboard and mouse ready")
			hidDev = dev
		}
	}
	var gadget vmedia.Gadget = noGadget{}
	if hidDev != nil {
		gadget = usbStorage{hidDev}
	}
	vmStore := vmedia.Open(*mediaDir, gadget)
	if !vmStore.Available() {
		logger.Printf("virtual media: %s not mounted; uploads disabled", *mediaDir)
	}

	al := audit.Open(*data, logger)
	hub.SetEvents(al.Record)
	al.Record("service_start", "", "")

	netMgr := settings.NewNetworkManager(func(reason string) {
		al.Record("network_reverted", "", reason)
	})
	if netMgr.RecoverStaleTrial() {
		al.Record("network_reverted", "", "unconfirmed change found at start")
	}
	redir := redirect.New(*data, *httpListen, logger)
	redir.Start()

	// Status LED: blue while starting (as the boot loader left it), white
	// once serving, or off if turned off in the settings.
	var statusLED *led.LED
	if *ledSpec != "" {
		if sp, err := led.ParseSpec(*ledSpec); err != nil {
			logger.Print(err)
		} else if l, err := led.Open(sp, led.Blue); err != nil {
			logger.Printf("status led: %v", err)
		} else {
			statusLED = l
			defer l.Close()
		}
	}

	inputMode := func() string {
		if *bridge == "" {
			return ""
		}
		m, err := media.QueryInput(*bridge)
		if err != nil {
			return "no signal"
		}
		return m.String()
	}
	srv := newServer(*listen, &server{
		auth: a, hub: hub, audit: al, log: logger, certs: certStore,
		net: netMgr, redirect: redir, enroll: enroll.New(), media: vmStore,
		inputMode: inputMode, led: statusLED,
	})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		hub.Close()
		_ = srv.Shutdown(context.Background())
	}()
	logger.Printf("listening on %s (https), webrtc udp %d", *listen, *udpPort)
	if statusLED != nil {
		c := led.Off
		if settings.LEDEnabled() {
			c = led.White
		}
		if err := statusLED.Set(c); err != nil {
			logger.Printf("status led: %v", err)
		}
	}
	if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, errServerClosed) {
		logger.Fatal(err)
	}
}

func passwd(args []string) {
	fs := flag.NewFlagSet("passwd", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory")
	_ = fs.Parse(args)

	read := func(prompt string) string {
		if term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			if err != nil {
				fatal(err)
			}
			return string(b)
		}
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			fatal(err)
		}
		return strings.TrimRight(line, "\r\n")
	}
	pw := read("New web password: ")
	if err := auth.ValidatePassword(pw); err != nil {
		fatal(err)
	}
	if term.IsTerminal(int(os.Stdin.Fd())) && read("Again: ") != pw {
		fatal(errors.New("passwords do not match"))
	}
	if err := auth.SetPassword(filepath.Join(*data, "password"), pw); err != nil {
		fatal(err)
	}
	audit.Open(*data, nil).Record("password_changed", "", "via ssh")
	fmt.Fprintln(os.Stderr, "password set; restart skvmd (or reboot) to apply and end existing sessions")
}

func totp(args []string) {
	if len(args) < 1 {
		usage()
	}
	fs := flag.NewFlagSet("totp", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory")
	_ = fs.Parse(args[1:])
	a, err := auth.Load(filepath.Join(*data, "password"))
	if err != nil {
		fatal(err)
	}
	al := audit.Open(*data, nil)

	switch args[0] {
	case "status":
		if a.TOTPEnabled() {
			fmt.Println("enabled")
		} else {
			fmt.Println("disabled")
		}
	case "disable":
		if err := auth.SetTOTP(*data, ""); err != nil {
			fatal(err)
		}
		al.Record("totp_disabled", "", "via ssh")
		fmt.Fprintln(os.Stderr, "authenticator codes are no longer required")
	case "enable":
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			fatal(err)
		}
		host, _ := os.Hostname()
		fmt.Fprintln(os.Stderr, "Add this to your authenticator app (TOTP, SHA1, 6 digits, 30 s):")
		fmt.Fprintln(os.Stderr, "  secret:", secret)
		fmt.Fprintln(os.Stderr, "  URI:   ", auth.TOTPURI(secret, "admin@"+host))
		in := bufio.NewReader(os.Stdin)
		for tries := 0; tries < 3; tries++ {
			fmt.Fprint(os.Stderr, "Enter the 6-digit code it shows: ")
			line, err := in.ReadString('\n')
			if err != nil && line == "" {
				fatal(errors.New("no code entered; TOTP not enabled"))
			}
			if auth.VerifyTOTP(secret, strings.TrimSpace(line)) {
				if err := auth.SetTOTP(*data, secret); err != nil {
					fatal(err)
				}
				al.Record("totp_enabled", "", "via ssh")
				fmt.Fprintln(os.Stderr, "TOTP enabled: logins now need the password and a code")
				return
			}
			fmt.Fprintln(os.Stderr, "That code does not match (is the KVM's clock right?).")
		}
		fatal(errors.New("TOTP not enabled"))
	default:
		usage()
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "skvmd:", err)
	os.Exit(1)
}

// usbStorage attaches virtual media through the USB gadget. Each change
// re-binds the gadget, which deletes and recreates the keyboard and mouse
// nodes: they are closed first and reopened after (also when the change
// failed, since the gadget is bound again either way).
type usbStorage struct{ dev *hid.Device }

func (u usbStorage) rebind(change func() error) error {
	u.dev.Suspend()
	return errors.Join(change(), u.dev.Resume())
}

func (u usbStorage) Attach(path string, cdrom bool) error {
	return u.rebind(func() error { return hid.AttachStorage(path, cdrom) })
}

func (u usbStorage) Detach() error {
	if !hid.StoragePresent() {
		return nil // nothing to remove: no re-bind needed
	}
	return u.rebind(hid.DetachStorage)
}

// noGadget is used when the USB gadget could not be set up.
type noGadget struct{}

func (noGadget) Attach(string, bool) error { return errors.New("the USB gadget is not available") }
func (noGadget) Detach() error             { return nil }

// bootTestSlot restarts with the Rockchip reboot reason "recovery", which the
// stock U-Boot honours for one boot: it loads the FIT on 'recovery' (slot B,
// root on 'backup'). The reason lives in the PMU and is lost on power-off,
// so any later reboot or power cycle starts the installed slot (A) again.
func bootTestSlot(args []string) {
	fs := flag.NewFlagSet("boot-test-slot", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory (audit log)")
	_ = fs.Parse(args)
	audit.Open(*data, nil).Record("boot_test_slot", "", "via ssh")
	fmt.Println("restarting into the test slot once; a reboot or power cycle returns to the installed slot")
	syscall.Sync()
	// Best effort: leave the writable filesystems clean.
	for _, m := range []string{"/run/vmedia", "/data"} {
		_ = syscall.Mount("", m, "", syscall.MS_REMOUNT|syscall.MS_RDONLY, "")
	}
	syscall.Sync()
	arg := []byte("recovery\x00")
	_, _, errno := syscall.Syscall6(syscall.SYS_REBOOT,
		syscall.LINUX_REBOOT_MAGIC1, syscall.LINUX_REBOOT_MAGIC2,
		syscall.LINUX_REBOOT_CMD_RESTART2, uintptr(unsafe.Pointer(&arg[0])), 0, 0)
	fmt.Fprintf(os.Stderr, "reboot: %v\n", errno)
	os.Exit(1)
}
