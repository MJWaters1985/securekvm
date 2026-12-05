// SPDX-License-Identifier: GPL-2.0-only

package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var quiet = log.New(io.Discard, "", 0)

// testCA issues certificates for CSRs, like an owner's private CA would.
type testCA struct {
	key  *ecdsa.PrivateKey
	cert *x509.Certificate
}

func newCA(t *testing.T) *testCA {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return &testCA{key, c}
}

func (ca *testCA) issue(t *testing.T, csrPEM []byte, notAfter time.Time) []byte {
	blk, _ := pem.Decode(csrPEM)
	csr, err := x509.ParseCertificateRequest(blk.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		t.Fatalf("bad csr: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: csr.Subject,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter,
		DNSNames: csr.DNSNames, IPAddresses: csr.IPAddresses,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, csr.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})...)
}

func TestSelfSignedOnFirstStart(t *testing.T) {
	s, err := Open(t.TempDir(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	inf := s.Info()
	if !inf.SelfSigned || inf.KeyType != "ECDSA P-256" || len(inf.Fingerprint) != 64 {
		t.Fatalf("%+v", inf)
	}
	st, _ := os.Stat(filepath.Join(s.dir, "key.pem"))
	if st.Mode().Perm() != 0o600 {
		t.Fatal("key mode", st.Mode())
	}
}

func TestRequestAndInstall(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, quiet)
	csr, err := s.CreateRequest([]string{"kvm.example.internal", "192.0.2.10"})
	if err != nil {
		t.Fatal(err)
	}
	if !s.Info().PendingCSR {
		t.Fatal("no pending request")
	}
	ca := newCA(t)
	chain := ca.issue(t, csr, time.Now().Add(12*time.Hour))
	inf, err := s.Install(chain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if inf.SelfSigned || inf.PendingCSR || inf.ChainLength != 2 || inf.Names[0] != "kvm.example.internal" {
		t.Fatalf("%+v", inf)
	}
	if m := s.Missing([]string{"kvm.example.internal", "192.0.2.10", "other.example"}); len(m) != 1 || m[0] != "other.example" {
		t.Fatalf("missing %v", m)
	}
	// Survives a restart.
	s2, err := Open(dir, quiet)
	if err != nil || s2.Info().Fingerprint != inf.Fingerprint {
		t.Fatalf("reload: %v", err)
	}
}

func TestInstallRejects(t *testing.T) {
	s, _ := Open(t.TempDir(), quiet)
	ca := newCA(t)
	csr, _ := s.CreateRequest([]string{"kvm.example.internal"})
	good := ca.issue(t, csr, time.Now().Add(time.Hour))

	// Chain in the wrong order.
	blocks := strings.SplitAfter(string(good), "-----END CERTIFICATE-----\n")
	if _, err := s.Install([]byte(blocks[1]+blocks[0]), nil); err == nil {
		t.Fatal("reversed chain accepted")
	}
	// Key that does not match.
	_, otherKey, _ := newKey()
	if _, err := s.Install(good, otherKey); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched key: %v", err)
	}
	// Expired.
	s.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	if _, err := s.Install(good, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired: %v", err)
	}
	s.now = time.Now
	// Garbage.
	if _, err := s.Install([]byte("hello"), nil); err == nil {
		t.Fatal("garbage accepted")
	}
	// Encrypted key.
	enc := []byte("-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n")
	if _, err := s.Install(good, enc); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Fatalf("encrypted: %v", err)
	}
	// The original self-signed certificate is still active.
	if !s.Info().SelfSigned {
		t.Fatal("failed install replaced the certificate")
	}
}

func TestBrokenFilesFallBack(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, quiet)
	_, otherKey, _ := newKey()
	os.WriteFile(filepath.Join(dir, "key.pem"), otherKey, 0o600) // mismatched pair
	s2, err := Open(dir, quiet)
	if err != nil || !s2.Info().SelfSigned || s2.Info().Fingerprint == s.Info().Fingerprint {
		t.Fatalf("no fallback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "cert.pem.bad")); err != nil {
		t.Fatal("broken files not kept")
	}
}

func TestNames(t *testing.T) {
	for _, bad := range [][]string{{"a b"}, {"-x.example"}, {"x..example"}, {""}, {"$(reboot)"}} {
		if _, _, err := splitNames(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	dns, ips, err := splitNames([]string{"KVM.example", "kvm.example", "*.lab.example", "2001:db8::1"})
	if err != nil || len(dns) != 2 || len(ips) != 1 {
		t.Fatalf("%v %v %v", dns, ips, err)
	}
}

// A certificate made before time sync is based on clockFloor, not 1970,
// and replaced once the clock is set; a current one is left alone.
func TestSelfSignedUnsetClock(t *testing.T) {
	boot := time.Unix(60, 0)
	s, err := Open(t.TempDir(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return boot }
	if err := s.SelfSign([]string{"kvm.example.com"}); err != nil {
		t.Fatal(err)
	}
	first := s.Info()
	if first.NotAfter.Before(clockFloor) {
		t.Fatalf("certificate made at boot expires %s, before the clock floor", first.NotAfter)
	}
	if renewed, err := s.RenewSelfSigned(); err != nil || renewed {
		t.Fatalf("renewed with the clock unset: %v %v", renewed, err)
	}

	synced := time.Now()
	s.now = func() time.Time { return synced }
	if synced.Add(selfSignedRenewBefore).Before(first.NotAfter) {
		// Not near expiry yet: nothing to do.
		if renewed, _ := s.RenewSelfSigned(); renewed {
			t.Fatal("renewed a current certificate")
		}
	}
	s.now = func() time.Time { return first.NotAfter.Add(-time.Hour) }
	renewed, err := s.RenewSelfSigned()
	if err != nil || !renewed {
		t.Fatalf("expiring certificate not renewed: %v %v", renewed, err)
	}
	inf := s.Info()
	if inf.Fingerprint == first.Fingerprint || !inf.SelfSigned {
		t.Fatal("certificate not replaced by a self-signed one")
	}
	if strings.Join(inf.Names, ",") != "kvm.example.com" {
		t.Fatalf("names changed: %v", inf.Names)
	}
	if renewed, _ := s.RenewSelfSigned(); renewed {
		t.Fatal("renewed the new certificate again")
	}
}

// An installed (CA-issued) certificate is never replaced, even expiring.
func TestRenewLeavesInstalledCertificate(t *testing.T) {
	ca := newCA(t)
	s, err := Open(t.TempDir(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := s.CreateRequest([]string{"kvm.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ca.issue(t, csr, time.Now().Add(12*time.Hour)), nil); err != nil {
		t.Fatal(err)
	}
	before := s.Info().Fingerprint
	s.now = func() time.Time { return time.Now().Add(365 * 24 * time.Hour) }
	if renewed, err := s.RenewSelfSigned(); err != nil || renewed {
		t.Fatalf("installed certificate touched: %v %v", renewed, err)
	}
	if s.Info().Fingerprint != before {
		t.Fatal("installed certificate replaced")
	}
}
