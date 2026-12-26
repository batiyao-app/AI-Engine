package plugin

import (
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"math/big"
	"slices"
	"strings"
)

// The parts of Web Crypto that are RSA's, and AES without a check (CBC and
// CTR), for crypto.go.

var rsaAlgorithms = []string{"RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP"}

var cryptoHashes = map[string]crypto.Hash{"SHA-1": crypto.SHA1, "SHA-256": crypto.SHA256, "SHA-384": crypto.SHA384, "SHA-512": crypto.SHA512}

const maxRSA = 4096 // bits: making a longer key takes minutes

// rsaUses are what a private and a public key of an algorithm can do.
func rsaUses(alg string) (private, public []string) {
	if alg == "RSA-OAEP" {
		return []string{"decrypt", "unwrapKey"}, []string{"encrypt", "wrapKey"}
	}
	return []string{"sign"}, []string{"verify"}
}

func generateRSA(q cryptoRequest, exponent []byte) (*rsa.PrivateKey, error) {
	if new(big.Int).SetBytes(exponent).Int64() != 65537 || len(exponent) > 8 {
		return nil, unsupported("a public exponent other than 65537")
	}
	if q.Alg.ModulusLength < 1024 || q.Alg.ModulusLength > maxRSA || q.Alg.ModulusLength%8 != 0 {
		return nil, unsupported("an RSA key of this length")
	}
	k, err := rsa.GenerateKey(rand.Reader, q.Alg.ModulusLength)
	if err != nil {
		return nil, errOp
	}
	return k, nil
}

// rsaFromJWK reads a key; the private one is nil for a public one.
func rsaFromJWK(j *jwk) (*rsa.PrivateKey, *rsa.PublicKey, error) {
	num := func(s string) *big.Int {
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
		if err != nil {
			return new(big.Int)
		}
		return new(big.Int).SetBytes(b)
	}
	e := num(j.E)
	pub := &rsa.PublicKey{N: num(j.N), E: int(e.Int64())}
	if j.Kty != "RSA" || pub.N.BitLen() < 1024 || pub.N.BitLen() > 16384 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
		return nil, nil, errData
	}
	if j.D == "" {
		return nil, pub, nil
	}
	p := &rsa.PrivateKey{PublicKey: *pub, D: num(j.D), Primes: []*big.Int{num(j.P), num(j.Q)}}
	if p.Primes[0].Sign() <= 0 || p.Primes[1].Sign() <= 0 || p.Validate() != nil {
		return nil, nil, errData
	}
	p.Precompute()
	return p, &p.PublicKey, nil
}

func rsaToJWK(k *cryptoKey) jwk {
	enc := func(n *big.Int) string { return base64.RawURLEncoding.EncodeToString(n.Bytes()) }
	j := jwk{Kty: "RSA", Ext: true, KeyOps: k.usages, N: enc(k.rsaPub.N), E: enc(big.NewInt(int64(k.rsaPub.E)))}
	bits := strings.TrimPrefix(k.hash, "SHA-")
	switch k.alg {
	case "RSASSA-PKCS1-v1_5":
		j.Alg = "RS" + bits
	case "RSA-PSS":
		j.Alg = "PS" + bits
	case "RSA-OAEP":
		if j.Alg = "RSA-OAEP"; bits != "1" {
			j.Alg += "-" + bits
		}
	}
	if p := k.rsaPriv; p != nil {
		p.Precompute()
		j.D, j.P, j.Q = enc(p.D), enc(p.Primes[0]), enc(p.Primes[1])
		j.DP, j.DQ, j.QI = enc(p.Precomputed.Dp), enc(p.Precomputed.Dq), enc(p.Precomputed.Qinv)
	}
	return j
}

// digest is data hashed by the key's own hash.
func (k *cryptoKey) digest(data []byte) (crypto.Hash, []byte, error) {
	_, h, err := hashOf(k.hash)
	if err != nil {
		return 0, nil, err
	}
	d := h()
	d.Write(data)
	return cryptoHashes[k.hash], d.Sum(nil), nil
}

// saltFits says whether a salt of so many bytes has a place in a signature
// by this key (RFC 8017, 9.1.1). Go makes one of any length first.
func (k *cryptoKey) saltFits(salt int, h crypto.Hash) bool {
	return salt > 0 && salt <= (k.rsaPub.N.BitLen()+6)/8-h.Size()-2
}

func (k *cryptoKey) signRSA(salt int, data []byte) ([]byte, error) {
	h, d, err := k.digest(data)
	if err != nil {
		return nil, err
	}
	if k.alg == "RSA-PSS" {
		if salt == 0 { // Go takes 0 for "as long as it can be"
			return nil, unsupported("RSA-PSS without a salt")
		}
		if !k.saltFits(salt, h) {
			return nil, errOp
		}
		b, err := rsa.SignPSS(rand.Reader, k.rsaPriv, h, d, &rsa.PSSOptions{SaltLength: salt})
		if err != nil {
			return nil, errOp
		}
		return b, nil
	}
	b, err := rsa.SignPKCS1v15(rand.Reader, k.rsaPriv, h, d)
	if err != nil {
		return nil, errOp
	}
	return b, nil
}

func (k *cryptoKey) verifyRSA(salt int, data, sig []byte) (bool, error) {
	h, d, err := k.digest(data)
	if err != nil {
		return false, err
	}
	if k.alg == "RSA-PSS" {
		if salt == 0 {
			return false, unsupported("RSA-PSS without a salt")
		}
		return k.saltFits(salt, h) && rsa.VerifyPSS(k.rsaPub, h, d, sig, &rsa.PSSOptions{SaltLength: salt}) == nil, nil
	}
	return rsa.VerifyPKCS1v15(k.rsaPub, h, d, sig) == nil, nil
}

func (k *cryptoKey) oaep(op string, label, data []byte) ([]byte, error) {
	_, h, err := hashOf(k.hash)
	if err != nil {
		return nil, err
	}
	var out []byte
	switch {
	case op == "encrypt" && k.kind == "public":
		out, err = rsa.EncryptOAEP(h(), rand.Reader, k.rsaPub, data, label)
	case op == "decrypt" && k.rsaPriv != nil:
		out, err = rsa.DecryptOAEP(h(), nil, k.rsaPriv, data, label)
	default:
		return nil, errAccess
	}
	if err != nil {
		return nil, errOp
	}
	return out, nil
}

// cbc is AES-CBC with the padding Web Crypto uses (PKCS #7).
func cbc(op string, key, iv, data []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil || len(iv) != aes.BlockSize {
		return nil, errOp
	}
	if op == "encrypt" {
		n := aes.BlockSize - len(data)%aes.BlockSize
		out := append(slices.Clone(data), slices.Repeat([]byte{byte(n)}, n)...)
		cipher.NewCBCEncrypter(b, iv).CryptBlocks(out, out)
		return out, nil
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, errOp
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(b, iv).CryptBlocks(out, data)
	n := int(out[len(out)-1])
	if n < 1 || n > aes.BlockSize || !slices.Equal(out[len(out)-n:], slices.Repeat([]byte{byte(n)}, n)) {
		return nil, errOp
	}
	return out[:len(out)-n], nil
}

// ctr is AES-CTR, where only the last bits of the counter count, and begin
// again at 0.
func ctr(key, counter []byte, bits int, data []byte) ([]byte, error) {
	b, err := aes.NewCipher(key)
	if err != nil || len(counter) != aes.BlockSize || bits < 1 || bits > 128 {
		return nil, errOp
	}
	out := make([]byte, len(data))
	if bits >= 64 {
		// Go counts in all 128 bits; no message is long enough to tell,
		// unless the counted part is about to begin again.
		low := binary.BigEndian.Uint64(counter[8:])
		if bits == 128 || low <= low+uint64(len(data)/aes.BlockSize+1) {
			cipher.NewCTR(b, counter).XORKeyStream(out, data)
			return out, nil
		}
	}
	mod := new(big.Int).Lsh(big.NewInt(1), uint(bits))
	at := new(big.Int).SetBytes(counter)
	n := new(big.Int).Mod(at, mod)
	blocks := big.NewInt(int64((len(data) + aes.BlockSize - 1) / aes.BlockSize))
	if blocks.Cmp(mod) > 0 {
		return nil, errOp // the same block twice would give the message away
	}
	left := new(big.Int).Sub(mod, n) // blocks until it begins again
	first := len(data)
	if left.Cmp(blocks) < 0 {
		first = int(left.Int64()) * aes.BlockSize
	}
	cipher.NewCTR(b, counter).XORKeyStream(out[:first], data[:first])
	if first < len(data) {
		again := new(big.Int).Sub(at, n).FillBytes(make([]byte, aes.BlockSize))
		cipher.NewCTR(b, again).XORKeyStream(out[first:], data[first:])
	}
	return out, nil
}
