package protocol

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestHybridSignatures(t *testing.T) {
	s, err := NewSoftwareSigner()
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello")
	sig, err := s.Sign(PurposeHello, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(s.PublicKey(), PurposeHello, msg, sig); err != nil {
		t.Fatalf("good signature: %v", err)
	}
	if Verify(s.PublicKey(), PurposeResult, msg, sig) == nil {
		t.Fatal("a hello signature passed as a result")
	}
	if Verify(s.PublicKey(), PurposeHello, []byte("hellp"), sig) == nil {
		t.Fatal("changed message passed")
	}
	// Each half alone is not enough.
	broken := sig
	broken.MLDSA = bytes.Repeat([]byte{0}, len(sig.MLDSA))
	if err := Verify(s.PublicKey(), PurposeHello, msg, broken); err == nil || !strings.Contains(err.Error(), "ml-dsa") {
		t.Fatalf("broken ML-DSA half: %v", err)
	}
	broken = sig
	broken.ECDSA = []byte{1, 2, 3}
	if err := Verify(s.PublicKey(), PurposeHello, msg, broken); err == nil || !strings.Contains(err.Error(), "ecdsa") {
		t.Fatalf("broken ECDSA half: %v", err)
	}
	// Keys survive a save and load.
	ec, ml, _ := s.Marshal()
	s2, err := LoadSoftwareSigner(ec, ml)
	if err != nil || !bytes.Equal(s2.PublicKey().MLDSA, s.PublicKey().MLDSA) {
		t.Fatalf("reload: %v", err)
	}
}

func TestCertificates(t *testing.T) {
	ca, err := NewCA(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	again, _ := NewCA(bytes.Repeat([]byte{7}, 32))
	if !bytes.Equal(ca.PublicKey().MLDSA, again.PublicKey().MLDSA) {
		t.Fatal("the same seed gave different CA keys")
	}
	s, _ := NewSoftwareSigner()
	name, _ := NewName(5)
	sc, err := ca.Issue(Certificate{Name: name, InstanceID: "i1", PublicKey: s.PublicKey(), KeyStore: "software", IssuedAt: time.Now().UTC(), Serial: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCertificate(ca.PublicKey(), sc); err != nil {
		t.Fatalf("good certificate: %v", err)
	}
	forged := sc
	forged.Certificate.Name = "Batiyao-ZZZZZ"
	if VerifyCertificate(ca.PublicKey(), forged) == nil {
		t.Fatal("a renamed certificate verified")
	}
	other, _ := NewCA(bytes.Repeat([]byte{8}, 32))
	if VerifyCertificate(other.PublicKey(), sc) == nil {
		t.Fatal("another CA's key verified the certificate")
	}
}

func TestNames(t *testing.T) {
	for i := 0; i < 200; i++ {
		n, _ := NewName(5)
		if !ValidName(n) || len(n) != len("Batiyao-")+5 || strings.ContainsAny(n[8:], "ILOU") {
			t.Fatalf("bad name %q", n)
		}
	}
	for _, bad := range []string{"Batiyao-7KQ", "Batiyao-7KQ2XAB", "batiyao-7KQ2X", "Batiyao-7KQ2I", "Studio-7KQ2X"} {
		if ValidName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestResultMessageWithoutFiles(t *testing.T) {
	r := []byte(`{"kind":"text.generate"}`)
	if !bytes.Equal(ResultMessage("t1", r, nil), ResultMessage("t1", r, []string{})) {
		t.Fatal("no files signs differently from an empty list")
	}
}

// An engine from 0.18.0 accepts a certificate with a 10-character name (the
// check it runs at enrol), and still one named before.
func TestCertificateNameLengths(t *testing.T) {
	ca, _ := NewCA(bytes.Repeat([]byte{7}, 32))
	s, _ := NewSoftwareSigner()
	for _, n := range []int{NameLength, 5} {
		name, _ := NewName(n)
		sc, err := ca.Issue(Certificate{Name: name, InstanceID: "i1", PublicKey: s.PublicKey(), KeyStore: "software", IssuedAt: time.Now().UTC(), Serial: "1"})
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyCertificate(ca.PublicKey(), sc); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	sc, _ := ca.Issue(Certificate{Name: "Batiyao-ABCDEFGHJ", InstanceID: "i1", PublicKey: s.PublicKey(), KeyStore: "software", IssuedAt: time.Now().UTC(), Serial: "1"})
	if VerifyCertificate(ca.PublicKey(), sc) == nil {
		t.Error("a 9-character name verified")
	}
}
