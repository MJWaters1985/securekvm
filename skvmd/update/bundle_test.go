// SPDX-License-Identifier: GPL-2.0-only

package update

import (
	"archive/tar"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

type ca struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newRoot(t *testing.T, name string) ca {
	key, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.AddDate(-1, 0, 0),
		NotAfter:              now.AddDate(20, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return ca{c, key}
}

type signerOpts struct {
	eku      x509.ExtKeyUsage
	curve    elliptic.Curve
	notAfter time.Time
}

func newSigner(t *testing.T, root ca, o signerOpts) ([]byte, *ecdsa.PrivateKey) {
	if o.curve == nil {
		o.curve = elliptic.P384()
	}
	if o.eku == 0 {
		o.eku = x509.ExtKeyUsageCodeSigning
	}
	if o.notAfter.IsZero() {
		o.notAfter = now.AddDate(5, 0, 0)
	}
	key, _ := ecdsa.GenerateKey(o.curve, rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "test signer"},
		NotBefore:             now.AddDate(0, -1, 0),
		NotAfter:              o.notAfter,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{o.eku},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, root.cert, &key.PublicKey, root.key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), key
}

type tmember struct {
	name string
	data []byte
}

func sign(t *testing.T, key *ecdsa.PrivateKey, b []byte) []byte {
	h := sha512.Sum384(b)
	sig, err := ecdsa.SignASN1(rand.Reader, key, h[:])
	if err != nil {
		t.Fatal(err)
	}
	return sig
}

func images() map[string][]byte {
	return map[string][]byte{
		"rootfs.squashfs": bytes.Repeat([]byte("root"), 5000),
		"boot-b.img":      bytes.Repeat([]byte("kernB"), 3000),
		"boot-a.img":      bytes.Repeat([]byte("kernA"), 3000),
	}
}

func manifestFor(imgs map[string][]byte) Manifest {
	m := Manifest{Format: 1, Product: "SecureKVM", Board: "rm1pe", Compatible: "glinet,gl-rm1pe",
		Version: "v0.1.0", Rollback: 1, Created: "2026-12-01T00:00:00Z"}
	for _, n := range Payloads {
		s := sha256.Sum256(imgs[n])
		m.Files = append(m.Files, File{Name: n, Size: int64(len(imgs[n])), SHA256: hex.EncodeToString(s[:])})
	}
	return m
}

func makeTar(t *testing.T, ms []tmember) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, m := range ms {
		if err := tw.WriteHeader(&tar.Header{Name: m.name, Mode: 0o644, Size: int64(len(m.data)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}); err != nil {
			t.Fatal(err)
		}
		tw.Write(m.data)
	}
	tw.Close()
	return buf.Bytes()
}

// bundle builds a bundle; mutate may change the members before they are written.
func bundle(t *testing.T, certPEM []byte, key *ecdsa.PrivateKey, m Manifest, imgs map[string][]byte, mutate func([]tmember) []tmember) []byte {
	mj, _ := json.Marshal(m)
	ms := []tmember{{"manifest.json", mj}, {"manifest.sig", sign(t, key, mj)}, {"signer.pem", certPEM}}
	for _, n := range Payloads {
		ms = append(ms, tmember{n, imgs[n]})
	}
	if mutate != nil {
		ms = mutate(ms)
	}
	return makeTar(t, ms)
}

func policy(roots ...ca) Policy {
	pool := x509.NewCertPool()
	for _, r := range roots {
		pool.AddCert(r.cert)
	}
	return Policy{Roots: pool, Board: "rm1pe", Compatible: []string{"glinet,gl-rm1pe", "rockchip,rv1126b"}, Rollback: 1, Now: now}
}

func installTo(t *testing.T, data []byte, p Policy) (Targets, Written, error) {
	dir := t.TempDir()
	tg := Targets{Rootfs: filepath.Join(dir, "backup"), BootB: filepath.Join(dir, "recovery"), BootA: filepath.Join(dir, "boot-a.img")}
	b, err := Open(bytes.NewReader(data), p)
	if err != nil {
		return tg, Written{}, err
	}
	w, err := Install(b, tg)
	return tg, w, err
}

func TestGoodBundleInstalls(t *testing.T) {
	root := newRoot(t, "root")
	cert, key := newSigner(t, root, signerOpts{})
	imgs := images()
	tg, w, err := installTo(t, bundle(t, cert, key, manifestFor(imgs), imgs, nil), policy(root))
	if err != nil {
		t.Fatal(err)
	}
	for path, n := range map[string]string{tg.Rootfs: "rootfs.squashfs", tg.BootB: "boot-b.img", tg.BootA: "boot-a.img"} {
		got, _ := os.ReadFile(path)
		if !bytes.Equal(got, imgs[n]) {
			t.Fatalf("%s: wrong contents", n)
		}
	}
	if w.RootfsSize != int64(len(imgs["rootfs.squashfs"])) || len(w.RootfsSHA256) != 64 {
		t.Fatalf("%+v", w)
	}
}

func wantRefused(t *testing.T, err error, substr string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("got %v, want a refusal mentioning %q", err, substr)
	}
	if !strings.Contains(e.Msg, substr) {
		t.Fatalf("refusal %q does not mention %q", e.Msg, substr)
	}
}

func TestRefusals(t *testing.T) {
	root := newRoot(t, "root")
	other := newRoot(t, "someone else")
	cert, key := newSigner(t, root, signerOpts{})
	imgs := images()
	good := manifestFor(imgs)

	t.Run("other root", func(t *testing.T) {
		c, k := newSigner(t, other, signerOpts{})
		_, _, err := installTo(t, bundle(t, c, k, good, imgs, nil), policy(root))
		wantRefused(t, err, "not signed by a key this device trusts")
	})
	t.Run("no roots", func(t *testing.T) {
		p := policy(root)
		p.Roots = nil
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, nil), p)
		wantRefused(t, err, "accepts no updates")
	})
	t.Run("wrong key usage", func(t *testing.T) {
		c, k := newSigner(t, root, signerOpts{eku: x509.ExtKeyUsageServerAuth})
		_, _, err := installTo(t, bundle(t, c, k, good, imgs, nil), policy(root))
		wantRefused(t, err, "not signed by a key this device trusts")
	})
	t.Run("expired signer", func(t *testing.T) {
		c, k := newSigner(t, root, signerOpts{notAfter: now.AddDate(0, 0, -1)})
		_, _, err := installTo(t, bundle(t, c, k, good, imgs, nil), policy(root))
		wantRefused(t, err, "not signed by a key this device trusts")
	})
	t.Run("P-256 signer", func(t *testing.T) {
		c, k := newSigner(t, root, signerOpts{curve: elliptic.P256()})
		_, _, err := installTo(t, bundle(t, c, k, good, imgs, nil), policy(root))
		wantRefused(t, err, "P-384")
	})
	t.Run("revoked", func(t *testing.T) {
		blk, _ := pem.Decode(cert)
		fp := sha256.Sum256(blk.Bytes)
		p := policy(root)
		p.Revoked = map[string]bool{hex.EncodeToString(fp[:]): true}
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, nil), p)
		wantRefused(t, err, "revoked")
	})
	t.Run("changed manifest", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember {
			ms[0].data = bytes.Replace(ms[0].data, []byte("v0.1.0"), []byte("v0.1.1"), 1)
			return ms
		}), policy(root))
		wantRefused(t, err, "signature is not valid")
	})
	t.Run("changed image", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember {
			d := append([]byte(nil), ms[3].data...)
			d[100] ^= 1
			ms[3].data = d
			return ms
		}), policy(root))
		wantRefused(t, err, "does not match the signed manifest")
	})
	t.Run("swapped kernels", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember {
			ms[4].name, ms[5].name = ms[5].name, ms[4].name
			return ms
		}), policy(root))
		wantRefused(t, err, "boot-b.img belongs")
	})
	t.Run("extra member", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember {
			return append(ms, tmember{"evil.sh", []byte("x")})
		}), policy(root))
		wantRefused(t, err, "extra member")
	})
	t.Run("missing image", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember { return ms[:5] }), policy(root))
		wantRefused(t, err, "boot-a.img missing")
	})
	t.Run("other board", func(t *testing.T) {
		m := good
		m.Board = "rm4pe"
		_, _, err := installTo(t, bundle(t, cert, key, m, imgs, nil), policy(root))
		wantRefused(t, err, "not this device")
	})
	t.Run("other hardware", func(t *testing.T) {
		m := good
		m.Compatible = "glinet,gl-rm4pe"
		_, _, err := installTo(t, bundle(t, cert, key, m, imgs, nil), policy(root))
		wantRefused(t, err, "hardware")
	})
	t.Run("downgrade", func(t *testing.T) {
		m := good
		m.Rollback = 0
		data := bundle(t, cert, key, m, imgs, nil)
		_, _, err := installTo(t, data, policy(root))
		wantRefused(t, err, "downgrade override")
		p := policy(root)
		p.AllowDowngrade = true
		if _, _, err := installTo(t, data, p); err != nil {
			t.Fatalf("with the override: %v", err)
		}
	})
	t.Run("bad version", func(t *testing.T) {
		m := good
		m.Version = "1; reboot"
		_, _, err := installTo(t, bundle(t, cert, key, m, imgs, nil), policy(root))
		wantRefused(t, err, "version")
	})
	t.Run("unknown field", func(t *testing.T) {
		mj, _ := json.Marshal(good)
		mj = append(mj[:len(mj)-1], []byte(`,"post_install":"rm -rf /"}`)...)
		ms := []tmember{{"manifest.json", mj}, {"manifest.sig", sign(t, key, mj)}, {"signer.pem", cert}}
		_, _, err := installTo(t, makeTar(t, ms), policy(root))
		wantRefused(t, err, "not valid")
	})
	t.Run("not a tar", func(t *testing.T) {
		_, err := Open(strings.NewReader("hello"), policy(root))
		wantRefused(t, err, "not")
	})
	t.Run("image size differs from manifest", func(t *testing.T) {
		_, _, err := installTo(t, bundle(t, cert, key, good, imgs, func(ms []tmember) []tmember {
			ms[3].data = ms[3].data[:len(ms[3].data)-1]
			return ms
		}), policy(root))
		wantRefused(t, err, "unexpected size")
	})
}

func TestIntermediateChain(t *testing.T) {
	root := newRoot(t, "root")
	ikey, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	itmpl := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "intermediate"},
		NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	ider, _ := x509.CreateCertificate(rand.Reader, itmpl, root.cert, &ikey.PublicKey, root.key)
	icert, _ := x509.ParseCertificate(ider)
	// The root says MaxPathLenZero: an intermediate must be refused.
	cert, key := newSigner(t, ca{icert, ikey}, signerOpts{})
	chain := append(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ider})...)
	imgs := images()
	_, _, err := installTo(t, bundle(t, chain, key, manifestFor(imgs), imgs, nil), policy(root))
	wantRefused(t, err, "not signed by a key this device trusts")
}

