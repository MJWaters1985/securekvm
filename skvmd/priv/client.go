// SPDX-License-Identifier: GPL-2.0-only

package priv

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

// Client calls privd. Safe for concurrent use: each call is its own
// connection, so a slow request (a network change) does not hold up others.
type Client struct {
	Path string
}

// Call sends method(args) and decodes the result into out (if non-nil).
func (c *Client) Call(method string, args, out any) error {
	conn, err := net.DialTimeout("unix", c.Path, 3*time.Second)
	if err != nil {
		return ErrUnavailable
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	req := Request{Method: method}
	if args != nil {
		if req.Args, err = json.Marshal(args); err != nil {
			return err
		}
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return ErrUnavailable
	}
	var resp Response
	if err := json.NewDecoder(io.LimitReader(conn, maxMessage)).Decode(&resp); err != nil {
		return ErrUnavailable
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

// Stream calls a method that keeps its connection and returns that
// connection. What the helper sends after its answer is left unread.
func (c *Client) Stream(method string, args any) (net.Conn, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(Request{Method: method, Args: raw}) // no newline: nothing follows the request
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("unix", c.Path, 3*time.Second)
	if err != nil {
		return nil, ErrUnavailable
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := conn.Write(b); err != nil {
		conn.Close()
		return nil, ErrUnavailable
	}
	var line []byte
	for one := make([]byte, 1); ; line = append(line, one[0]) {
		if _, err := io.ReadFull(conn, one); err != nil || len(line) > maxMessage {
			conn.Close()
			return nil, ErrUnavailable
		}
		if one[0] == '\n' {
			break
		}
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		conn.Close()
		return nil, ErrUnavailable
	}
	if resp.Error != "" {
		conn.Close()
		return nil, errors.New(resp.Error)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// Wait polls until privd answers or the timeout passes.
func (c *Client) Wait(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := c.Call("ping", nil, nil)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}
