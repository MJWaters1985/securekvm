// SPDX-License-Identifier: GPL-2.0-only

// Package update reads signed SecureKVM update bundles.
//
// A bundle is a plain (ustar) tar file whose members come in this order:
//
//	manifest.json    what the bundle holds: board, version, rollback index,
//	                 and the size and SHA-256 of each image
//	manifest.sig     ECDSA P-384 / SHA-384 signature (DER) of manifest.json
//	signer.pem       the signing certificate, then any intermediates
//	rootfs.squashfs  the images, in the manifest's order
//	boot-b.img
//	boot-a.img
//
// The device trusts one or more offline root certificates built into the
// image. The signing certificate must chain to one of them and allow code
// signing, so a signing key (a file now, a YubiKey later) can be replaced
// or revoked without touching devices. The manifest is checked before any
// image is read, and every image is checked against the manifest's hash as
// it is streamed, so nothing unsigned is ever accepted.
package update

import (
	"archive/tar"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash"
	"io"
	"regexp"
	"time"
)

// Format is the bundle format this code reads.
const Format = 1

// Product is the manifest's product name.
const Product = "SecureKVM"

// Payloads are the images a bundle carries, in bundle order.
var Payloads = []string{"rootfs.squashfs", "boot-b.img", "boot-a.img"}

const (
	maxManifest = 64 << 10
	maxSig      = 1 << 10
	maxCerts    = 64 << 10
)

var (
	versionRE = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
	shaRE     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// File is one image in the manifest.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes a bundle. It is what gets signed.
type Manifest struct {
	Format     int    `json:"format"`
	Product    string `json:"product"`
	Board      string `json:"board"`
	Compatible string `json:"compatible"`
	Version    string `json:"version"`
	Rollback   int    `json:"rollback"`
	Created    string `json:"created"`
	Files      []File `json:"files"`
}

// Policy is what this device accepts.
type Policy struct {
	Roots          *x509.CertPool
	Revoked        map[string]bool // SHA-256 (hex) of revoked signing certificates
	Board          string          // e.g. "rm1pe"
	Compatible     []string        // the device tree's compatible strings
	Rollback       int             // the running image's rollback index
	AllowDowngrade bool            // accept a lower rollback index (owner override)
	Now            time.Time       // for certificate validity
}

// Bundle is an opened bundle whose manifest has been verified.
type Bundle struct {
	Manifest Manifest
	Signer   *x509.Certificate
	Digest   string         // SHA-256 (hex) of the signed manifest: names this exact bundle
	signed   []signedMember // the first three members as read, for InstallSlot
	tr       *tar.Reader
	next     int
}

type signedMember struct {
	name string
	data []byte
}

// Error is a bundle that was refused; the message says why, for the owner.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

func refuse(format string, a ...any) error { return &Error{fmt.Sprintf(format, a...)} }

// Open reads and verifies a bundle's manifest, signature and signer. The
// images are read afterwards with Next.
func Open(r io.Reader, p Policy) (*Bundle, error) { return open(r, p, false) }

func open(r io.Reader, p Policy, atStart bool) (*Bundle, error) {
	return openKind(r, p, atStart, firmwareKind)
}

// kind is what a signed file is for; the manifest's product name says it.
type kind struct {
	product string
	files   []string
	what    string // for messages
}

var (
	firmwareKind = kind{Product, Payloads, "a firmware update"}
	startKind    = kind{StartProduct, []string{StartImage}, "a start program"}
)

func openKind(r io.Reader, p Policy, atStart bool, k kind) (*Bundle, error) {
	tr := tar.NewReader(r)
	manifest, err := member(tr, "manifest.json", maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := member(tr, "manifest.sig", maxSig)
	if err != nil {
		return nil, err
	}
	certPEM, err := member(tr, "signer.pem", maxCerts)
	if err != nil {
		return nil, err
	}
	if atStart {
		p.atSigning(certPEM)
	}
	signer, err := verifySignature(manifest, sig, certPEM, p)
	if err != nil {
		return nil, err
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(manifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, refuse("the manifest is not valid: %v", err)
	}
	if err := checkManifest(&m, p, k); err != nil {
		return nil, err
	}
	d := sha256.Sum256(manifest)
	return &Bundle{Manifest: m, Signer: signer, Digest: hex.EncodeToString(d[:]), tr: tr,
		signed: []signedMember{{"manifest.json", manifest}, {"manifest.sig", sig}, {"signer.pem", certPEM}}}, nil
}

// header moves to the next tar member, which must be the regular file name
// with a size of 1..max bytes (or exactly want, when want > 0).
func header(tr *tar.Reader, name string, want, max int64) (int64, error) {
	h, err := tr.Next()
	if err != nil {
		if err == io.EOF {
			return 0, refuse("not a complete update bundle (%s missing)", name)
		}
		return 0, refuse("not an update bundle: %v", err)
	}
	if h.Name != name || (h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA) {
		return 0, refuse("not an update bundle (found %q where %s belongs)", h.Name, name)
	}
	if (want > 0 && h.Size != want) || h.Size <= 0 || (want <= 0 && h.Size > max) {
		return 0, refuse("%s has an unexpected size (%d bytes)", name, h.Size)
	}
	return h.Size, nil
}

// member reads a small member whole.
func member(tr *tar.Reader, name string, max int64) ([]byte, error) {
	if _, err := header(tr, name, 0, max); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(tr, max))
	if err != nil {
		return nil, refuse("reading %s: %v", name, err)
	}
	return b, nil
}

func verifySignature(manifest, sig, certPEM []byte, p Policy) (*x509.Certificate, error) {
	var certs []*x509.Certificate
	for rest := certPEM; ; {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil, refuse("the signing certificate can't be read: %v", err)
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, refuse("the bundle has no signing certificate")
	}
	leaf := certs[0]
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	if p.Roots == nil {
		return nil, refuse("this device has no update root certificate, so it accepts no updates")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         p.Roots,
		Intermediates: inter,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		CurrentTime:   p.Now,
	}); err != nil {
		return nil, refuse("the bundle is not signed by a key this device trusts: %v", err)
	}
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return nil, refuse("the signing certificate is not a signing certificate")
	}
	fp := sha256.Sum256(leaf.Raw)
	if p.Revoked[hex.EncodeToString(fp[:])] {
		return nil, refuse("the signing certificate (%s) has been revoked", leaf.Subject.CommonName)
	}
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P384() {
		return nil, refuse("the signing key is not ECDSA P-384")
	}
	h := sha512.Sum384(manifest)
	if !ecdsa.VerifyASN1(pub, h[:], sig) {
		return nil, refuse("the bundle's signature is not valid (the manifest was changed or signed with another key)")
	}
	return leaf, nil
}

func checkManifest(m *Manifest, p Policy, k kind) error {
	if m.Format != Format {
		return refuse("bundle format %d is not supported (this version reads format %d)", m.Format, Format)
	}
	if m.Product != k.product {
		return refuse("this file is for %q; it is not %s", m.Product, k.what)
	}
	if m.Board != p.Board {
		return refuse("this bundle is for %q, not this device (%q)", m.Board, p.Board)
	}
	compatible := false
	for _, c := range p.Compatible {
		compatible = compatible || c == m.Compatible
	}
	if !compatible {
		return refuse("this bundle is for %q hardware, which this device is not", m.Compatible)
	}
	if !versionRE.MatchString(m.Version) {
		return refuse("the bundle's version %q is not valid", m.Version)
	}
	if m.Rollback < 0 {
		return refuse("the bundle's rollback index is not valid")
	}
	if k.product == StartProduct && m.Rollback < p.Rollback {
		return refuse("this start program (number %d) is older than the one on this device (number %d)", m.Rollback, p.Rollback)
	}
	if m.Rollback < p.Rollback && !p.AllowDowngrade {
		return refuse("version %s is older than the security level of the installed version (%d < %d); installing it needs the downgrade override (over SSH: skvmd update install -allow-downgrade)", m.Version, m.Rollback, p.Rollback)
	}
	if len(m.Files) != len(k.files) {
		return refuse("the bundle should hold %d images, not %d", len(k.files), len(m.Files))
	}
	for i, f := range m.Files {
		if f.Name != k.files[i] || f.Size <= 0 || !shaRE.MatchString(f.SHA256) {
			return refuse("the manifest's image list is not valid (entry %d)", i+1)
		}
		if f.Name == StartImage && f.Size > MaxStartImage {
			return refuse("%s is too big", f.Name)
		}
	}
	return nil
}

// File returns the manifest entry for name.
func (b *Bundle) File(name string) File {
	for _, f := range b.Manifest.Files {
		if f.Name == name {
			return f
		}
	}
	return File{}
}

// Next returns the next image and a reader of exactly its bytes. The reader
// fails at its end (with an *Error) if the bytes don't match the manifest,
// so a consumer that copies to the end has checked them. Next returns
// io.EOF after the last image, once it has made sure nothing follows.
func (b *Bundle) Next() (File, io.Reader, error) {
	if b.next == len(b.Manifest.Files) {
		h, err := b.tr.Next()
		if err == io.EOF {
			return File{}, nil, io.EOF
		}
		if err == nil {
			return File{}, nil, refuse("the bundle has an unexpected extra member %q", h.Name)
		}
		return File{}, nil, refuse("reading the bundle: %v", err)
	}
	f := b.Manifest.Files[b.next]
	if _, err := header(b.tr, f.Name, f.Size, 0); err != nil {
		return File{}, nil, err
	}
	b.next++
	return f, &checked{r: io.LimitReader(b.tr, f.Size), f: f, h: sha256.New()}, nil
}

type checked struct {
	r io.Reader
	f File
	h hash.Hash
	n int64
}

func (c *checked) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	c.n += int64(n)
	if err == io.EOF {
		if c.n != c.f.Size {
			return n, refuse("%s is cut short (%d of %d bytes)", c.f.Name, c.n, c.f.Size)
		}
		if hex.EncodeToString(c.h.Sum(nil)) != c.f.SHA256 {
			return n, refuse("%s does not match the signed manifest", c.f.Name)
		}
	} else if err != nil {
		err = refuse("reading %s: %v", c.f.Name, err)
	}
	return n, err
}
