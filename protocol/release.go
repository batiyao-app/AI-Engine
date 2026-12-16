package protocol

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

// Releases are signed by Batiyao (owner, 2026-12-16: "signed releases only"
// is a promise the engine keeps). Each release's SHA256SUMS is signed with
// Ed25519 and ML-DSA-65 together, by a key held only by Batiyao; the public
// half ships in every engine (ReleaseKey). The signature is the release's
// SHA256SUMS.sig.

// ReleasePublicKey is the pair of keys releases are checked against.
type ReleasePublicKey struct {
	Ed25519 []byte `json:"ed25519"`
	MLDSA   []byte `json:"mldsa65"`
}

// SignedRelease is SHA256SUMS.sig: a release tag, the sha256 of its
// SHA256SUMS file, and Batiyao's two signatures over both.
type SignedRelease struct {
	Tag        string `json:"tag"`
	SumsSHA256 string `json:"sha256sums_sha256"`
	Ed25519    []byte `json:"ed25519"`
	MLDSA      []byte `json:"mldsa65"`
}

// ReleaseSigner signs releases. Its two keys come from one 32-byte seed
// held only by Batiyao.
type ReleaseSigner struct {
	ed  ed25519.PrivateKey
	ml  *mldsa65.PrivateKey
	pub ReleasePublicKey
}

// NewReleaseSigner derives the release keys from their seed.
func NewReleaseSigner(seed []byte) (*ReleaseSigner, error) {
	if len(seed) != 32 {
		return nil, errors.New("release seed must be 32 bytes")
	}
	edSeed := sha256.Sum256(append([]byte("batiyao-engine-release-ed25519\n"), seed...))
	mlSeed := sha256.Sum256(append([]byte("batiyao-engine-release-mldsa65\n"), seed...))
	ed := ed25519.NewKeyFromSeed(edSeed[:])
	mlPub, ml := mldsa65.NewKeyFromSeed(&mlSeed)
	mp, err := mlPub.MarshalBinary()
	if err != nil {
		return nil, err
	}
	return &ReleaseSigner{ed: ed, ml: ml, pub: ReleasePublicKey{Ed25519: ed.Public().(ed25519.PublicKey), MLDSA: mp}}, nil
}

func (s *ReleaseSigner) PublicKey() ReleasePublicKey { return s.pub }

func releaseBytes(tag, sumsSHA256 string) []byte {
	return []byte("batiyao-engine-release-v1\n" + tag + "\n" + sumsSHA256)
}

// Sign signs a release's SHA256SUMS.
func (s *ReleaseSigner) Sign(tag string, sums []byte) (SignedRelease, error) {
	if !validTag(tag) {
		return SignedRelease{}, fmt.Errorf("%q is not a release tag like v1.2.3", tag)
	}
	h := sha256.Sum256(sums)
	sr := SignedRelease{Tag: tag, SumsSHA256: fmt.Sprintf("%x", h)}
	b := releaseBytes(sr.Tag, sr.SumsSHA256)
	ms := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(s.ml, b, nil, true, ms); err != nil {
		return SignedRelease{}, err
	}
	sr.Ed25519, sr.MLDSA = ed25519.Sign(s.ed, b), ms
	return sr, nil
}

// VerifyRelease checks that sums is the SHA256SUMS Batiyao signed for tag,
// with both signatures, and returns its entries (file name -> sha256).
func VerifyRelease(key ReleasePublicKey, tag string, sums, sig []byte) (map[string]string, error) {
	var sr SignedRelease
	if err := json.Unmarshal(sig, &sr); err != nil {
		return nil, fmt.Errorf("SHA256SUMS.sig can't be read: %w", err)
	}
	if sr.Tag != tag {
		return nil, fmt.Errorf("SHA256SUMS.sig is for %s, not %s", sr.Tag, tag)
	}
	h := sha256.Sum256(sums)
	if sr.SumsSHA256 != fmt.Sprintf("%x", h) {
		return nil, errors.New("SHA256SUMS is not the file Batiyao signed")
	}
	b := releaseBytes(sr.Tag, sr.SumsSHA256)
	if len(key.Ed25519) != ed25519.PublicKeySize || !ed25519.Verify(key.Ed25519, b, sr.Ed25519) {
		return nil, errors.New("the release's Ed25519 signature does not verify")
	}
	var mk mldsa65.PublicKey
	if err := mk.UnmarshalBinary(key.MLDSA); err != nil {
		return nil, err
	}
	if !mldsa65.Verify(&mk, b, nil, sr.MLDSA) {
		return nil, errors.New("the release's ML-DSA signature does not verify")
	}
	return ParseSums(sums)
}

// ParseSums reads a SHA256SUMS file: "<sha256>  <file>" per line.
func ParseSums(sums []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 2 || len(f[0]) != 64 {
			return nil, fmt.Errorf("SHA256SUMS line %q is not \"<sha256>  <file>\"", line)
		}
		out[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
	}
	if len(out) == 0 {
		return nil, errors.New("SHA256SUMS is empty")
	}
	return out, sc.Err()
}

func validTag(tag string) bool {
	if !strings.HasPrefix(tag, "v") || len(tag) < 6 || len(tag) > 40 {
		return false
	}
	for _, r := range tag[1:] {
		if !(r >= '0' && r <= '9' || r == '.' || r >= 'a' && r <= 'z' || r == '-') {
			return false
		}
	}
	return true
}

func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
