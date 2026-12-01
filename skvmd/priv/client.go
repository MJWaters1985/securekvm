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
