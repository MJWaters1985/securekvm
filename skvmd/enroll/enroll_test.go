// SPDX-License-Identifier: GPL-2.0-only

package enroll

import "testing"

func TestQR(t *testing.T) {
	b, err := QRPNG("otpauth://totp/securekvm:admin@kvm?secret=JBSWY3DPEHPK3PXP&issuer=securekvm")
	if err != nil || len(b) < 100 || string(b[1:4]) != "PNG" {
		t.Fatalf("%v %d", err, len(b))
	}
}

func TestStore(t *testing.T) {
	s := New()
	s.Put("tok", "SECRET")
	if s.Get("tok") != "SECRET" || s.Get("other") != "" {
		t.Fatal("get")
	}
	s.Drop("tok")
	if s.Get("tok") != "" {
		t.Fatal("drop")
	}
}
