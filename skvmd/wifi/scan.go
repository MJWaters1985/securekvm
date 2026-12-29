// SPDX-License-Identifier: GPL-2.0-only

package wifi

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Network is one network name found by a scan.
type Network struct {
	SSID     []byte
	Security Security
	Signal   int // dBm, of the strongest access point
}

// Bars is the signal strength as 1 to 4 bars.
func (n Network) Bars() int {
	switch {
	case n.Signal >= -55:
		return 4
	case n.Signal >= -67:
		return 3
	case n.Signal >= -78:
		return 2
	}
	return 1
}

// Name is the network's name for display: anyone nearby can choose one, so
// control, invisible and text-direction characters become "?".
func Name(ssid []byte) string {
	var b strings.Builder
	for len(ssid) > 0 {
		r, n := utf8.DecodeRune(ssid)
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			r = '?'
		}
		b.WriteRune(r)
		ssid = ssid[n:]
	}
	return b.String()
}

// unescape undoes wpa_supplicant's printf_encode.
func unescape(s string) ([]byte, bool) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			out = append(out, s[i])
			continue
		}
		i++
		if i == len(s) {
			return nil, false
		}
		switch s[i] {
		case '\\', '"':
			out = append(out, s[i])
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'e':
			out = append(out, 0x1b)
		case 'x':
			if i+2 >= len(s) {
				return nil, false
			}
			v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return nil, false
			}
			out = append(out, byte(v))
			i += 2
		default:
			return nil, false
		}
	}
	return out, true
}

// security reads a scan result's flags, e.g. "[WPA2-PSK+SAE-CCMP][ESS]".
func security(flags string) Security {
	var psk, sae, other bool
	for _, f := range strings.FieldsFunc(flags, func(r rune) bool { return r == '[' || r == ']' }) {
		rsn := strings.HasPrefix(f, "WPA2-") || strings.HasPrefix(f, "RSN-")
		switch {
		case rsn:
			// WPA2-<key management, joined by +>-<ciphers>
			switch {
			case !strings.Contains(f, "CCMP"), strings.Contains(f, "TKIP"):
				other = true // still allows the broken TKIP, or GCMP only
			default:
				sae = sae || strings.Contains(f, "SAE")
				psk = psk || strings.Contains(f, "PSK")
				if strings.Contains(f, "OWE") {
					return OWE
				}
				other = other || !strings.Contains(f, "SAE") && !strings.Contains(f, "PSK")
			}
		case strings.HasPrefix(f, "WPA-"), strings.HasPrefix(f, "WEP"), strings.HasPrefix(f, "OSEN"):
			other = true // only if there is nothing better
		}
	}
	switch {
	case psk:
		return WPA2
	case sae:
		return WPA3
	case other:
		return Unsupported
	}
	return Open
}

const maxNetworks = 64

// parseScan reads the answer to SCAN_RESULTS: one entry per name and kind of
// security, strongest first. Hidden networks are left out.
func parseScan(text string) []Network {
	var list []Network
	for i, l := range strings.Split(text, "\n") {
		f := strings.SplitN(l, "\t", 5)
		if i == 0 || len(f) != 5 {
			continue
		}
		ssid, ok := unescape(f[4])
		if !ok || len(ssid) == 0 || len(ssid) > 32 || len(bytes.Trim(ssid, "\x00")) == 0 {
			continue
		}
		sig, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		n := Network{ssid, security(f[3]), sig}
		dup := false
		for j := range list {
			if bytes.Equal(list[j].SSID, n.SSID) && list[j].Security == n.Security {
				list[j].Signal = max(list[j].Signal, n.Signal)
				dup = true
				break
			}
		}
		if !dup {
			list = append(list, n)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Signal > list[j].Signal })
	return list[:min(len(list), maxNetworks)]
}
