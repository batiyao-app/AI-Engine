package plugin

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash"
	"math/big"
	"slices"
	"strings"
)

// Web Crypto for the sandbox, by Go's own cryptography: AES-GCM, AES-CBC,
// AES-CTR, SHA-1/256/384/512, HMAC, HKDF, PBKDF2, ECDH and ECDSA on P-256
// and P-384, RSA-OAEP, RSA-PSS, RSASSA-PKCS1-v1_5 (rsa.go), Ed25519 and
// X25519. Keys stay here; the plugin holds numbers for them.

type webError struct{ name, text string }

func (e webError) Error() string { return e.text }

func unsupported(what string) error {
	return webError{"NotSupportedError", what + " is not supported here"}
}

var (
	errAccess = webError{"InvalidAccessError", "the key can't be used for this"}
	errData   = webError{"DataError", "the key's data isn't valid"}
	errOp     = webError{"OperationError", "the operation failed"}
)

type cryptoKey struct {
	kind        string // secret, public or private
	alg         string
	hash        string
	extractable bool
	usages      []string
	secret      []byte
	ecPriv      *ecdsa.PrivateKey
	ecPub       *ecdsa.PublicKey
	edPriv      ed25519.PrivateKey
	edPub       ed25519.PublicKey
	xPriv       *ecdh.PrivateKey
	xPub        *ecdh.PublicKey
	rsaPriv     *rsa.PrivateKey
	rsaPub      *rsa.PublicKey
}

type algorithm struct {
	Name       string `json:"name"`
	Hash       string `json:"hash"`
	Length     int    `json:"length"`
	Iterations int    `json:"iterations"`
	TagLength  *int   `json:"tagLength"`
	Curve      string `json:"namedCurve"`
	SaltLength int    `json:"saltLength"`

	ModulusLength int `json:"modulusLength"`
}

// curve is an elliptic curve by its Web Crypto name; size is how many bytes
// a number of it takes.
type curve struct {
	name string
	ec   elliptic.Curve
	dh   ecdh.Curve
	size int
}

var curves = []curve{{"P-256", elliptic.P256(), ecdh.P256(), 32}, {"P-384", elliptic.P384(), ecdh.P384(), 48}}

func curveNamed(name string) (curve, error) {
	for _, c := range curves {
		if c.name == name {
			return c, nil
		}
	}
	return curve{}, unsupported("the curve " + clip(name, 40))
}

func (k *cryptoKey) curve() curve {
	for _, c := range curves {
		if k.ecPub != nil && k.ecPub.Curve == c.ec {
			return c
		}
	}
	return curve{}
}

type jwk struct {
	Kty    string   `json:"kty"`
	Crv    string   `json:"crv,omitempty"`
	K      string   `json:"k,omitempty"`
	X      string   `json:"x,omitempty"`
	Y      string   `json:"y,omitempty"`
	D      string   `json:"d,omitempty"`
	N      string   `json:"n,omitempty"`
	E      string   `json:"e,omitempty"`
	P      string   `json:"p,omitempty"`
	Q      string   `json:"q,omitempty"`
	DP     string   `json:"dp,omitempty"`
	DQ     string   `json:"dq,omitempty"`
	QI     string   `json:"qi,omitempty"`
	Alg    string   `json:"alg,omitempty"`
	Ext    bool     `json:"ext"`
	KeyOps []string `json:"key_ops,omitempty"`
}

type cryptoRequest struct {
	Op          string         `json:"op"`
	Alg         algorithm      `json:"alg"`
	Key         int            `json:"key"`
	Public      int            `json:"public"`
	Format      string         `json:"format"`
	Extractable bool           `json:"extractable"`
	Usages      []string       `json:"usages"`
	JWK         *jwk           `json:"jwk"`
	Bits        *int           `json:"bits"`
	ForKey      bool           `json:"forKey"` // for deriveKey, wrapKey or unwrapKey
	Parts       []int          `json:"parts"`
	Params      map[string]int `json:"params"`
}

type keyring struct{ keys []*cryptoKey }

// Keys are kept until the plugin ends, so there are limits: what one is
// made of, and how many.
const (
	maxKeyData = 64 << 10
	maxKeys    = 10000
)

var algorithms = append([]string{"AES-GCM", "AES-CBC", "AES-CTR", "HMAC", "HKDF", "PBKDF2", "ECDSA", "ECDH", "Ed25519", "X25519"}, rsaAlgorithms...)

func isAES(alg string) bool { return strings.HasPrefix(alg, "AES-") }

func algName(s string) string {
	for _, a := range algorithms {
		if strings.EqualFold(a, s) {
			return a
		}
	}
	return s
}

func hashOf(name string) (string, func() hash.Hash, error) {
	switch strings.ToUpper(name) {
	case "SHA-1":
		return "SHA-1", sha1.New, nil
	case "SHA-256":
		return "SHA-256", sha256.New, nil
	case "SHA-384":
		return "SHA-384", sha512.New384, nil
	case "SHA-512":
		return "SHA-512", sha512.New, nil
	}
	return "", nil, unsupported("the hash " + clip(name, 40))
}

func (r *keyring) keep(k *cryptoKey) map[string]any {
	r.keys = append(r.keys, k)
	alg := map[string]any{"name": k.alg}
	switch k.alg {
	case "AES-GCM", "AES-CBC", "AES-CTR":
		alg["length"] = len(k.secret) * 8
	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		alg["modulusLength"], alg["hash"] = k.rsaPub.N.BitLen(), map[string]string{"name": k.hash}
		alg["publicExponent"] = codes(string(big.NewInt(int64(k.rsaPub.E)).Bytes()))
	case "HMAC":
		alg["length"], alg["hash"] = len(k.secret)*8, map[string]string{"name": k.hash}
	case "ECDSA", "ECDH":
		alg["namedCurve"] = k.curve().name
	}
	return map[string]any{"handle": len(r.keys), "type": k.kind, "extractable": k.extractable, "algorithm": alg, "usages": k.usages}
}

// do answers one call of crypto.subtle: a value, bytes, or both nil.
func (r *keyring) do(q cryptoRequest, buf []byte) (any, []byte, error) {
	var parts [][]byte
	for _, n := range q.Parts {
		if n < 0 || n > len(buf) {
			return nil, nil, errOp
		}
		parts, buf = append(parts, buf[:n]), buf[n:]
	}
	part := func(i int) []byte {
		if i < 0 || i >= len(parts) {
			return nil
		}
		return parts[i]
	}
	param := func(n string) []byte {
		if i, ok := q.Params[n]; ok {
			return part(i)
		}
		return nil
	}
	q.Alg.Name = algName(q.Alg.Name)
	usages := q.Usages
	if usages == nil {
		usages = []string{}
	}
	if q.Op == "generate" || q.Op == "import" {
		n := len(part(0))
		if q.JWK != nil {
			n += len(q.JWK.K) + len(q.JWK.X) + len(q.JWK.Y) + len(q.JWK.D) + len(q.JWK.N) + len(q.JWK.E) + len(q.JWK.P) + len(q.JWK.Q)
		}
		if len(r.keys) >= maxKeys || n > maxKeyData || len(usages) > 20 {
			return nil, nil, webError{"QuotaExceededError", fmt.Sprintf("a key is at most %d KB, and there are at most %d", maxKeyData>>10, maxKeys)}
		}
	}
	switch q.Op {
	case "digest":
		_, h, err := hashOf(q.Alg.Name)
		if err != nil {
			return nil, nil, err
		}
		d := h()
		d.Write(part(0))
		return nil, d.Sum(nil), nil
	case "generate":
		return r.generate(q, param("publicExponent"), usages)
	case "import":
		k, err := importKey(q, part(0), usages)
		if err != nil {
			return nil, nil, err
		}
		return r.keep(k), nil, nil
	}
	if q.Key < 1 || q.Key > len(r.keys) {
		return nil, nil, errAccess
	}
	k := r.keys[q.Key-1]
	if q.Op == "export" {
		return exportKey(k, q.Format)
	}
	if k.alg != q.Alg.Name {
		return nil, nil, errAccess
	}
	need := q.Op
	switch {
	case q.Op == "derive" && q.ForKey:
		need = "deriveKey"
	case q.Op == "derive":
		need = "deriveBits"
	case q.Op == "encrypt" && q.ForKey:
		need = "wrapKey"
	case q.Op == "decrypt" && q.ForKey:
		need = "unwrapKey"
	}
	if !slices.Contains(k.usages, need) {
		return nil, nil, errAccess
	}
	switch q.Op {
	case "sign":
		if k.rsaPriv != nil {
			b, err := k.signRSA(q.Alg.SaltLength, part(0))
			return nil, b, err
		}
		b, err := k.sign(q.Alg.Hash, part(0))
		return nil, b, err
	case "verify":
		if k.rsaPub != nil && k.kind == "public" {
			ok, err := k.verifyRSA(q.Alg.SaltLength, part(0), part(1))
			return ok, nil, err
		}
		ok, err := k.verify(q.Alg.Hash, part(0), part(1))
		return ok, nil, err
	case "encrypt", "decrypt":
		var b []byte
		var err error
		switch k.alg {
		case "AES-GCM":
			b, err = gcm(k.secret, q, param("iv"), param("additionalData"), part(0))
		case "AES-CBC":
			b, err = cbc(q.Op, k.secret, param("iv"), part(0))
		case "AES-CTR":
			b, err = ctr(k.secret, param("counter"), q.Alg.Length, part(0))
		case "RSA-OAEP":
			b, err = k.oaep(q.Op, param("label"), part(0))
		default:
			err = errAccess
		}
		if b == nil && err == nil {
			b = []byte{}
		}
		return nil, b, err
	case "derive":
		var pub *cryptoKey
		if q.Public >= 1 && q.Public <= len(r.keys) {
			pub = r.keys[q.Public-1]
		}
		b, err := k.derive(q, pub, param("salt"), param("info"))
		return nil, b, err
	}
	return nil, nil, unsupported(q.Op)
}

func (r *keyring) generate(q cryptoRequest, exponent []byte, usages []string) (any, []byte, error) {
	base := cryptoKey{alg: q.Alg.Name, extractable: q.Extractable}
	pair := func(priv, pub cryptoKey, private, public []string) (any, []byte, error) {
		priv.kind, pub.kind, pub.extractable = "private", "public", true
		priv.usages, pub.usages = only(usages, private), only(usages, public)
		return map[string]any{"privateKey": r.keep(&priv), "publicKey": r.keep(&pub)}, nil, nil
	}
	switch q.Alg.Name {
	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		name, _, err := hashOf(q.Alg.Hash)
		if err != nil {
			return nil, nil, err
		}
		p, err := generateRSA(q, exponent)
		if err != nil {
			return nil, nil, err
		}
		base.hash = name
		priv, pub := base, base
		priv.rsaPriv, priv.rsaPub, pub.rsaPub = p, &p.PublicKey, &p.PublicKey
		private, public := rsaUses(q.Alg.Name)
		return pair(priv, pub, private, public)
	case "AES-GCM", "AES-CBC", "AES-CTR", "HMAC":
		n := q.Alg.Length / 8
		if q.Alg.Name == "HMAC" {
			name, h, err := hashOf(q.Alg.Hash)
			if err != nil {
				return nil, nil, err
			}
			if base.hash = name; n == 0 {
				n = h().BlockSize()
			}
		} else if n != 16 && n != 24 && n != 32 {
			return nil, nil, errOp
		}
		if n < 1 || n > 1<<16 {
			return nil, nil, errOp
		}
		base.kind, base.usages, base.secret = "secret", usages, make([]byte, n)
		_, _ = rand.Read(base.secret)
		return r.keep(&base), nil, nil
	case "ECDSA", "ECDH":
		c, err := curveNamed(q.Alg.Curve)
		if err != nil {
			return nil, nil, err
		}
		p, err := ecdsa.GenerateKey(c.ec, rand.Reader)
		if err != nil {
			return nil, nil, errOp
		}
		priv, pub := base, base
		priv.ecPriv, priv.ecPub, pub.ecPub = p, &p.PublicKey, &p.PublicKey
		if q.Alg.Name == "ECDSA" {
			return pair(priv, pub, []string{"sign"}, []string{"verify"})
		}
		return pair(priv, pub, []string{"deriveKey", "deriveBits"}, nil)
	case "Ed25519":
		pk, sk, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, errOp
		}
		priv, pub := base, base
		priv.edPriv, priv.edPub, pub.edPub = sk, pk, pk
		return pair(priv, pub, []string{"sign"}, []string{"verify"})
	case "X25519":
		p, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, errOp
		}
		priv, pub := base, base
		priv.xPriv, priv.xPub, pub.xPub = p, p.PublicKey(), p.PublicKey()
		return pair(priv, pub, []string{"deriveKey", "deriveBits"}, nil)
	}
	return nil, nil, unsupported(clip(q.Alg.Name, 40))
}

func only(a, b []string) []string {
	out := []string{}
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func importKey(q cryptoRequest, data []byte, usages []string) (*cryptoKey, error) {
	k := &cryptoKey{alg: q.Alg.Name, extractable: q.Extractable, usages: usages}
	b64 := func(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "=")); return b }
	data = append([]byte{}, data...)
	if q.Format == "jwk" && q.JWK == nil {
		return nil, errData
	}
	switch k.alg {
	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		var err error
		if k.hash, _, err = hashOf(q.Alg.Hash); err != nil {
			return nil, err
		}
		switch q.Format {
		case "jwk":
			if k.rsaPriv, k.rsaPub, err = rsaFromJWK(q.JWK); err != nil {
				return nil, err
			}
		case "spki":
			p, _ := x509.ParsePKIXPublicKey(data)
			k.rsaPub, _ = p.(*rsa.PublicKey)
		case "pkcs8":
			p, _ := x509.ParsePKCS8PrivateKey(data)
			if k.rsaPriv, _ = p.(*rsa.PrivateKey); k.rsaPriv != nil {
				k.rsaPub = &k.rsaPriv.PublicKey
			}
		default:
			return nil, unsupported("the format " + clip(q.Format, 20))
		}
		if k.rsaPub == nil || k.rsaPub.N.BitLen() < 1024 {
			return nil, errData
		}
	case "AES-GCM", "AES-CBC", "AES-CTR", "HMAC", "HKDF", "PBKDF2":
		k.kind = "secret"
		switch {
		case q.Format == "jwk" && q.JWK.Kty == "oct":
			k.secret = b64(q.JWK.K)
		case q.Format == "raw":
			k.secret = data
		default:
			return nil, unsupported("the format " + clip(q.Format, 20))
		}
		if isAES(k.alg) && !slices.Contains([]int{16, 24, 32}, len(k.secret)) || k.alg == "HMAC" && len(k.secret) == 0 {
			return nil, errData
		}
		if k.alg == "HMAC" {
			name, _, err := hashOf(q.Alg.Hash)
			if err != nil {
				return nil, err
			}
			k.hash = name
		}
		return k, nil
	case "ECDSA", "ECDH":
		c, err := curveNamed(q.Alg.Curve)
		if err != nil {
			return nil, err
		}
		var point, d []byte
		switch q.Format {
		case "raw":
			point = data
		case "jwk":
			if q.JWK.Kty != "EC" || q.JWK.Crv != c.name {
				return nil, errData
			}
			point = append(append([]byte{4}, b64(q.JWK.X)...), b64(q.JWK.Y)...)
			d = b64(q.JWK.D)
		case "spki":
			p, _ := x509.ParsePKIXPublicKey(data)
			if k.ecPub, _ = p.(*ecdsa.PublicKey); k.ecPub == nil || k.ecPub.Curve != c.ec {
				return nil, errData
			}
		case "pkcs8":
			p, _ := x509.ParsePKCS8PrivateKey(data)
			if k.ecPriv, _ = p.(*ecdsa.PrivateKey); k.ecPriv == nil || k.ecPriv.Curve != c.ec {
				return nil, errData
			}
			k.ecPub = &k.ecPriv.PublicKey
		default:
			return nil, unsupported("the format " + clip(q.Format, 20))
		}
		if k.ecPub == nil {
			if len(point) != 1+2*c.size {
				return nil, errData
			}
			if _, err := c.dh.NewPublicKey(point); err != nil {
				return nil, errData
			}
			k.ecPub = &ecdsa.PublicKey{Curve: c.ec, X: new(big.Int).SetBytes(point[1 : 1+c.size]), Y: new(big.Int).SetBytes(point[1+c.size:])}
			if len(d) > 0 {
				p, err := c.dh.NewPrivateKey(d)
				if err != nil || !slices.Equal(p.PublicKey().Bytes(), point) {
					return nil, errData
				}
				k.ecPriv = &ecdsa.PrivateKey{PublicKey: *k.ecPub, D: new(big.Int).SetBytes(d)}
			}
		}
	case "Ed25519", "X25519":
		pub, seed := []byte(nil), []byte(nil)
		switch q.Format {
		case "raw":
			pub = data
		case "jwk":
			if q.JWK.Kty != "OKP" || q.JWK.Crv != k.alg {
				return nil, errData
			}
			pub, seed = b64(q.JWK.X), b64(q.JWK.D)
		case "spki":
			p, err := x509.ParsePKIXPublicKey(data)
			if err != nil {
				return nil, errData
			}
			switch p := p.(type) {
			case ed25519.PublicKey:
				pub = p
			case *ecdh.PublicKey:
				pub = p.Bytes()
			}
		case "pkcs8":
			p, err := x509.ParsePKCS8PrivateKey(data)
			if err != nil {
				return nil, errData
			}
			switch p := p.(type) {
			case ed25519.PrivateKey:
				seed = p.Seed()
			case *ecdh.PrivateKey:
				seed = p.Bytes()
			}
		default:
			return nil, unsupported("the format " + clip(q.Format, 20))
		}
		if len(seed) > 0 && len(seed) != 32 || len(seed) == 0 && len(pub) != 32 {
			return nil, errData
		}
		switch {
		case k.alg == "Ed25519" && len(seed) > 0:
			k.edPriv = ed25519.NewKeyFromSeed(seed)
			k.edPub = k.edPriv.Public().(ed25519.PublicKey)
		case k.alg == "Ed25519":
			k.edPub = pub
		case len(seed) > 0:
			p, err := ecdh.X25519().NewPrivateKey(seed)
			if err != nil {
				return nil, errData
			}
			k.xPriv, k.xPub = p, p.PublicKey()
		default:
			p, err := ecdh.X25519().NewPublicKey(pub)
			if err != nil {
				return nil, errData
			}
			k.xPub = p
		}
	default:
		return nil, unsupported(clip(k.alg, 40))
	}
	k.kind = "public"
	if k.ecPriv != nil || k.edPriv != nil || k.xPriv != nil || k.rsaPriv != nil {
		k.kind = "private"
	}
	return k, nil
}

func exportKey(k *cryptoKey, format string) (any, []byte, error) {
	if !k.extractable {
		return nil, nil, webError{"InvalidAccessError", "the key is not extractable"}
	}
	enc := base64.RawURLEncoding.EncodeToString
	var priv, pub any
	switch {
	case k.rsaPub != nil:
		pub = k.rsaPub
		if k.rsaPriv != nil {
			priv = k.rsaPriv
		}
	case k.ecPub != nil:
		pub = k.ecPub
		if k.ecPriv != nil {
			priv = k.ecPriv
		}
	case k.edPub != nil:
		pub = k.edPub
		if k.edPriv != nil {
			priv = k.edPriv
		}
	case k.xPub != nil:
		pub = k.xPub
		if k.xPriv != nil {
			priv = k.xPriv
		}
	}
	switch format {
	case "raw":
		switch {
		case k.kind == "private":
			return nil, nil, errAccess
		case k.rsaPub != nil:
			return nil, nil, unsupported("the format raw for RSA")
		case k.ecPub != nil:
			p, err := k.ecPub.ECDH()
			if err != nil {
				return nil, nil, errOp
			}
			return nil, p.Bytes(), nil
		case k.edPub != nil:
			return nil, k.edPub, nil
		case k.xPub != nil:
			return nil, k.xPub.Bytes(), nil
		}
		return nil, k.secret, nil
	case "spki":
		if k.kind != "public" {
			return nil, nil, errAccess
		}
		b, err := x509.MarshalPKIXPublicKey(pub)
		return nil, b, err
	case "pkcs8":
		if priv == nil {
			return nil, nil, errAccess
		}
		b, err := x509.MarshalPKCS8PrivateKey(priv)
		return nil, b, err
	case "jwk":
		j := jwk{Ext: true, KeyOps: k.usages}
		switch {
		case k.rsaPub != nil:
			j = rsaToJWK(k)
		case k.ecPub != nil:
			c := k.curve()
			j.Kty, j.Crv = "EC", c.name
			j.X, j.Y = enc(k.ecPub.X.FillBytes(make([]byte, c.size))), enc(k.ecPub.Y.FillBytes(make([]byte, c.size)))
			if k.ecPriv != nil {
				j.D = enc(k.ecPriv.D.FillBytes(make([]byte, c.size)))
			}
		case k.edPub != nil:
			j.Kty, j.Crv, j.X = "OKP", "Ed25519", enc(k.edPub)
			if k.edPriv != nil {
				j.D = enc(k.edPriv.Seed())
			}
		case k.xPub != nil:
			j.Kty, j.Crv, j.X = "OKP", "X25519", enc(k.xPub.Bytes())
			if k.xPriv != nil {
				j.D = enc(k.xPriv.Bytes())
			}
		default:
			j.Kty, j.K = "oct", enc(k.secret)
			switch k.alg {
			case "AES-GCM", "AES-CBC", "AES-CTR":
				j.Alg = fmt.Sprintf("A%d%s", len(k.secret)*8, strings.TrimPrefix(k.alg, "AES-"))
			case "HMAC":
				j.Alg = "HS" + strings.TrimPrefix(k.hash, "SHA-")
			}
		}
		return j, nil, nil
	}
	return nil, nil, unsupported("the format " + clip(format, 20))
}

func (k *cryptoKey) sign(hashName string, data []byte) ([]byte, error) {
	switch {
	case k.alg == "HMAC":
		_, h, err := hashOf(k.hash)
		if err != nil {
			return nil, err
		}
		m := hmac.New(h, k.secret)
		m.Write(data)
		return m.Sum(nil), nil
	case k.alg == "ECDSA" && k.ecPriv != nil:
		_, h, err := hashOf(hashName)
		if err != nil {
			return nil, err
		}
		d := h()
		d.Write(data)
		r, s, err := ecdsa.Sign(rand.Reader, k.ecPriv, d.Sum(nil))
		if err != nil {
			return nil, errOp
		}
		n := k.curve().size
		return append(r.FillBytes(make([]byte, n)), s.FillBytes(make([]byte, n))...), nil
	case k.alg == "Ed25519" && k.edPriv != nil:
		return ed25519.Sign(k.edPriv, data), nil
	}
	return nil, errAccess
}

func (k *cryptoKey) verify(hashName string, data, sig []byte) (bool, error) {
	switch {
	case k.alg == "HMAC":
		want, err := k.sign("", data)
		return err == nil && hmac.Equal(want, sig), err
	case k.alg == "ECDSA" && k.kind == "public":
		_, h, err := hashOf(hashName)
		if err != nil {
			return false, err
		}
		d := h()
		d.Write(data)
		n := k.curve().size
		return len(sig) == 2*n && ecdsa.Verify(k.ecPub, d.Sum(nil), new(big.Int).SetBytes(sig[:n]), new(big.Int).SetBytes(sig[n:])), nil
	case k.alg == "Ed25519" && k.kind == "public":
		return ed25519.Verify(k.edPub, data, sig), nil
	}
	return false, errAccess
}

func gcm(key []byte, q cryptoRequest, iv, extra, data []byte) ([]byte, error) {
	tag := 16
	if q.Alg.TagLength != nil {
		tag = *q.Alg.TagLength / 8
	}
	if len(iv) == 0 || tag < 12 || tag > 16 {
		return nil, errOp
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, errOp
	}
	var g cipher.AEAD
	switch {
	case len(iv) == 12:
		g, err = cipher.NewGCMWithTagSize(b, tag)
	case tag == 16:
		g, err = cipher.NewGCMWithNonceSize(b, len(iv))
	default:
		return nil, unsupported("this iv and tag length together")
	}
	if err != nil {
		return nil, errOp
	}
	if q.Op == "encrypt" {
		return g.Seal(nil, iv, data, extra), nil
	}
	out, err := g.Open(nil, iv, data, extra)
	if err != nil {
		return nil, errOp
	}
	return out, nil
}

func (k *cryptoKey) derive(q cryptoRequest, pub *cryptoKey, salt, info []byte) ([]byte, error) {
	bits := -1
	if q.Bits != nil {
		bits = *q.Bits
	}
	var out []byte
	switch k.alg {
	case "ECDH", "X25519":
		if pub == nil || pub.alg != k.alg || pub.kind != "public" {
			return nil, errAccess
		}
		priv, other := k.xPriv, pub.xPub
		var err error
		if k.alg == "ECDH" {
			if k.ecPriv == nil {
				return nil, errAccess
			}
			if priv, err = k.ecPriv.ECDH(); err == nil {
				other, err = pub.ecPub.ECDH()
			}
		}
		if err != nil || priv == nil {
			return nil, errAccess
		}
		if out, err = priv.ECDH(other); err != nil {
			return nil, errOp
		}
	case "HKDF", "PBKDF2":
		if q.ForKey && bits < 0 {
			return nil, errOp
		}
		_, h, err := hashOf(q.Alg.Hash)
		if err != nil {
			return nil, err
		}
		if bits <= 0 || bits%8 != 0 || bits > 1<<20 {
			return nil, errOp
		}
		if k.alg == "HKDF" {
			out, err = hkdf.Key(h, k.secret, salt, string(info), bits/8)
		} else {
			if q.Alg.Iterations < 1 || q.Alg.Iterations > 10_000_000 {
				return nil, errOp
			}
			out, err = pbkdf2.Key(h, string(k.secret), salt, q.Alg.Iterations, bits/8)
		}
		if err != nil {
			return nil, errOp
		}
	default:
		return nil, errAccess
	}
	if bits < 0 {
		return out, nil
	}
	if bits%8 != 0 || bits/8 > len(out) {
		return nil, errOp
	}
	return out[:bits/8], nil
}

func decodeInto[T any](b []byte) (T, error) {
	var v T
	err := json.Unmarshal(b, &v)
	return v, err
}
