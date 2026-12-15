package protocol

import (
	"crypto/rand"
	"math/big"
	"regexp"
)

// NameAlphabet is Crockford-style: digits and capitals without I, L, O and U,
// so a name read aloud or typed is never ambiguous.
const NameAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var nameRe = regexp.MustCompile(`^Batiyao-[0-9A-HJKMNP-TV-Z]{4,6}$`)

// ValidName reports whether s is a Batiyao instance name (owner, 2026-12-15:
// Batiyao- and 4 to 6 letters and digits).
func ValidName(s string) bool { return nameRe.MatchString(s) }

// NewName makes a random name with n characters (4 to 6).
func NewName(n int) (string, error) {
	if n < 4 || n > 6 {
		n = 5
	}
	b := make([]byte, n)
	max := big.NewInt(int64(len(NameAlphabet)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b[i] = NameAlphabet[v.Int64()]
	}
	return "Batiyao-" + string(b), nil
}
