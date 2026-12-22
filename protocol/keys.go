// Package protocol is the wire format between a Batiyao AI Engine instance
// and Batiyao: hybrid post-quantum signatures, Batiyao's certificates for
// instance names, enrolment and the messages on an instance's connection.
// The engine and Batiyao's engine service both use this package, so the
// format exists in one place.
package protocol

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

// Every signature is hybrid: ECDSA P-256 (which a TPM or Secure Enclave can
// hold) and ML-DSA-65 (post-quantum). Both must verify. Each signature also
// names its purpose, so one signed for a quote can never pass as a result.

// PublicKey is an instance's pair of public keys.
type PublicKey struct {
	ECDSA []byte `json:"ecdsa_p256"` // PKIX DER
	MLDSA []byte `json:"mldsa65"`    // packed ML-DSA-65 public key
}

// Signature is a hybrid signature.
type Signature struct {
	ECDSA []byte `json:"ecdsa_p256"` // ASN.1
	MLDSA []byte `json:"mldsa65"`
}

// Signer signs with an instance's keys. The software signer below is for
// development; the engine's TPM and Secure Enclave signers keep the ECDSA
// key in the chip and the ML-DSA key sealed by it.
type Signer interface {
	PublicKey() PublicKey
	Sign(purpose string, msg []byte) (Signature, error)
	// KeyStore says where the keys live: "tpm2", "secure_enclave" or "software".
	KeyStore() string
}

// Signature purposes.
const (
	PurposeEnrol  = "enrol"
	PurposeHello  = "hello"
	PurposeResult = "result"
	PurposeFile   = "file" // a file a tool's card names (FileMessage)
)

func signedBytes(purpose string, msg []byte) []byte {
	h := sha256.Sum256(msg)
	return append([]byte("batiyao-engine-v1\n"+purpose+"\n"), h[:]...)
}

// Verify checks a hybrid signature: both halves, against the same message.
func Verify(pub PublicKey, purpose string, msg []byte, sig Signature) error {
	k, err := x509.ParsePKIXPublicKey(pub.ECDSA)
	if err != nil {
		return fmt.Errorf("ecdsa key: %w", err)
	}
	ek, ok := k.(*ecdsa.PublicKey)
	if !ok || ek.Curve != elliptic.P256() {
		return errors.New("ecdsa key is not P-256")
	}
	digest := sha256.Sum256(signedBytes(purpose, msg))
	if !ecdsa.VerifyASN1(ek, digest[:], sig.ECDSA) {
		return errors.New("ecdsa signature does not verify")
	}
	var mk mldsa65.PublicKey
	if err := mk.UnmarshalBinary(pub.MLDSA); err != nil {
		return fmt.Errorf("ml-dsa key: %w", err)
	}
	if !mldsa65.Verify(&mk, signedBytes(purpose, msg), nil, sig.MLDSA) {
		return errors.New("ml-dsa signature does not verify")
	}
	return nil
}

// SoftwareSigner keeps both keys in memory. Development and tests only: an
// instance enrolled with it is marked "software" and never shows a lock.
type SoftwareSigner struct {
	ec *ecdsa.PrivateKey
	ml *mldsa65.PrivateKey
	pk PublicKey
}

// NewSoftwareSigner makes fresh keys.
func NewSoftwareSigner() (*SoftwareSigner, error) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	mlPub, ml, err := mldsa65.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return softwareFrom(ec, ml, mlPub)
}

func softwareFrom(ec *ecdsa.PrivateKey, ml *mldsa65.PrivateKey, mlPub *mldsa65.PublicKey) (*SoftwareSigner, error) {
	der, err := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	if err != nil {
		return nil, err
	}
	mp, err := mlPub.MarshalBinary()
	if err != nil {
		return nil, err
	}
	return &SoftwareSigner{ec: ec, ml: ml, pk: PublicKey{ECDSA: der, MLDSA: mp}}, nil
}

// MarshalSoftwareSigner and LoadSoftwareSigner keep a development signer
// between runs.
func (s *SoftwareSigner) Marshal() ([]byte, []byte, error) {
	ec, err := x509.MarshalECPrivateKey(s.ec)
	if err != nil {
		return nil, nil, err
	}
	ml, err := s.ml.MarshalBinary()
	return ec, ml, err
}

func LoadSoftwareSigner(ecDER, mlRaw []byte) (*SoftwareSigner, error) {
	ec, err := x509.ParseECPrivateKey(ecDER)
	if err != nil {
		return nil, err
	}
	var ml mldsa65.PrivateKey
	if err := ml.UnmarshalBinary(mlRaw); err != nil {
		return nil, err
	}
	return softwareFrom(ec, &ml, ml.Public().(*mldsa65.PublicKey))
}

func (s *SoftwareSigner) PublicKey() PublicKey { return s.pk }
func (s *SoftwareSigner) KeyStore() string     { return "software" }

func (s *SoftwareSigner) Sign(purpose string, msg []byte) (Signature, error) {
	b := signedBytes(purpose, msg)
	digest := sha256.Sum256(b)
	es, err := ecdsa.SignASN1(rand.Reader, s.ec, digest[:])
	if err != nil {
		return Signature{}, err
	}
	ms := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(s.ml, b, nil, true, ms); err != nil {
		return Signature{}, err
	}
	return Signature{ECDSA: es, MLDSA: ms}, nil
}
