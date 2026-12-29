// SPDX-License-Identifier: GPL-2.0-only

// Package wifi finds and joins Wi-Fi networks on devices without Ethernet
// (GL-RMQ1), through wpa_supplicant's control socket.
package wifi

import (
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Security is how a network is protected.
type Security string

const (
	Open        Security = "open"
	OWE         Security = "owe"  // open, but encrypted (Enhanced Open)
	WPA2        Security = "wpa2" // WPA2, or WPA2 and WPA3 side by side
	WPA3        Security = "wpa3" // WPA3 only
	Unsupported Security = "unsupported"
)

// NeedsPassword reports whether joining takes a password.
func (s Security) NeedsPassword() bool { return s == WPA2 || s == WPA3 }

// Config is the network to join. An SSID is any 1 to 32 bytes, chosen by
// whoever runs the access point: never put it in a file or a command as is.
type Config struct {
	SSID     []byte   `json:"ssid"` // base64 in JSON
	Security Security `json:"security"`
	Password string   `json:"password,omitempty"`
	Hidden   bool     `json:"hidden,omitempty"`
	Country  string   `json:"country,omitempty"` // two letters; "" is the most restrictive set of channels
}

var countryRE = regexp.MustCompile(`^[A-Z]{2}$`)

// Validate checks c. Errors are written for the user and never contain the
// password.
func (c *Config) Validate() error {
	if len(c.SSID) == 0 || len(c.SSID) > 32 {
		return errors.New("network name: 1 to 32 characters")
	}
	if c.Country != "" && !countryRE.MatchString(c.Country) {
		return errors.New("country: two capital letters, e.g. US")
	}
	switch c.Security {
	case Open, OWE:
		c.Password = ""
	case WPA2, WPA3:
		if len(c.Password) < 8 || len(c.Password) > 63 {
			return errors.New("password: 8 to 63 characters")
		}
		for _, r := range []byte(c.Password) {
			if r < 0x20 || r > 0x7e {
				return errors.New("password: letters, digits and common symbols only")
			}
		}
	default:
		return errors.New("this network's security type is not supported")
	}
	return nil
}

// supplicantConf is wpa_supplicant's configuration for c (nil: no network,
// only scanning). The name and password go in as hex, so nothing in them can
// add a setting.
func supplicantConf(c *Config, ctrlDir string) ([]byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "ctrl_interface=DIR=%s\nupdate_config=0\n", ctrlDir)
	if c == nil {
		return []byte(b.String()), nil
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Country != "" {
		fmt.Fprintf(&b, "country=%s\n", c.Country)
	}
	fmt.Fprintf(&b, "network={\n\tssid=%s\n", hex.EncodeToString(c.SSID))
	if c.Hidden {
		b.WriteString("\tscan_ssid=1\n")
	}
	switch c.Security {
	case Open:
		b.WriteString("\tkey_mgmt=NONE\n")
	case OWE:
		b.WriteString("\tkey_mgmt=OWE\n\tieee80211w=2\n")
	case WPA2:
		psk, err := pbkdf2.Key(sha1.New, c.Password, c.SSID, 4096, 32) // IEEE 802.11i
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\tkey_mgmt=WPA-PSK WPA-PSK-SHA256 SAE\n\tproto=RSN\n\tpairwise=CCMP\n\tgroup=CCMP\n\tieee80211w=1\n\tpsk=%s\n\tsae_password=%s\n",
			hex.EncodeToString(psk), hex.EncodeToString([]byte(c.Password)))
	case WPA3:
		// SAE only, management frames protected: an impostor offering WPA2
		// under the same name is not joined.
		fmt.Fprintf(&b, "\tkey_mgmt=SAE\n\tproto=RSN\n\tpairwise=CCMP\n\tgroup=CCMP\n\tieee80211w=2\n\tsae_password=%s\n",
			hex.EncodeToString([]byte(c.Password)))
	}
	b.WriteString("}\n")
	return []byte(b.String()), nil
}

// Load reads the saved network; nil if there is none.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, errors.New("the saved Wi-Fi settings are damaged")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// writeFile replaces path, readable by root only: it holds the password.
// writeFile replaces a file. Only root can read it, and group gid if not 0.
func writeFile(path string, b []byte, gid int) error {
	tmp := path + ".tmp"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if gid != 0 {
		if err = f.Chown(0, gid); err == nil {
			err = f.Chmod(0o640)
		}
	}
	if err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
