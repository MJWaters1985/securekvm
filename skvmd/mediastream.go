// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"skvmd/imgstream"
	"skvmd/vmedia"
)

// Virtual media from the browser (GL-RMQ1, which has no storage for images).
// The page opens a WebSocket and names a file; the KVM then asks for parts of
// it. Text messages are JSON, binary messages are:
//
//	KVM to browser:  id (4 bytes), length (4), offset (8), big-endian
//	browser to KVM:  id (4 bytes), data; no data: that part cannot be read

const wsWriteTime = 10 * time.Second

type wsConn struct {
	c   *websocket.Conn
	ctx context.Context
	buf []byte
}

func (w *wsConn) write(typ websocket.MessageType, b []byte) error {
	ctx, cancel := context.WithTimeout(w.ctx, wsWriteTime)
	defer cancel()
	return w.c.Write(ctx, typ, b)
}

func (w *wsConn) Request(id uint32, off int64, n int) error {
	var b [16]byte
	binary.BigEndian.PutUint32(b[0:], id)
	binary.BigEndian.PutUint32(b[4:], uint32(n))
	binary.BigEndian.PutUint64(b[8:], uint64(off))
	return w.write(websocket.MessageBinary, b[:])
}

func (w *wsConn) Answer() (uint32, []byte, error) {
	typ, r, err := w.c.Reader(w.ctx)
	if err != nil {
		return 0, nil, err
	}
	n := 0
	for {
		m, err := r.Read(w.buf[n:])
		n += m
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, nil, err
		}
		if n == len(w.buf) {
			return 0, nil, errors.New("answer too long")
		}
	}
	if typ != websocket.MessageBinary || n < 4 {
		return 0, nil, errors.New("bad answer")
	}
	return binary.BigEndian.Uint32(w.buf), w.buf[4:n], nil
}

// wsEjected tells the page not to connect again.
const wsEjected websocket.StatusCode = 4000

func (w *wsConn) Close(reason string) {
	code := websocket.StatusGoingAway
	if reason == imgstream.Ejected {
		code = wsEjected
	}
	_ = w.c.Close(code, reason)
}

func (w *wsConn) say(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.write(websocket.MessageText, b)
}

func (s *server) handleMediaStream(w http.ResponseWriter, r *http.Request) {
	if s.stream == nil {
		writeErr(w, http.StatusNotFound, "this device cannot stream images")
		return
	}
	// A browser may go on providing its image after its session idled out,
	// but not attach another.
	owner := s.token(r)
	if !s.auth.Attached(owner) {
		writeErr(w, http.StatusUnauthorized, "not logged in")
		return
	}
	// The server's short timeouts are for requests, not for this.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	// Accept refuses other sites' pages (Origin must be this host).
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(imgstream.ChunkSize + 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn := &wsConn{c: c, ctx: ctx, buf: make([]byte, imgstream.ChunkSize+5)}

	fail := func(err error) {
		_ = conn.say(map[string]string{"error": err.Error()})
		_ = c.Close(wsEjected, "refused")
	}
	hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
	typ, b, err := c.Read(hctx)
	hcancel()
	var hello struct {
		imgstream.Image
		Resume string `json:"resume"`
	}
	if err != nil {
		return
	}
	if typ != websocket.MessageText || json.Unmarshal(b, &hello) != nil {
		fail(errors.New("bad request"))
		return
	}
	if err := vmedia.ValidName(hello.Name); err != nil {
		fail(err)
		return
	}
	hello.CDROM = vmedia.IsCDROM(hello.Name)

	if hello.Resume != "" {
		sess, err := s.stream.Resume(owner, hello.Resume, hello.Image)
		if err != nil {
			fail(err)
			return
		}
		if conn.say(map[string]string{"attached": sess.ID}) == nil {
			_ = sess.Serve(conn)
		}
		return
	}
	if !s.auth.Valid(owner) {
		fail(errors.New("not logged in"))
		return
	}
	s.auth.Touch(owner)
	sess, err := s.stream.Open(owner, clientAddr(r), hello.Image)
	if err != nil {
		s.log.Printf("image stream: %v", err)
		fail(err)
		return
	}
	go func() {
		if err := s.stream.Present(sess); err != nil {
			s.log.Printf("image stream: %v", err)
			_ = conn.say(map[string]string{"error": err.Error()})
			s.stream.Abort(sess)
			return
		}
		_ = conn.say(map[string]string{"attached": sess.ID})
	}()
	_ = sess.Serve(conn)
}

// endStreams ends an image whose login has just ended.
func (s *server) endStreams() {
	if s.stream != nil {
		s.stream.CheckSessions()
	}
}
