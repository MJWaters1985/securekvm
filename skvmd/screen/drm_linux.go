// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A minimal DRM/KMS client: one dumb (CPU-drawn) XRGB8888 buffer shown on
// the DSI connector (RM4PE), or on the display the boot loader left running
// (RMQ1: the kernel's simpledrm, whose connector has no type). Until it sets the CRTC, the display keeps the boot
// logo U-Boot drew.

const (
	ioctlGetResources = 0xC04064A0
	ioctlSetCrtc      = 0xC06864A2
	ioctlGetEncoder   = 0xC01464A6
	ioctlGetConnector = 0xC05064A7
	ioctlAddFB        = 0xC01C64AE
	ioctlCreateDumb   = 0xC02064B2
	ioctlMapDumb      = 0xC01064B3
	ioctlDirtyFB      = 0xC01864B1
	ioctlCloseFB      = 0xC00864D0
	ioctlSetMaster    = 0x641E

	connectorUnknown = 0
	connectorDSI     = 16
)

type modeInfo struct {
	Clock                                         uint32
	Hdisplay, HsyncStart, HsyncEnd, Htotal, Hskew uint16
	Vdisplay, VsyncStart, VsyncEnd, Vtotal, Vscan uint16
	Vrefresh, Flags, Type                         uint32
	Name                                          [32]byte
}

type cardRes struct {
	FbIDPtr, CrtcIDPtr, ConnectorIDPtr, EncoderIDPtr     uint64
	CountFbs, CountCrtcs, CountConnectors, CountEncoders uint32
	MinWidth, MaxWidth, MinHeight, MaxHeight             uint32
}

type getConnector struct {
	EncodersPtr, ModesPtr, PropsPtr, PropValuesPtr          uint64
	CountModes, CountProps, CountEncoders, EncoderID        uint32
	ConnectorID, ConnectorType, ConnectorTypeID, Connection uint32
	MmWidth, MmHeight, Subpixel, Pad                        uint32
}

type getEncoder struct {
	EncoderID, EncoderType, CrtcID, PossibleCrtcs, PossibleClones uint32
}

type createDumb struct {
	Height, Width, Bpp, Flags, Handle, Pitch uint32
	Size                                     uint64
}

type mapDumb struct {
	Handle, Pad uint32
	Offset      uint64
}

type fbCmd struct {
	FbID, Width, Height, Pitch, Bpp, Depth, Handle uint32
}

type setCrtc struct {
	SetConnectorsPtr                                          uint64
	CountConnectors, CrtcID, FbID, X, Y, GammaSize, ModeValid uint32
	Mode                                                      modeInfo
}

// dirtyFB (no rectangles): the whole framebuffer changed.
type dirtyFB struct {
	FbID, Flags, Color, NumClips uint32
	ClipsPtr                     uint64
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	for {
		_, _, e := unix.Syscall(unix.SYS_IOCTL, fd, req, uintptr(arg))
		if e == unix.EINTR || e == unix.EAGAIN {
			continue
		}
		if e != 0 {
			return e
		}
		return nil
	}
}

func ptr[T any](s []T) uint64 {
	if len(s) == 0 {
		return 0
	}
	return uint64(uintptr(unsafe.Pointer(&s[0])))
}

// Display is the panel with one framebuffer on it.
type Display struct {
	f     *os.File
	buf   []byte
	pitch int
	w, h  int
	crtc  uint32
	fb    uint32
	conn  uint32
	mode  modeInfo
	shown bool
	flush bool // simpledrm shows a copy, made when it is told to
	wait  bool // for another program that is showing something
	kept  bool // see Keep
}

// Open finds the DSI connector on /dev/dri/card* and makes a framebuffer
// for it (not shown until the first Show).
func Open() (*Display, error) {
	var lastErr error = errors.New("no DSI display")
	for i := 0; i < 4; i++ {
		f, err := os.OpenFile(fmt.Sprintf("/dev/dri/card%d", i), os.O_RDWR|unix.O_CLOEXEC, 0)
		if err != nil {
			if !os.IsNotExist(err) {
				lastErr = err
			}
			continue
		}
		d, err := setup(f)
		if err == nil {
			return d, nil
		}
		lastErr = err
		f.Close()
	}
	return nil, lastErr
}

func setup(f *os.File) (*Display, error) {
	fd := f.Fd()
	var res cardRes
	if err := ioctl(fd, ioctlGetResources, unsafe.Pointer(&res)); err != nil {
		return nil, fmt.Errorf("drm resources: %w", err)
	}
	crtcs := make([]uint32, res.CountCrtcs)
	conns := make([]uint32, res.CountConnectors)
	encs := make([]uint32, res.CountEncoders)
	res2 := cardRes{CrtcIDPtr: ptr(crtcs), ConnectorIDPtr: ptr(conns), EncoderIDPtr: ptr(encs),
		CountCrtcs: res.CountCrtcs, CountConnectors: res.CountConnectors, CountEncoders: res.CountEncoders}
	err := ioctl(fd, ioctlGetResources, unsafe.Pointer(&res2))
	runtime.KeepAlive(crtcs)
	runtime.KeepAlive(conns)
	runtime.KeepAlive(encs)
	if err != nil {
		return nil, fmt.Errorf("drm resources: %w", err)
	}
	for _, id := range conns[:min(len(conns), int(res2.CountConnectors))] {
		c := getConnector{ConnectorID: id}
		if err := ioctl(fd, ioctlGetConnector, unsafe.Pointer(&c)); err != nil {
			continue
		}
		if c.ConnectorType != connectorDSI && c.ConnectorType != connectorUnknown || c.CountModes == 0 {
			continue
		}
		modes := make([]modeInfo, c.CountModes)
		cencs := make([]uint32, max(c.CountEncoders, 1))
		c2 := getConnector{ConnectorID: id, ModesPtr: ptr(modes), CountModes: c.CountModes,
			EncodersPtr: ptr(cencs), CountEncoders: c.CountEncoders}
		err := ioctl(fd, ioctlGetConnector, unsafe.Pointer(&c2))
		runtime.KeepAlive(modes)
		runtime.KeepAlive(cencs)
		if err != nil || c2.CountModes == 0 {
			continue
		}
		crtc := uint32(0)
		for _, eid := range cencs[:min(len(cencs), int(c2.CountEncoders))] {
			e := getEncoder{EncoderID: eid}
			if ioctl(fd, ioctlGetEncoder, unsafe.Pointer(&e)) != nil {
				continue
			}
			if e.CrtcID != 0 {
				crtc = e.CrtcID
				break
			}
			for i, cid := range crtcs {
				if e.PossibleCrtcs&(1<<i) != 0 {
					crtc = cid
					break
				}
			}
			if crtc != 0 {
				break
			}
		}
		if crtc == 0 {
			return nil, errors.New("drm: no CRTC for the DSI connector")
		}
		d, err := newFB(f, id, crtc, modes[0])
		if err == nil {
			d.flush = c.ConnectorType == connectorUnknown
		}
		return d, err
	}
	return nil, errors.New("no DSI display")
}

func newFB(f *os.File, conn, crtc uint32, mode modeInfo) (*Display, error) {
	fd := f.Fd()
	w, h := int(mode.Hdisplay), int(mode.Vdisplay)
	cd := createDumb{Width: uint32(w), Height: uint32(h), Bpp: 32}
	if err := ioctl(fd, ioctlCreateDumb, unsafe.Pointer(&cd)); err != nil {
		return nil, fmt.Errorf("drm dumb buffer: %w", err)
	}
	fc := fbCmd{Width: uint32(w), Height: uint32(h), Pitch: cd.Pitch, Bpp: 32, Depth: 24, Handle: cd.Handle}
	if err := ioctl(fd, ioctlAddFB, unsafe.Pointer(&fc)); err != nil {
		return nil, fmt.Errorf("drm framebuffer: %w", err)
	}
	md := mapDumb{Handle: cd.Handle}
	if err := ioctl(fd, ioctlMapDumb, unsafe.Pointer(&md)); err != nil {
		return nil, fmt.Errorf("drm map: %w", err)
	}
	buf, err := unix.Mmap(int(fd), int64(md.Offset), int(cd.Size), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("drm mmap: %w", err)
	}
	return &Display{f: f, buf: buf, pitch: int(cd.Pitch), w: w, h: h, crtc: crtc, fb: fc.FbID, conn: conn, mode: mode}, nil
}

// Size is the panel's size in pixels.
func (d *Display) Size() (int, int) { return d.w, d.h }

// Show copies a panel-layout image into the framebuffer and, the first
// time, puts the framebuffer on the screen.
func (d *Display) Show(img *image.RGBA) error {
	b := img.Bounds()
	for y := 0; y < d.h && y < b.Dy(); y++ {
		row := d.buf[y*d.pitch:]
		for x := 0; x < d.w && x < b.Dx(); x++ {
			s := img.PixOffset(x, y)
			o := x * 4
			row[o], row[o+1], row[o+2], row[o+3] = img.Pix[s+2], img.Pix[s+1], img.Pix[s], 0xff
		}
	}
	if d.shown {
		if d.flush {
			if err := ioctl(d.f.Fd(), ioctlDirtyFB, unsafe.Pointer(&dirtyFB{FbID: d.fb})); err != nil {
				return fmt.Errorf("drm update: %w", err)
			}
		}
		return nil
	}
	conns := []uint32{d.conn}
	sc := setCrtc{SetConnectorsPtr: ptr(conns), CountConnectors: 1, CrtcID: d.crtc, FbID: d.fb, ModeValid: 1, Mode: d.mode}
	err := ioctl(d.f.Fd(), ioctlSetCrtc, unsafe.Pointer(&sc))
	// Another program was just showing something (ShowOnce) when this one
	// opened the display: take over once it is done.
	for i := 0; errors.Is(err, unix.EACCES) && i < 20; i++ {
		if ioctl(d.f.Fd(), ioctlSetMaster, nil) == nil {
			err = ioctl(d.f.Fd(), ioctlSetCrtc, unsafe.Pointer(&sc))
			break
		}
		if !d.wait {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	runtime.KeepAlive(conns)
	if err != nil {
		return fmt.Errorf("drm set crtc: %w", err)
	}
	d.shown = true
	return nil
}

// Keep leaves what is on the screen there when this program ends; otherwise
// the kernel turns the display off (black) then.
func (d *Display) Keep() error {
	if !d.shown || d.kept {
		return nil
	}
	if err := ioctl(d.f.Fd(), ioctlCloseFB, unsafe.Pointer(&[2]uint32{d.fb, 0})); err != nil {
		return fmt.Errorf("drm close framebuffer: %w", err)
	}
	d.kept = true
	return nil
}

// Close gives the display back.
func (d *Display) Close() error {
	_ = unix.Munmap(d.buf)
	d.buf = nil
	return d.f.Close()
}

// Restart turns the display pipeline off and on again (CRTC off, then the
// framebuffer and mode again): the kernel resets the panel and sends its
// init sequence. The framebuffer keeps what was drawn.
func (d *Display) Restart() error {
	off := setCrtc{CrtcID: d.crtc}
	if err := ioctl(d.f.Fd(), ioctlSetCrtc, unsafe.Pointer(&off)); err != nil {
		return fmt.Errorf("drm crtc off: %w", err)
	}
	conns := []uint32{d.conn}
	sc := setCrtc{SetConnectorsPtr: ptr(conns), CountConnectors: 1, CrtcID: d.crtc, FbID: d.fb, ModeValid: 1, Mode: d.mode}
	err := ioctl(d.f.Fd(), ioctlSetCrtc, unsafe.Pointer(&sc))
	runtime.KeepAlive(conns)
	if err != nil {
		d.shown = false
		return fmt.Errorf("drm set crtc: %w", err)
	}
	d.shown = true
	return nil
}

// Shown reports whether the framebuffer is on the screen.
func (d *Display) Shown() bool { return d.shown }
