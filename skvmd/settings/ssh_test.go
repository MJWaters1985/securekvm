// SPDX-License-Identifier: GPL-2.0-only

// Allow generating a 1024-bit RSA key, to check that such keys are refused.
//go:debug rsa1024min=0

package settings

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Test vectors from the SHA-crypt specification.
func TestSHA512CryptVectors(t *testing.T) {
	cases := []struct {
		salt   string
		rounds int
		pw     string
		want   string
	}{
		{"saltstring", 5000, "Hello world!",
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
		{"saltstringsaltstring", 10000, "Hello world!",
			"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
		{"toolongsaltstring", 5000, "This is just a test",
			"$6$rounds=5000$toolongsaltstrin$lQ8jolhgVRVhY4b5pZKaysCLi0QBxGoNeKQzQ3glMhwllF7oGDZxUhx1yxdYcz/e1JSbq3y6JMxxl8audkUEm0"},
		{"roundstoolow", 1000, "the minimum number is still observed",
			"$6$rounds=1000$roundstoolow$kUMsbe306n21p9R.FRkW3IGn.S9NPN0x50YhH1xhLsPuWGsUSklZt58jaTfF4ZEQpyUNGc0dqbpBYYBaHHrsX."},
	}
	for _, c := range cases {
		got := sha512Crypt(c.pw, c.salt, c.rounds)
		// The spec writes "rounds=5000$" when it was given explicitly; we omit it.
		want := strings.Replace(c.want, "$rounds=5000$", "$", 1)
		if got != want {
			t.Errorf("%q:\n got %s\nwant %s", c.pw, got, want)
		}
	}
}

func sshTestEnv(t *testing.T) *[]string {
	dir := t.TempDir()
	rootPasswordFile = filepath.Join(dir, "root-password.hash")
	sshPasswordFlag = filepath.Join(dir, "ssh-password-auth")
	sshPubkeyOffFlag = filepath.Join(dir, "ssh-pubkey-disabled")
	customKeysFile = filepath.Join(dir, "authorized_keys")
	imageKeysFile = filepath.Join(dir, "authorized_keys.base")
	sshServiceFile = filepath.Join(dir, "ssh-service")
	sshDefaultFile = filepath.Join(dir, "ssh.default")
	shadowBaseFile = filepath.Join(dir, "shadow.base")
	var ran []string
	runScript = func(s string, args ...string) error { ran = append(ran, s+" "+strings.Join(args, " ")); return nil }
	return &ran
}

func testKey(t *testing.T, comment string) string {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	pk, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))) + " " + comment
}

func TestRootPassword(t *testing.T) {
	ran := sshTestEnv(t)
	if err := SetRootPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := SetRootPassword("correct horse battery"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(rootPasswordFile)
	h := strings.TrimSpace(string(b))
	if !cryptHashRE.MatchString(h) || !strings.HasPrefix(h, "$6$rounds=100000$") {
		t.Fatalf("hash %q", h)
	}
	salt := strings.Split(h, "$")[3]
	if sha512Crypt("correct horse battery", salt, cryptRounds) != h {
		t.Fatal("hash does not verify")
	}
	st, _ := os.Stat(rootPasswordFile)
	if st.Mode().Perm() != 0o600 {
		t.Fatal("mode", st.Mode())
	}
	if len(*ran) != 1 {
		t.Fatalf("scripts run: %v", *ran)
	}
}

func weakRSA(t *testing.T) string {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := ssh.NewPublicKey(&k.PublicKey)
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
}

func TestParseKeys(t *testing.T) {
	k1, k2 := testKey(t, "laptop"), testKey(t, "phone\x01")
	norm, keys, err := ParseKeys("# comment\n" + k1 + "\n\n" + k2 + "\n")
	if err != nil || len(keys) != 2 || keys[0].Comment != "laptop" || !strings.HasPrefix(keys[0].Fingerprint, "SHA256:") {
		t.Fatalf("%v %+v", err, keys)
	}
	if strings.Count(norm, "\n") != 2 {
		t.Fatalf("norm %q", norm)
	}
	bad := []string{
		"command=\"/bin/sh\" " + k1,
		"from=\"10.0.0.1\" " + k1,
		"ssh-dss AAAAB3NzaC1kc3MAAACBAP",
		"not a key",
		weakRSA(t),
	}
	for _, b := range bad {
		if _, _, err := ParseKeys(b); err == nil {
			t.Errorf("%q accepted", b)
		}
	}
}

func TestSSHAuthLockout(t *testing.T) {
	sshTestEnv(t)
	// No keys anywhere, password off: key-only must be refused.
	if err := SetSSHAuth(false, true); err == nil {
		t.Fatal("key-only without keys accepted")
	}
	if err := SetSSHAuth(false, false); err == nil {
		t.Fatal("no login method accepted")
	}
	// Password login needs a root password set in the settings.
	if err := SetSSHAuth(true, false); err == nil {
		t.Fatal("password login accepted with only the build-time root password")
	}
	if err := SetSSHAuth(true, true); err == nil {
		t.Fatal("password login accepted with only the build-time root password")
	}
	if err := SetRootPassword("correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if err := SetSSHAuth(true, false); err != nil {
		t.Fatal(err)
	}
	if st := SSH(); !st.PasswordAuth || st.PubkeyAuth {
		t.Fatalf("%+v", st)
	}
	// Password-only: keys can be added and all removed.
	web := testKey(t, "web")
	if added, err := AddSSHKeys(web); err != nil || len(added) != 1 {
		t.Fatalf("add: %v %v", added, err)
	}
	if st := SSH(); !st.KeysCustom || len(st.Keys) != 1 || st.Keys[0].Comment != "web" {
		t.Fatalf("%+v", st)
	}
	if _, err := AddSSHKeys(web); err == nil {
		t.Fatal("added a key that was already authorized")
	}
	if _, err := AddSSHKeys("not a key"); err == nil {
		t.Fatal("added garbage")
	}
	fpWeb := SSH().Keys[0].Fingerprint
	if _, err := RemoveSSHKey(fpWeb); err != nil {
		t.Fatal(err)
	}
	if st := SSH(); len(st.Keys) != 0 {
		t.Fatalf("after removing: %+v", st)
	}
	if _, err := RemoveSSHKey(fpWeb); err == nil {
		t.Fatal("removed a key that isn't authorized")
	}
	// Two keys added at once (one already present is skipped), then key-only.
	if _, err := AddSSHKeys(web); err != nil {
		t.Fatal(err)
	}
	added, err := AddSSHKeys(web + "\n" + testKey(t, "b") + "\n")
	if err != nil || len(added) != 1 || added[0].Comment != "b" {
		t.Fatalf("add two: %v %v", added, err)
	}
	if err := SetSSHAuth(false, true); err != nil {
		t.Fatal(err)
	}
	// Removing one of two keys leaves the other; the last one stays.
	if _, err := RemoveSSHKey(fpWeb); err != nil {
		t.Fatal(err)
	}
	st := SSH()
	if len(st.Keys) != 1 || st.Keys[0].Comment != "b" {
		t.Fatalf("after removing a key: %+v", st)
	}
	if err := SetSSHEnabled(true); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveSSHKey(st.Keys[0].Fingerprint); err == nil {
		t.Fatal("removed the last key while SSH is on and key-only")
	}
	// With SSH off it can go, and then SSH can't be turned on.
	if err := SetSSHEnabled(false); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveSSHKey(st.Keys[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := SetSSHEnabled(true); err == nil {
		t.Fatal("SSH turned on without a key")
	}
}

func TestSSHOnOff(t *testing.T) {
	ran := sshTestEnv(t)
	// Release image: default off, no keys built in.
	os.WriteFile(sshDefaultFile, []byte("off\n"), 0o644)
	os.WriteFile(imageKeysFile, nil, 0o600)
	os.WriteFile(shadowBaseFile, []byte("root:*:19000:0:99999:7:::\nskvm:!:19000::::::\n"), 0o600)
	if st := SSH(); st.Enabled || st.ImageKeys != 0 || st.BuildRootPassword {
		t.Fatalf("release default: %+v", st)
	}
	if err := SetSSHEnabled(true); err == nil {
		t.Fatal("SSH turned on with no way to log in")
	}
	if SSH().Enabled {
		t.Fatal("refused change still turned SSH on")
	}
	if _, err := AddSSHKeys(testKey(t, "owner")); err != nil {
		t.Fatal(err)
	}
	*ran = nil
	if err := SetSSHEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !SSH().Enabled || len(*ran) != 1 || !strings.HasSuffix((*ran)[0], "S50dropbear restart") {
		t.Fatalf("on: %+v %q", SSH(), *ran)
	}
	*ran = nil
	if err := SetSSHEnabled(false); err != nil {
		t.Fatal(err)
	}
	if SSH().Enabled || len(*ran) != 1 || !strings.HasSuffix((*ran)[0], "S50dropbear stop") {
		t.Fatalf("off: %+v %q", SSH(), *ran)
	}
	// The setting wins over a dev image's "on" default.
	os.WriteFile(sshDefaultFile, []byte("on\n"), 0o644)
	if SSH().Enabled {
		t.Fatal("image default overrode the setting")
	}
	os.Remove(sshServiceFile)
	if !SSH().Enabled {
		t.Fatal("dev image default ignored")
	}
}

// TestCheckSSHAuth: what can't work is refused before anyone is asked to
// confirm it on the device, and nothing is changed by asking.
func TestCheckSSHAuth(t *testing.T) {
	old := []string{rootPasswordFile, sshPasswordFlag, customKeysFile, imageKeysFile}
	defer func() {
		rootPasswordFile, sshPasswordFlag, customKeysFile, imageKeysFile = old[0], old[1], old[2], old[3]
	}()
	dir := t.TempDir()
	rootPasswordFile, sshPasswordFlag = filepath.Join(dir, "pw"), filepath.Join(dir, "flag")
	customKeysFile, imageKeysFile = filepath.Join(dir, "keys"), filepath.Join(dir, "image-keys")
	check := func(password, pubkey, ok bool) {
		t.Helper()
		if err := CheckSSHAuth(password, pubkey); (err == nil) != ok {
			t.Errorf("password %v, keys %v: %v", password, pubkey, err)
		}
	}
	check(false, false, false)
	check(false, true, false) // no key yet
	check(true, true, false)  // no root password yet
	if err := os.WriteFile(rootPasswordFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(true, true, true)
	check(true, false, true)
	check(false, true, false)
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test\n"
	if err := os.WriteFile(customKeysFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	check(false, true, true)
	if exists(sshPasswordFlag) {
		t.Error("checking changed a setting")
	}
}
