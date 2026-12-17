package protocol

import (
	"crypto/rand"
	"math/big"
	"regexp"
)

// NameAlphabet is Crockford-style: digits and capitals without I, L, O and U,
// so a name read aloud or typed is never ambiguous.
const NameAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var nameRe = regexp.MustCompile(`^Batiyao-([0-9A-HJKMNP-TV-Z]{4,6}|[0-9A-HJKMNP-TV-Z]{10})$`)

// NameLength is a new machine's name length (owner, 2026-12-17: 10). Names
// given before engine 0.18.0 have 4 to 6 characters and stay valid.
const NameLength = 10

// ValidName reports whether s is a Batiyao instance name: Batiyao- and 10
// letters and digits, or 4 to 6 for a machine named before engine 0.18.0.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// NewName makes a random name with n characters: NameLength, or 4 to 6
// for an engine before 0.18.0 (it can't verify a longer one).
func NewName(n int) (string, error) {
	if n != NameLength && (n < 4 || n > 6) {
		n = NameLength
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
