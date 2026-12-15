package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

// Batiyao's certificate authority signs each instance's name with Ed25519 and
// ML-DSA-65 together. An engine checks the certificate it is given against
// Batiyao's two public keys, which ship in the engine.

// Certificate ties a Batiyao-assigned name to an instance's keys and hardware.
type Certificate struct {
	Name         string    `json:"name"`
	InstanceID   string    `json:"instance_id"`
	PublicKey    PublicKey `json:"public_key"`
	KeyStore     string    `json:"key_store"`
	HardwareHash string    `json:"hardware_hash"`
	IssuedAt     time.Time `json:"issued_at"`
	Serial       string    `json:"serial"`
}

// SignedCertificate is a certificate with Batiyao's two signatures.
type SignedCertificate struct {
	Certificate Certificate `json:"certificate"`
	Ed25519     []byte      `json:"ed25519"`
	MLDSA       []byte      `json:"mldsa65"`
}

// CAPublicKey is Batiyao's pair of public keys.
type CAPublicKey struct {
	Ed25519 []byte `json:"ed25519"`
	MLDSA   []byte `json:"mldsa65"`
}

// CA signs certificates. Its two keys come from one 32-byte seed held only by
// Batiyao's engine service.
type CA struct {
	ed  ed25519.PrivateKey
	ml  *mldsa65.PrivateKey
	pub CAPublicKey
}

// NewCA derives the CA's keys from its seed.
func NewCA(seed []byte) (*CA, error) {
	if len(seed) != 32 {
		return nil, errors.New("CA seed must be 32 bytes")
	}
	edSeed := sha256.Sum256(append([]byte("batiyao-engine-ca-ed25519\n"), seed...))
	mlSeed := sha256.Sum256(append([]byte("batiyao-engine-ca-mldsa65\n"), seed...))
	ed := ed25519.NewKeyFromSeed(edSeed[:])
	mlPub, ml := mldsa65.NewKeyFromSeed(&mlSeed)
	mp, err := mlPub.MarshalBinary()
	if err != nil {
		return nil, err
	}
	return &CA{ed: ed, ml: ml, pub: CAPublicKey{Ed25519: ed.Public().(ed25519.PublicKey), MLDSA: mp}}, nil
}

func (ca *CA) PublicKey() CAPublicKey { return ca.pub }

func certBytes(c Certificate) ([]byte, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return append([]byte("batiyao-engine-cert-v1\n"), b...), nil
}

// Issue signs a certificate.
func (ca *CA) Issue(c Certificate) (SignedCertificate, error) {
	b, err := certBytes(c)
	if err != nil {
		return SignedCertificate{}, err
	}
	ms := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(ca.ml, b, nil, true, ms); err != nil {
		return SignedCertificate{}, err
	}
	return SignedCertificate{Certificate: c, Ed25519: ed25519.Sign(ca.ed, b), MLDSA: ms}, nil
}

// VerifyCertificate checks both of Batiyao's signatures and the name's form.
func VerifyCertificate(ca CAPublicKey, sc SignedCertificate) error {
	if !ValidName(sc.Certificate.Name) {
		return fmt.Errorf("certificate name %q is not a Batiyao instance name", sc.Certificate.Name)
	}
	b, err := certBytes(sc.Certificate)
	if err != nil {
		return err
	}
	if len(ca.Ed25519) != ed25519.PublicKeySize || !ed25519.Verify(ca.Ed25519, b, sc.Ed25519) {
		return errors.New("certificate's Ed25519 signature does not verify")
	}
	var mk mldsa65.PublicKey
	if err := mk.UnmarshalBinary(ca.MLDSA); err != nil {
		return err
	}
	if !mldsa65.Verify(&mk, b, nil, sc.MLDSA) {
		return errors.New("certificate's ML-DSA signature does not verify")
	}
	return nil
}
