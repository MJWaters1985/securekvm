// SPDX-License-Identifier: GPL-2.0-only

// skvmd is the SecureKVM KVM-over-IP service: HTTPS UI, login, live H.264
// video over WebRTC, USB keyboard/mouse, and device settings. It contacts
// no outside services. Everything is configured from the web settings page;
// the subcommands below are recovery paths over SSH.
//
//	skvmd serve [flags]   run the service (as the unprivileged skvm user)
//	skvmd privd [flags]   run the root helper the service relies on
//	skvmd passwd          set the web password (reads it from stdin)
//	skvmd totp enable     require an authenticator code at login
//	skvmd totp disable    stop requiring it
//	skvmd wifi-run        become the Wi-Fi service, with the saved network and
//	                      its own unprivileged user (S39wifi)
//	skvmd boot-test-slot  restart into the test slot (B) once; the next
//	                      reboot or power cycle returns to the installed slot
//	skvmd update verify <bundle>   check a signed update bundle
//	skvmd update install <bundle>  check it, write it to slot B and start
//	                      the automatic update (skvm-update)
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
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"skvmd/about"
	"skvmd/audit"
	"skvmd/auth"
	"skvmd/certs"
	"skvmd/enroll"
	"skvmd/hid"
	"skvmd/imgstream"
	"skvmd/media"
	"skvmd/priv"
	"skvmd/redirect"
	"skvmd/sandbox"
	"skvmd/settings"
	"skvmd/stream"
	"skvmd/viewer"
	"skvmd/vmedia"
	"skvmd/wifi"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		serve(os.Args[2:])
	case "privd":
		privd(os.Args[2:])
	case "passwd":
		passwd(os.Args[2:])
	case "totp":
		totp(os.Args[2:])
	case "wifi-run": // GL-RMQ1
		wifiRun()
	case "boot-progress": // GL-RMQ1, from S00progress
		bootProgress()
	case "boot-test-slot":
		bootTestSlot(os.Args[2:])
		return
	case "slot": // GL-RMQ1
		slotCmd(os.Args[2:])
	case "update":
		updateCmd(os.Args[2:])
	default:
		usage()
	}
}

// wifiRun becomes wpa_supplicant. Damaged settings are reported, but it starts
// all the same (without a network), so that one can be set up on the screen.
func wifiRun() {
	m := wifi.New(settings.BoardIface(settings.System().Board))
	if err := m.Prepare(); err != nil {
		fmt.Fprintln(os.Stderr, "skvmd wifi-run:", err)
	}
	if _, err := os.Stat(m.ActiveConf); err != nil {
		os.Exit(1)
	}
	fatal(sandbox.Confine(wifi.User, []uint{unix.CAP_NET_ADMIN, unix.CAP_NET_RAW},
		[]string{"/usr/sbin/wpa_supplicant", "-B", "-s", "-D", "nl80211", "-i", m.Iface, "-c", m.ActiveConf}, nil))
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: skvmd serve [flags] | skvmd privd [flags] | skvmd passwd [-data dir] | skvmd totp enable|disable|status [-data dir] | skvmd wifi-run | skvmd boot-progress | skvmd boot-test-slot | skvmd slot [ok|leave] | skvmd update verify|install <bundle>")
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
	legalDir := fs.String("legal", "/usr/share/securekvm/legal", "component license index (About page)")
	audioCard := fs.Int("audio-card", 0, "ALSA card of the HDMI audio input (-1: no audio)")
	audioBitrate := fs.Int("audio-bitrate", 128_000, "Opus bitrate (bits/s)")
	bitrate := fs.Int("bitrate", 6_000_000, "H.264 bitrate (bits/s) at 1080p60; scaled to the input's pixel rate")
	useSyslog := fs.Bool("syslog", false, "log to syslog instead of stderr")
	enableHID := fs.Bool("hid", true, "present a USB keyboard and mouse to the managed computer")
	mediaDir := fs.String("media", "/run/vmedia", "mounted storage for virtual-media images")
	noSandbox := new(bool)
	if devBuild {
		noSandbox = fs.Bool("no-sandbox", false, "development only: skip Landlock and seccomp")
	}
	_ = fs.Parse(args)

	logger := log.New(os.Stderr, "skvmd: ", log.LstdFlags)
	if *useSyslog {
		w, err := syslog.New(syslog.LOG_DAEMON|syslog.LOG_INFO, "skvmd")
		if err != nil {
			logger.Fatalf("syslog: %v", err)
		}
		logger = log.New(w, "", 0)
	}

	// The web service never runs as root: privileged work goes to privd.
	if os.Geteuid() == 0 {
		if err := sandbox.DropTo(priv.User); err != nil {
			logger.Fatalf("dropping privileges: %v", err)
		}
	}
	if *noSandbox {
		if err := sandbox.NoNewPrivs(); err != nil {
			logger.Fatalf("no_new_privs: %v", err)
		}
	} else {
		rules := []sandbox.Rule{
			{Path: *data, Write: true},
			{Path: *mediaDir, Write: true},
			{Path: "/dev", Write: true}, // device nodes; access is limited by their owner and mode
			{Path: *legalDir},
			{Path: "/etc"},
			{Path: "/run/net"}, // hosts and resolv.conf, which /etc links to
			{Path: "/proc"},
			{Path: "/sys"},
			{Path: "/usr/lib"},
			{Path: "/lib"},
		}
		// Re-executes skvmd once, so these hold on every thread (Enter).
		if err := sandbox.Enter(rules); err != nil {
			logger.Fatalf("sandbox: %v", err)
		}
		if err := sandbox.Seccomp(sandbox.Denied); err != nil {
			logger.Fatalf("seccomp: %v", err)
		}
		logger.Print("sandbox: running as " + priv.User + " with no-new-privs, Landlock and seccomp")
	}
	discardFirmware() // an upload left over from before a restart
	pc := &priv.Client{Path: priv.Socket}
	if err := pc.Wait(20 * time.Second); err != nil {
		logger.Fatalf("privileged helper: %v", err)
	}
	p := &privAPI{c: pc, log: logger}

	if err := os.MkdirAll(*data, 0o700); err != nil {
		logger.Fatal(err)
	}
	a, err := auth.Load(filepath.Join(*data, "password"))
	if err != nil {
		logger.Fatal(err)
	}
	if !a.PasswordSet() {
		if left := a.SetupRemaining(); left > 0 {
			logger.Printf("no web password set: the web page offers setup for %s", left.Round(time.Second))
		} else {
			logger.Print("no web password set and the setup window has passed: restart the device, or run 'skvmd passwd'")
		}
	}
	certStore, err := certs.Open(*data, logger)
	if err != nil {
		logger.Fatal(err)
	}
	// The clock is usually unset at boot (no battery-backed clock), so a
	// self-signed certificate made then is replaced once time sync has run,
	// and any self-signed one before it expires.
	go func() {
		for {
			if _, err := certStore.RenewSelfSigned(); err != nil {
				logger.Printf("tls: renewing the self-signed certificate: %v", err)
			}
			time.Sleep(time.Minute)
		}
	}()

	if *bridge == "auto" {
		*bridge = media.FindBridge()
		if *bridge == "" {
			logger.Print("video: HDMI bridge not found; capturing at a fixed mode")
		}
	}
	viewerStore := viewer.Open(*data, logger)
	fixed := media.Mode{Width: *width, Height: *height, MilliHz: *fps * 1000}
	open := func() (stream.Source, error) {
		if *bridge == "" {
			return media.Open(*video, fixed.Width, fixed.Height, fixed.FPS(), viewerStore.Bitrate(*bitrate))
		}
		f, err := media.OpenFollower(*video, *bridge, fixed, viewerStore.Bitrate(*bitrate))
		if err != nil {
			return nil, err
		}
		how := "copied for the encoder"
		if f.Direct() {
			how = "read by the encoder without a copy"
		}
		logger.Printf("video: capturing %s, pictures %s", f.Mode(), how)
		return f, nil
	}
	hub, err := stream.NewHub(open, *udpPort, logger)
	if err == nil && *audioCard >= 0 {
		hub.SetAudio(func() (stream.AudioSource, error) {
			return media.OpenAudio(*audioCard, 0, *audioBitrate)
		}, p.AudioEnabled)
	}
	if err != nil {
		logger.Fatal(err)
	}
	var hidDev *hid.Device
	var typer *hid.Typer
	if *enableHID {
		// privd sets up the gadget and mdev then gives the nodes to group
		// skvm, so allow a moment; video keeps working without them.
		dev, err := hid.Open()
		for i := 0; err != nil && i < 25; i++ {
			time.Sleep(200 * time.Millisecond)
			dev, err = hid.Open()
		}
		if err != nil {
			logger.Printf("usb hid: %v (keyboard/mouse disabled)", err)
		} else {
			defer dev.Close()
			typer = hid.NewTyper(dev)
			hub.SetInput(typer.Live, dev.ReleaseAll)
			logger.Print("usb hid: keyboard and mouse ready")
			hidDev = dev
			go keepAwake(dev, viewerStore, logger)
		}
	}
	var gadget vmedia.Gadget = noGadget{}
	setRelative := func(on bool) error {
		if on {
			return errors.New("the USB gadget is not available")
		}
		return nil
	}
	var pg *privGadget
	if hidDev != nil {
		pg = &privGadget{p: p, dev: hidDev}
		gadget = pg
		setRelative = pg.SetRelative
		if err := setRelative(viewerStore.AnyRelative()); err != nil {
			logger.Printf("relative mouse: %v", err)
		}
	}
	vmStore := vmedia.Open(*mediaDir, gadget)
	if !vmStore.Available() {
		logger.Printf("virtual media: %s not mounted; uploads disabled", *mediaDir)
	}

	al := audit.Open(*data, logger)
	hub.SetEvents(al.Record)
	var stream *imgstream.Manager
	if hidDev != nil && imgstream.Supported() {
		stream = &imgstream.Manager{Gadget: streamGadget{pg},
			Alive: a.Attached, Event: al.Record, Logf: logger.Printf}
		go stream.Run()
	}
	// Streams end with their login session: logout and password changes
	// check at once (server.go); expiry is caught here.
	go func() {
		for range time.Tick(5 * time.Second) {
			hub.CheckSessions()
		}
	}()
	al.Record("service_start", "", "")

	// Things privd did on its own (a network change that timed out) go to
	// the audit log.
	go func() {
		for {
			for _, e := range p.Events() {
				al.Record(e.Event, "", e.Detail)
			}
			time.Sleep(2 * time.Second)
		}
	}()
	redir := redirect.New(*data, *httpListen, logger)
	redir.Start()

	legal, err := about.Load(*legalDir)
	if err != nil {
		logger.Printf("about: %v", err)
		legal, _ = about.Load("/nonexistent")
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
	handlers := &server{
		auth: a, hub: hub, audit: al, log: logger, certs: certStore,
		priv: p, redirect: redir, enroll: enroll.New(), media: vmStore,
		inputMode: inputMode, legal: legal, typer: typer,
		stream: stream, streamOnly: settings.BoardStreamsMedia(settings.System().Board),
		viewer: viewerStore, bitrate: *bitrate, setRelative: setRelative,
		frontTouch: p.Screen().Touch,
	}
	handlers.moveNames()
	if handlers.frontTouch {
		go handlers.followFront()
	}
	if settings.System().Board == "rmq1" {
		// Only root can look inside, but anyone may see that it exists.
		handlers.updateTesting = func() bool { _, err := os.Stat(updateDir); return err == nil }
	}
	if sw, _ := settings.Switch(); sw.Present {
		go handlers.followButton()
		go handlers.reportViewers()
	} else if settings.System().Board == "rmq1" { // its screen shows it
		go handlers.reportViewers()
	}
	srv := newServer(*listen, handlers)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		hub.Close()
		_ = srv.Shutdown(context.Background())
	}()
	logger.Printf("listening on %s (https), webrtc udp %d", *listen, *udpPort)
	if err := p.LEDReady(); err != nil {
		logger.Printf("status led: %v", err)
	}
	if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, errServerClosed) {
		logger.Fatal(err)
	}
}

// How long a computer that is kept awake goes without input before the
// pointer moves: less than the shortest usual screen timeout, one minute.
const awakeIdle = 50 * time.Second

// keepAwake moves the pointer now and then on the computer in use, if the
// owner chose that for its port. The switch connects USB to one computer at
// a time, so the others can't be reached.
func keepAwake(dev *hid.Device, vs *viewer.Store, logger *log.Logger) {
	failed := false
	for range time.Tick(5 * time.Second) {
		port := 1 // boards without a switch
		sw, err := settings.Switch()
		if err == nil && sw.Present {
			port = sw.Port
		}
		if err == nil && vs.KeepAwake(port) {
			_, err = dev.Jiggle(awakeIdle, vs.Relative(port))
		}
		if err != nil && !failed {
			logger.Printf("keep awake: %v", err)
		}
		failed = err != nil
	}
}

func passwd(args []string) {
	fs := flag.NewFlagSet("passwd", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory")
	_ = fs.Parse(args)
	asServiceUser()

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
	asServiceUser()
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
	reason := fs.String("reason", "via ssh", "why, for the audit log")
	_ = fs.Parse(args)
	audit.Open(*data, nil).Record("boot_test_slot", "", *reason)
	if uid, gid, err := sandbox.Lookup(priv.User); err == nil { // keep the log the service's
		for _, f := range []string{"audit.log", "audit.log.1"} {
			_ = os.Chown(filepath.Join(*data, f), uid, gid)
		}
	}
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

// asServiceUser makes the SSH recovery commands write /data/skvmd as the
// service's own user, so the files stay readable by skvmd.
func asServiceUser() {
	if os.Geteuid() != 0 {
		return
	}
	if err := sandbox.DropTo(priv.User); err != nil {
		fatal(fmt.Errorf("switching to user %s: %w", priv.User, err))
	}
}
