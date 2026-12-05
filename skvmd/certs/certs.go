// SPDX-License-Identifier: GPL-2.0-only

// Package certs manages the HTTPS certificate: a self-signed one generated
// on the device, or one the owner installs (their own CA, e.g. from a
// certificate request generated here so the key never leaves the device).
// Changes take effect for new connections without restarting.
package certs

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const selfSignedOrg = "SecureKVM (self-signed)"

// clockFloor: no SecureKVM image ran before this, so an earlier clock is
// unset (the device has no battery-backed clock and starts in 1970 until
// time sync). Certificates are never based on such a clock.
var clockFloor = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// selfSignedRenewBefore: a self-signed certificate is replaced this long
// before it expires.
const selfSignedRenewBefore = 30 * 24 * time.Hour

const (
	maxChain   = 6
	maxPEMSize = 64 << 10
	maxNames   = 20
)

// Store holds the active certificate. Safe for concurrent use.
type Store struct {
	dir string
	log *log.Logger
	now func() time.Time

	mu   sync.RWMutex
	cert *tls.Certificate
}

// Info describes the active certificate for the settings page.
type Info struct {
	SelfSigned  bool      `json:"selfSigned"`
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	Names       []string  `json:"names"`
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"`
	Fingerprint string    `json:"fingerprint"` // SHA-256 of the leaf, hex
	KeyType     string    `json:"keyType"`
	ChainLength int       `json:"chainLength"`
	PendingCSR  bool      `json:"pendingCSR"`
}

func (s *Store) certPath() string    { return filepath.Join(s.dir, "cert.pem") }
func (s *Store) keyPath() string     { return filepath.Join(s.dir, "key.pem") }
func (s *Store) pendingPath() string { return filepath.Join(s.dir, "key.pending.pem") }

// Open loads <dir>/cert.pem and key.pem. If they are missing, or broken
// (so the web interface is never locked out), a self-signed certificate is
// generated; broken files are kept as *.bad for inspection.
func Open(dir string, logger *log.Logger) (*Store, error) {
	s := &Store{dir: dir, log: logger, now: time.Now}
	c, err := tls.LoadX509KeyPair(s.certPath(), s.keyPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Printf("tls: installed certificate unusable (%v); falling back to self-signed", err)
			_ = os.Rename(s.certPath(), s.certPath()+".bad")
			_ = os.Rename(s.keyPath(), s.keyPath()+".bad")
		}
		if err := s.SelfSign(nil); err != nil {
			return nil, err
		}
		logger.Print("tls: generated a self-signed certificate")
		return s, nil
	}
	s.set(&c)
	return s, nil
}

func (s *Store) set(c *tls.Certificate) {
	if c.Leaf == nil {
		c.Leaf, _ = x509.ParseCertificate(c.Certificate[0])
	}
	s.mu.Lock()
	s.cert = c
	s.mu.Unlock()
	if c.Leaf != nil {
		s.log.Printf("tls: certificate %q, SHA-256 fingerprint %s", c.Leaf.Subject.CommonName, fingerprint(c.Leaf))
	}
}

// GetCertificate is the tls.Config hook.
func (s *Store) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cert, nil
}

// TLSConfig returns the server configuration.
func (s *Store) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: s.GetCertificate,
		CipherSuites: []uint16{ // TLS 1.2 only; 1.3 suites are not configurable
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,
		},
	}
}

func fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

func keyType(k crypto.PublicKey) string {
	switch k := k.(type) {
	case *ecdsa.PublicKey:
		return "ECDSA " + k.Curve.Params().Name
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d", k.N.BitLen())
	case ed25519.PublicKey:
		return "Ed25519"
	}
	return "unknown"
}

// Info reports on the active certificate.
func (s *Store) Info() Info {
	s.mu.RLock()
	c := s.cert
	s.mu.RUnlock()
	_, err := os.Stat(s.pendingPath())
	inf := Info{PendingCSR: err == nil, ChainLength: len(c.Certificate)}
	if l := c.Leaf; l != nil {
		inf.SelfSigned = isSelfSigned(l)
		inf.Subject = l.Subject.String()
		inf.Issuer = l.Issuer.String()
		inf.Names = certNames(l)
		inf.NotBefore, inf.NotAfter = l.NotBefore, l.NotAfter
		inf.Fingerprint = fingerprint(l)
		inf.KeyType = keyType(l.PublicKey)
	}
	return inf
}

// isSelfSigned: issued by itself (CheckSignatureFrom would refuse, as a
// server certificate is not a CA).
func isSelfSigned(c *x509.Certificate) bool {
	return bytes.Equal(c.RawIssuer, c.RawSubject) &&
		c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil
}

func certNames(c *x509.Certificate) []string {
	names := append([]string(nil), c.DNSNames...)
	for _, ip := range c.IPAddresses {
		names = append(names, ip.String())
	}
	return names
}

// DefaultNames is the device's hostname and its current addresses.
func DefaultNames() []string {
	host, _ := os.Hostname()
	var names []string
	if host != "" {
		names = append(names, host)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
				names = append(names, ipn.IP.String())
			}
		}
	}
	return names
}

var dnsNameRE = func(n string) bool {
	if len(n) == 0 || len(n) > 253 {
		return false
	}
	labels := strings.Split(n, ".")
	for i, l := range labels {
		if l == "*" && i == 0 && len(labels) > 2 {
			continue
		}
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// splitNames validates hostnames/IP addresses for a certificate or request.
func splitNames(names []string) (dns []string, ips []net.IP, err error) {
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if ip := net.ParseIP(n); ip != nil {
			ips = append(ips, ip)
		} else if dnsNameRE(n) {
			dns = append(dns, n)
		} else {
			return nil, nil, fmt.Errorf("invalid name %q", n)
		}
	}
	if len(dns)+len(ips) == 0 {
		return nil, nil, errors.New("at least one hostname or address is needed")
	}
	if len(dns)+len(ips) > maxNames {
		return nil, nil, fmt.Errorf("at most %d names", maxNames)
	}
	return dns, ips, nil
}

func newKey() (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// SelfSign replaces the certificate with a new self-signed one for names
// (nil: the hostname and current addresses).
func (s *Store) SelfSign(names []string) error {
	if names == nil {
		names = DefaultNames()
		if len(names) == 0 {
			names = []string{"securekvm"}
		}
	}
	dns, ips, err := splitNames(names)
	if err != nil {
		return err
	}
	key, keyPEM, err := newKey()
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	cn := names[0]
	if len(dns) > 0 {
		cn = dns[0]
	}
	now := s.now()
	if now.Before(clockFloor) {
		// Before time sync: valid from the floor, and RenewSelfSigned
		// replaces it once the clock is set.
		now = clockFloor
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{selfSignedOrg}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(825 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return s.save(certPEM, keyPEM)
}

// RenewSelfSigned replaces the certificate with a new self-signed one for
// the same names if it is self-signed and expired, not yet valid, or within
// selfSignedRenewBefore of expiring. Certificates the owner installed are
// never touched. It does nothing while the clock is unset.
func (s *Store) RenewSelfSigned() (bool, error) {
	now := s.now()
	if now.Before(clockFloor) {
		return false, nil
	}
	s.mu.RLock()
	c := s.cert
	s.mu.RUnlock()
	if c == nil || c.Leaf == nil || !isSelfSigned(c.Leaf) {
		return false, nil
	}
	l := c.Leaf
	if now.After(l.NotBefore) && now.Add(selfSignedRenewBefore).Before(l.NotAfter) {
		return false, nil
	}
	names := certNames(l)
	if len(names) == 0 {
		names = nil
	}
	if err := s.SelfSign(names); err != nil {
		return false, err
	}
	s.log.Printf("tls: replaced the self-signed certificate (it was valid %s to %s)",
		l.NotBefore.UTC().Format("2006-01-02"), l.NotAfter.UTC().Format("2006-01-02"))
	return true, nil
}

// save writes the pair and activates it. The key is written first: if the
// device loses power in between, Open notices the mismatch and falls back
// to a self-signed certificate rather than locking the owner out.
func (s *Store) save(certPEM, keyPEM []byte) error {
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if err := writeFile0600(s.keyPath(), keyPEM); err != nil {
		return err
	}
	if err := writeFile0600(s.certPath(), certPEM); err != nil {
		return err
	}
	s.set(&c)
	return nil
}

// CreateRequest makes a new key on the device and returns a PKCS#10
// certificate signing request for names. The key stays pending until a
// certificate for it is installed.
func (s *Store) CreateRequest(names []string) ([]byte, error) {
	dns, ips, err := splitNames(names)
	if err != nil {
		return nil, err
	}
	key, keyPEM, err := newKey()
	if err != nil {
		return nil, err
	}
	cn := ""
	if len(dns) > 0 {
		cn = dns[0]
	} else {
		cn = ips[0].String()
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:     pkix.Name{CommonName: cn},
		DNSNames:    dns,
		IPAddresses: ips,
	}, key)
	if err != nil {
		return nil, err
	}
	if err := writeFile0600(s.pendingPath(), keyPEM); err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

// Install activates a certificate chain (leaf first). keyPEM may be empty
// when the certificate was issued for the pending request's key.
func (s *Store) Install(certPEM, keyPEM []byte) (Info, error) {
	if len(certPEM) > maxPEMSize || len(keyPEM) > maxPEMSize {
		return Info{}, errors.New("file too large")
	}
	chain, err := parseChain(certPEM)
	if err != nil {
		return Info{}, err
	}
	usingPending := len(strings.TrimSpace(string(keyPEM))) == 0
	if usingPending {
		keyPEM, err = os.ReadFile(s.pendingPath())
		if err != nil {
			return Info{}, errors.New("no private key given and no pending certificate request")
		}
	}
	if err := checkKey(keyPEM); err != nil {
		return Info{}, err
	}
	if err := s.checkChain(chain); err != nil {
		return Info{}, err
	}
	var norm []byte
	for _, c := range chain {
		norm = append(norm, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	if _, err := tls.X509KeyPair(norm, keyPEM); err != nil {
		return Info{}, errors.New("the private key does not match the certificate")
	}
	if err := s.save(norm, keyPEM); err != nil {
		return Info{}, err
	}
	if usingPending {
		_ = os.Remove(s.pendingPath())
	}
	return s.Info(), nil
}

// CancelRequest discards a pending request's key.
func (s *Store) CancelRequest() error {
	err := os.Remove(s.pendingPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func parseChain(b []byte) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("unexpected %q block in the certificate field", blk.Type)
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("certificate %d: %v", len(chain)+1, err)
		}
		chain = append(chain, c)
	}
	if len(chain) == 0 {
		return nil, errors.New("no PEM certificate found")
	}
	if len(chain) > maxChain {
		return nil, fmt.Errorf("at most %d certificates in the chain", maxChain)
	}
	return chain, nil
}

func checkKey(b []byte) error {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return errors.New("no PEM private key found")
	}
	if strings.Contains(blk.Type, "ENCRYPTED") || blk.Headers["Proc-Type"] != "" {
		return errors.New("the private key is encrypted; provide it without a passphrase")
	}
	var key any
	var err error
	switch blk.Type {
	case "PRIVATE KEY":
		key, err = x509.ParsePKCS8PrivateKey(blk.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(blk.Bytes)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(blk.Bytes)
	default:
		return fmt.Errorf("unsupported key type %q", blk.Type)
	}
	if err != nil {
		return fmt.Errorf("private key: %v", err)
	}
	switch k := key.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() < 2048 {
			return errors.New("RSA keys must be at least 2048 bits")
		}
	case *ecdsa.PrivateKey:
		if k.Curve != elliptic.P256() && k.Curve != elliptic.P384() {
			return errors.New("ECDSA keys must use P-256 or P-384")
		}
	default:
		return errors.New("only RSA and ECDSA keys work with browsers")
	}
	return nil
}

func (s *Store) checkChain(chain []*x509.Certificate) error {
	leaf := chain[0]
	now := s.now()
	if now.After(leaf.NotAfter) {
		return fmt.Errorf("the certificate expired on %s", leaf.NotAfter.UTC().Format("2006-01-02"))
	}
	if leaf.IsCA {
		return errors.New("the first certificate is a CA certificate; put the server certificate first")
	}
	if len(leaf.ExtKeyUsage) > 0 {
		ok := false
		for _, u := range leaf.ExtKeyUsage {
			if u == x509.ExtKeyUsageServerAuth || u == x509.ExtKeyUsageAny {
				ok = true
			}
		}
		if !ok {
			return errors.New("the certificate is not valid for TLS servers (no serverAuth usage)")
		}
	}
	if len(leaf.DNSNames)+len(leaf.IPAddresses) == 0 {
		return errors.New("the certificate has no subject alternative names; browsers will reject it")
	}
	for i := 0; i+1 < len(chain); i++ {
		if err := chain[i].CheckSignatureFrom(chain[i+1]); err != nil {
			return fmt.Errorf("certificate %d is not signed by certificate %d; order the chain leaf first", i+1, i+2)
		}
	}
	return nil
}

// Missing reports which of names the active certificate does not cover.
func (s *Store) Missing(names []string) []string {
	s.mu.RLock()
	l := s.cert.Leaf
	s.mu.RUnlock()
	if l == nil {
		return nil
	}
	var miss []string
	for _, n := range names {
		if l.VerifyHostname(n) != nil {
			miss = append(miss, n)
		}
	}
	sort.Strings(miss)
	return miss
}

func writeFile0600(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
