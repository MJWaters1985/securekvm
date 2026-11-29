// SPDX-License-Identifier: GPL-2.0-only

// skvmd is the securekvm KVM-over-IP service: HTTPS UI, login, and live
// H.264 video over WebRTC. It contacts no outside services.
//
//	skvmd serve [flags]   run the service
//	skvmd passwd          set the web password (reads it from stdin)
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

	"golang.org/x/term"

	"skvmd/auth"
	"skvmd/hid"
	"skvmd/media"
	"skvmd/stream"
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
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: skvmd serve [flags] | skvmd passwd [-data dir]")
	os.Exit(2)
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	data := fs.String("data", "/data/skvmd", "state directory (password, TLS certificate)")
	listen := fs.String("listen", ":443", "HTTPS listen address")
	udpPort := fs.Int("webrtc-port", 8443, "UDP port for WebRTC media")
	video := fs.String("video", "/dev/video0", "V4L2 capture device")
	width := fs.Int("width", 1920, "capture width")
	height := fs.Int("height", 1080, "capture height")
	fps := fs.Int("fps", 60, "frame rate")
	bitrate := fs.Int("bitrate", 6_000_000, "H.264 bitrate (bits/s)")
	useSyslog := fs.Bool("syslog", false, "log to syslog instead of stderr")
	enableHID := fs.Bool("hid", true, "present a USB keyboard and mouse to the managed computer")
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
	tlsCfg, err := loadTLS(*data, logger)
	if err != nil {
		logger.Fatal(err)
	}

	open := func() (stream.Source, error) {
		return media.Open(*video, *width, *height, *fps, *bitrate)
	}
	hub, err := stream.NewHub(open, *udpPort, logger)
	if err != nil {
		logger.Fatal(err)
	}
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
		}
	}

	srv := newServer(*listen, tlsCfg, a, hub, logger)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		hub.Close()
		_ = srv.Shutdown(context.Background())
	}()
	logger.Printf("listening on %s (https), webrtc udp %d", *listen, *udpPort)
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
	fmt.Fprintln(os.Stderr, "password set; restart skvmd (or reboot) to apply and end existing sessions")
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "skvmd:", err)
	os.Exit(1)
}
