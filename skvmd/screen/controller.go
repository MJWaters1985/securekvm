// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"bufio"
	"strconv"
	"strings"
	"time"
)

// Controller is the front screen controller's keep-alive, as SecureKVM's
// axs15205 kernel driver reports it (GL-RM4PE): the driver resets the
// controller when it reports a fault or stops answering.
type Controller struct {
	State      string    `json:"state"` // starting, ok, no answer
	Firmware   string    `json:"firmware,omitempty"`
	Repairs    int       `json:"repairs"` // since start-up
	LastRepair time.Time `json:"last_repair,omitzero"`
	LastReason string    `json:"last_reason,omitempty"`
	LastCode   string    `json:"last_code,omitempty"` // fault code the controller sent
}

// parseController reads the driver's "key value" lines. uptime is the
// time since boot when it was read; the driver gives repair times as
// seconds since boot.
func parseController(text string, now time.Time, uptime time.Duration) Controller {
	var c Controller
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			continue
		}
		switch k {
		case "state":
			c.State = v
		case "firmware":
			c.Firmware = v
		case "repairs":
			c.Repairs, _ = strconv.Atoi(v)
		case "last_repair":
			if s, err := strconv.ParseInt(v, 10, 64); err == nil {
				c.LastRepair = now.Add(time.Duration(s)*time.Second - uptime).Truncate(time.Second)
			}
		case "last_reason":
			c.LastReason = v
		case "last_code":
			c.LastCode = v
		}
	}
	return c
}
