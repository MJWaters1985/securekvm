// SPDX-License-Identifier: GPL-2.0-only

package priv

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"syscall"
	"time"
)

// Handler serves one method: args is the raw JSON argument (may be empty).
type Handler func(args json.RawMessage) (any, error)

// StreamHandler serves a method that keeps its connection: once the caller
// has been told it succeeded, run gets the connection, which belongs to the
// method from then on. It is closed when run returns.
type StreamHandler func(args json.RawMessage, c *net.UnixConn) (run func(), err error)

// Server answers requests from one allowed uid.
type Server struct {
	Handlers map[string]Handler
	Streams  map[string]StreamHandler
	UID      int // only this uid (skvm) may call
	Log      *log.Logger
}

// Listen creates the socket: dir root:gid 0750, socket root:gid 0660.
func Listen(path, dir string, gid int) (*net.UnixListener, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	if err := os.Chown(dir, 0, gid); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		return nil, err
	}
	_ = os.Remove(path)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chown(path, 0, gid); err != nil {
		l.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Serve handles connections until the listener closes.
func (s *Server) Serve(l *net.UnixListener) error {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return err
		}
		go s.handle(c)
	}
}

func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if cerr != nil {
		return -1, cerr
	}
	return int(cred.Uid), nil
}

func (s *Server) handle(c *net.UnixConn) {
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || uid != s.UID {
		s.Log.Printf("privd: refused connection from uid %d (%v)", uid, err)
		return
	}
	_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
	var req Request
	if err := json.NewDecoder(io.LimitReader(c, maxMessage)).Decode(&req); err != nil {
		return
	}
	if h, ok := s.Streams[req.Method]; ok {
		s.stream(h, req, c)
		return
	}
	resp := s.call(req)
	_ = json.NewEncoder(c).Encode(resp)
}

func (s *Server) stream(h StreamHandler, req Request, c *net.UnixConn) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Printf("privd: %s: panic: %v", req.Method, r)
		}
	}()
	run, err := h(req.Args, c)
	if err != nil {
		_ = json.NewEncoder(c).Encode(Response{Error: err.Error()})
		return
	}
	// run also cleans up, so it is called even if the caller has gone.
	_ = json.NewEncoder(c).Encode(Response{})
	_ = c.SetDeadline(time.Time{})
	run()
}

func (s *Server) call(req Request) (resp Response) {
	h, ok := s.Handlers[req.Method]
	if !ok {
		return Response{Error: fmt.Sprintf("unknown method %q", req.Method)}
	}
	defer func() {
		if r := recover(); r != nil {
			s.Log.Printf("privd: %s: panic: %v", req.Method, r)
			resp = Response{Error: "internal error"}
		}
	}()
	out, err := h(req.Args)
	if err != nil {
		return Response{Error: err.Error()}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{Result: b}
}

// Args decodes a request's arguments strictly (no unknown fields).
func Args(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return errors.New("missing arguments")
	}
	d := json.NewDecoder(bytesReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(v)
}
