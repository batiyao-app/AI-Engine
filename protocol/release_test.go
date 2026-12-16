package protocol

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestReleaseSignature(t *testing.T) {
	s, err := NewReleaseSigner(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sums := []byte("c608df4006508c68c325ab26133a91455245cc2fabf74e28795395531e31a24c  batiyao-engine-linux-amd64\n")
	sr, err := s.Sign("v1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	sig := mustJSON(t, sr)
	got, err := VerifyRelease(s.PublicKey(), "v1.2.3", sums, sig)
	if err != nil || got["batiyao-engine-linux-amd64"] != "c608df4006508c68c325ab26133a91455245cc2fabf74e28795395531e31a24c" {
		t.Fatalf("a good release did not verify: %v %v", got, err)
	}
	if _, err := VerifyRelease(s.PublicKey(), "v1.2.4", sums, sig); err == nil {
		t.Error("a signature was accepted for another tag")
	}
	if _, err := VerifyRelease(s.PublicKey(), "v1.2.3", append(sums, 'x'), sig); err == nil {
		t.Error("a changed SHA256SUMS was accepted")
	}
	other, _ := NewReleaseSigner(bytes.Repeat([]byte{8}, 32))
	if _, err := VerifyRelease(other.PublicKey(), "v1.2.3", sums, sig); err == nil {
		t.Error("another key's signature was accepted")
	}
	if len(ReleaseKey.Ed25519) != 32 || len(ReleaseKey.MLDSA) == 0 {
		t.Error("the pinned release key is malformed")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
