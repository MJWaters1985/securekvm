// SPDX-License-Identifier: GPL-2.0-only

package settings

import (
	"bufio"
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSH settings. Linux has one root account, so the root password set here is
// also the serial-console password.
//
//	/data/ssh-password-auth    present: dropbear accepts the root password
//	/data/ssh-pubkey-disabled  present: no key is accepted
//	/data/authorized_keys      keys replacing the ones built into the image
//	/data/root-password.hash   SHA-512 crypt hash replacing the build-time one
//	/data/ssh-service          "on" or "off"; else the image's default in
//	                           /etc/securekvm/ssh.default (release images: off)
//
// Read by S03accounts (live /etc/shadow and /root/.ssh/authorized_keys in
// /run) and S50dropbear (via /etc/default/dropbear). At least one login
// method always stays on, so SSH cannot be locked by a settings change.
var (
	sshPasswordFlag  = "/data/ssh-password-auth"
	sshPubkeyOffFlag = "/data/ssh-pubkey-disabled"
	customKeysFile   = "/data/authorized_keys"
	imageKeysFile    = "/etc/securekvm/authorized_keys.base"
	rootPasswordFile = "/data/root-password.hash"
	sshServiceFile   = "/data/ssh-service"
	sshDefaultFile   = "/etc/securekvm/ssh.default"
	shadowBaseFile   = "/etc/securekvm/shadow.base"
	accountsScript   = "/etc/init.d/S03accounts"
	dropbearScript   = "/etc/init.d/S50dropbear"
	runScript        = runInit
)

const (
	MinRootPassword = 12
	maxRootPassword = 128
	maxKeys         = 32
	maxKeysText     = 64 << 10
)

var cryptHashRE = regexp.MustCompile(`^\$6\$(rounds=[0-9]{4,9}\$)?[./A-Za-z0-9]{1,16}\$[./A-Za-z0-9]{86}$`)

func runInit(script string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, script, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", script, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// SSHKey describes one authorized key for display.
type SSHKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"` // SHA256:..., as ssh-keygen -l shows
	Comment     string `json:"comment"`
}

// SSHStatus is shown in Security → SSH.
type SSHStatus struct {
	Enabled   bool `json:"enabled"`   // dropbear runs and port 22 is open
	ImageKeys int  `json:"imageKeys"` // keys built into the image (none in release images)
	// BuildRootPassword: the image has a build-time root password (dev
	// images); release images lock root until one is set in the settings.
	BuildRootPassword  bool     `json:"buildRootPassword"`
	PasswordAuth       bool     `json:"passwordAuth"`
	PubkeyAuth         bool     `json:"pubkeyAuth"`
	RootPasswordCustom bool     `json:"rootPasswordCustom"` // set from the web, not the build default
	KeysCustom         bool     `json:"keysCustom"`         // set from the web, not the image's
	Keys               []SSHKey `json:"keys"`
}

func SSH() SSHStatus {
	st := SSHStatus{
		// As the boot scripts apply them: password login needs a root
		// password set here, and keys stay on if password login is not
		// really available.
		PasswordAuth:       exists(sshPasswordFlag) && exists(rootPasswordFile),
		PubkeyAuth:         !exists(sshPubkeyOffFlag) || !(exists(sshPasswordFlag) && exists(rootPasswordFile)),
		RootPasswordCustom: exists(rootPasswordFile),
		KeysCustom:         exists(customKeysFile),
		Enabled:            sshEnabled(),
	}
	_, keys := currentKeys()
	st.Keys = append([]SSHKey{}, keys...) // no keys: an empty list, not null
	b, _ := os.ReadFile(imageKeysFile)
	_, ik, _ := ParseKeys(string(b))
	st.ImageKeys = len(ik)
	st.BuildRootPassword = buildRootPassword()
	return st
}

// buildRootPassword reports whether the image's root entry has a usable
// password hash (not locked with "*" or "!").
func buildRootPassword() bool {
	b, err := os.ReadFile(shadowBaseFile)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Split(line, ":"); len(f) > 1 && f[0] == "root" {
			return strings.HasPrefix(f[1], "$")
		}
	}
	return false
}

func firstLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(line)
}

// sshEnabled reports whether SSH is on: the setting, else the image default.
func sshEnabled() bool {
	v := firstLine(sshServiceFile)
	if v == "" {
		v = firstLine(sshDefaultFile)
	}
	return v == "on"
}

// SetSSHEnabled turns SSH (dropbear and port 22) on or off. Turning it on
// needs a working login method: a key with key login on, or password login.
func SetSSHEnabled(on bool) error {
	if on {
		st := SSH()
		if !(st.PubkeyAuth && len(st.Keys) > 0) && !st.PasswordAuth {
			return errors.New("add an SSH key (or turn on password login) before turning SSH on")
		}
		if err := writeAtomic(sshServiceFile, []byte("on\n"), 0o600); err != nil {
			return err
		}
		return runScript(dropbearScript, "restart")
	}
	// Stop first, so a failure to stop is reported before the setting says off.
	if err := runScript(dropbearScript, "stop"); err != nil {
		return err
	}
	return writeAtomic(sshServiceFile, []byte("off\n"), 0o600)
}

// currentKeys returns the configured keys (custom, else the image's).
func currentKeys() (string, []SSHKey) {
	p := imageKeysFile
	if exists(customKeysFile) {
		p = customKeysFile
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", nil
	}
	norm, keys, _ := ParseKeys(string(b))
	return norm, keys
}

// ParseKeys validates authorized_keys text: one public key per line, no
// options (no forced commands, no forwarding grants), and only key types
// and sizes that are still considered safe. Returns the normalised text.
func ParseKeys(text string) (string, []SSHKey, error) {
	if len(text) > maxKeysText {
		return "", nil, errors.New("too much text")
	}
	var out strings.Builder
	var keys []SSHKey
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 16<<10), 16<<10)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pk, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			return "", nil, fmt.Errorf("line %d: not an SSH public key", n)
		}
		if len(options) > 0 {
			return "", nil, fmt.Errorf("line %d: key options (like command= or from=) are not supported", n)
		}
		if len(strings.TrimSpace(string(rest))) > 0 {
			return "", nil, fmt.Errorf("line %d: one key per line", n)
		}
		switch pk.Type() {
		case ssh.KeyAlgoED25519, ssh.KeyAlgoSKED25519,
			ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoSKECDSA256:
		case ssh.KeyAlgoRSA:
			if ck, ok := pk.(ssh.CryptoPublicKey); ok {
				if r, ok := ck.CryptoPublicKey().(*rsa.PublicKey); ok && r.N.BitLen() < 2048 {
					return "", nil, fmt.Errorf("line %d: RSA keys must be at least 2048 bits", n)
				}
			}
		default:
			return "", nil, fmt.Errorf("line %d: key type %s is not supported", n, pk.Type())
		}
		comment = strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, comment)
		if len(comment) > 100 {
			comment = comment[:100]
		}
		keys = append(keys, SSHKey{Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: comment})
		out.WriteString(strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))))
		if comment != "" {
			out.WriteString(" " + comment)
		}
		out.WriteByte('\n')
	}
	if len(keys) > maxKeys {
		return "", nil, fmt.Errorf("at most %d keys", maxKeys)
	}
	return out.String(), keys, nil
}

// CheckSSHAuth reports why these login methods can't be chosen: at least one
// must stay on, key-only login needs at least one key, and password login
// needs a root password set in the settings.
func CheckSSHAuth(password, pubkey bool) error {
	if !password && !pubkey {
		return errors.New("keep at least one login method on")
	}
	// Password login only with a root password the owner chose here: the
	// build-time one is the serial-console fallback and may not be known
	// to whoever runs the device.
	if password && !exists(rootPasswordFile) {
		return errors.New("set a root password below first; password login only uses a root password set in these settings")
	}
	if pubkey && !password {
		if _, keys := currentKeys(); len(keys) == 0 {
			return errors.New("there are no SSH keys; add a key first, or use password login")
		}
	}
	return nil
}

// SetSSHAuth chooses the login methods, if CheckSSHAuth allows them.
func SetSSHAuth(password, pubkey bool) error {
	if err := CheckSSHAuth(password, pubkey); err != nil {
		return err
	}
	if err := setFlag(sshPubkeyOffFlag, !pubkey); err != nil {
		return err
	}
	if err := setFlag(sshPasswordFlag, password); err != nil {
		return err
	}
	if err := runScript(accountsScript, "restart"); err != nil {
		return err
	}
	return runScript(dropbearScript, "restart")
}

func setFlag(p string, on bool) error {
	if on {
		return os.WriteFile(p, nil, 0o600)
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// AddSSHKeys authorizes the keys in text (authorized_keys lines) in
// addition to the current ones. Keys already authorized are skipped; the
// keys that were new are returned.
func AddSSHKeys(text string) ([]SSHKey, error) {
	_, add, err := ParseKeys(text)
	if err != nil {
		return nil, err
	}
	if len(add) == 0 {
		return nil, errors.New("no key to add: paste one public key per line")
	}
	curText, cur := currentKeys()
	have := map[string]bool{}
	for _, k := range cur {
		have[k.Fingerprint] = true
	}
	lines := keyLines(curText)
	newLines := keyLines(mustNorm(text))
	var added []SSHKey
	for i, k := range add {
		if have[k.Fingerprint] {
			continue
		}
		have[k.Fingerprint] = true
		lines = append(lines, newLines[i])
		added = append(added, k)
	}
	if len(added) == 0 {
		return nil, errors.New("these keys are already authorized")
	}
	if len(lines) > maxKeys {
		return nil, fmt.Errorf("at most %d keys", maxKeys)
	}
	return added, writeKeys(lines)
}

// RemoveSSHKey stops authorizing the key with this fingerprint. Removing
// the last key is refused while SSH is on and key login is the only way in.
func RemoveSSHKey(fingerprint string) (SSHKey, error) {
	curText, cur := currentKeys()
	lines := keyLines(curText)
	var keep []string
	var gone SSHKey
	found := false
	for i, k := range cur {
		if k.Fingerprint == fingerprint && !found {
			gone, found = k, true
			continue
		}
		keep = append(keep, lines[i])
	}
	if !found {
		return SSHKey{}, errors.New("that key is not authorized")
	}
	st := SSH()
	if len(keep) == 0 && st.Enabled && st.PubkeyAuth && !st.PasswordAuth {
		return SSHKey{}, errors.New("this is the last key and the only way to log in over SSH; turn SSH off first, or add another key")
	}
	return gone, writeKeys(keep)
}

// keyLines splits normalised keys text (one key per line, from ParseKeys).
func keyLines(norm string) []string {
	var out []string
	for _, l := range strings.Split(norm, "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func mustNorm(text string) string {
	norm, _, _ := ParseKeys(text)
	return norm
}

func writeKeys(lines []string) error {
	text := strings.Join(lines, "\n")
	if text != "" {
		text += "\n"
	}
	if err := writeAtomic(customKeysFile, []byte(text), 0o600); err != nil {
		return err
	}
	return runScript(accountsScript, "restart")
}

// ValidateRootPassword checks length and characters.
func ValidateRootPassword(pw string) error {
	if len(pw) < MinRootPassword {
		return fmt.Errorf("the root password must be at least %d characters", MinRootPassword)
	}
	if len(pw) > maxRootPassword {
		return fmt.Errorf("the root password must be at most %d characters", maxRootPassword)
	}
	if strings.ContainsAny(pw, "\x00\n\r") {
		return errors.New("the root password contains invalid characters")
	}
	return nil
}

// SetRootPassword stores a new root password hash and applies it.
func SetRootPassword(pw string) error {
	if err := ValidateRootPassword(pw); err != nil {
		return err
	}
	h, err := HashRootPassword(pw)
	if err != nil {
		return err
	}
	if !cryptHashRE.MatchString(h) {
		return errors.New("internal error: bad hash")
	}
	if err := writeAtomic(rootPasswordFile, []byte(h+"\n"), 0o600); err != nil {
		return err
	}
	return runScript(accountsScript, "restart")
}
