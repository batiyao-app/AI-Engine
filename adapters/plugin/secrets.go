package plugin

import (
	"bytes"
	"encoding/json"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// What may go only to some sites, and is never shown: the person's sensitive
// settings, which the plugin's code knows, and the tokens of their sign-ins,
// which it never does. A site can give either back in any spelling: as
// addresses, forms, JSON and HTML write it. They are found in all of them.

// secret is one of them, and where it may go.
type secret struct {
	key    string // the setting's, or the sign-in's id
	token  bool   // it is a sign-in's
	value  string
	sentTo []string
}

// words are what it is called.
func (s secret) words() string {
	if s.token {
		return "sign-in " + strconv.Quote(s.key)
	}
	return "the setting " + strconv.Quote(s.key)
}

// out refuses to send it to a site, when that isn't one of its own.
func (s secret) out(origin string) error {
	if slices.Contains(s.sentTo, origin) {
		return nil
	}
	return refusef("%s may not be sent to %s", s.words(), bare(origin))
}

func newSecret(s Setting, v json.RawMessage) (secret, bool) {
	text := strings.TrimSpace(string(v))
	_ = json.Unmarshal(v, &text)
	if !s.Sensitive || text == "" || s.Type == "boolean" {
		return secret{}, false
	}
	return secret{key: s.Key, value: text, sentTo: s.SentTo}, true
}

// in says whether b holds it, in any spelling.
func (s secret) in(b []byte) bool {
	from, _ := s.find(b, 0, false)
	return from >= 0
}

// plainly says whether b holds it as it is.
func (s secret) plainly(b []byte) bool { return bytes.Contains(b, []byte(s.value)) }

// find is where b holds it, looking from i on, or -1. With fold, small and
// capital letters are the same.
func (s secret) find(b []byte, i int, fold bool) (from, to int) {
	if s.value == "" {
		return -1, 0
	}
	var starts [256]bool
	for _, c := range []byte{s.value[0], '%', '\\', '&'} {
		starts[c] = true
	}
	starts['+'] = starts['+'] || s.value[0] == ' '
	if c := s.value[0] | 0x20; fold && c >= 'a' && c <= 'z' {
		starts[c], starts[c-0x20] = true, true
	}
	for ; i < len(b); i++ {
		if starts[b[i]] {
			if n := spelled(b[i:], s.value, fold); n > 0 {
				return i, i + n
			}
		}
	}
	return -1, 0
}

// spelled is how many bytes from the start of b spell s, or -1.
func spelled(b []byte, s string, fold bool) int {
	at := 0
	for s != "" {
		if at >= len(b) {
			return -1
		}
		var ways [4]spelling
		for _, e := range escapes(b[at:], ways[:0]) {
			if n := len(e.is); n <= len(s) && (s[:n] == e.is || fold && strings.EqualFold(s[:n], e.is)) {
				if rest := spelled(b[at+e.n:], s[n:], fold); rest >= 0 {
					return at + e.n + rest
				}
			}
		}
		if b[at] != s[0] && !(fold && strings.EqualFold(string(b[at:at+1]), s[:1])) {
			return -1
		}
		at, s = at+1, s[1:]
	}
	return at
}

// spelling is a way to read n bytes that stand for others.
type spelling struct {
	is string
	n  int
}

// escapes adds to out the ways to read what b begins with, other than as it
// is.
func escapes(b []byte, out []spelling) []spelling {
	hex := func(at, n int) (rune, bool) {
		if at+n > len(b) {
			return 0, false
		}
		x, err := strconv.ParseUint(string(b[at:at+n]), 16, 32)
		return rune(x), err == nil
	}
	switch b[0] {
	case '+': // a space, in a form
		return append(out, spelling{" ", 1})
	case '%': // %2F, or once more, %252F
		for at := 1; len(out) < cap(out); at += 2 {
			x, ok := hex(at, 2)
			if !ok {
				break
			}
			out = append(out, spelling{string([]byte{byte(x)}), at + 2})
			if x == '+' { // a form's space, escaped again
				out = append(out, spelling{" ", at + 2})
			}
			if x != '%' {
				break
			}
		}
	case '\\': // JSON, or JSON inside it
		n := 1
		for n < len(b) && n < 8 && b[n] == '\\' {
			n++
		}
		if n > 1 {
			out = append(out, spelling{"\\", 2})
		}
		if n == len(b) {
			return out
		}
		switch c := b[n]; c {
		case '/', '"', '\'':
			out = append(out, spelling{string(rune(c)), n + 1})
		case 'n', 'r', 't', 'b', 'f':
			out = append(out, spelling{map[byte]string{'n': "\n", 'r': "\r", 't': "\t", 'b': "\b", 'f': "\f"}[c], n + 1})
		case 'x':
			if x, ok := hex(n+1, 2); ok {
				out = append(out, spelling{string(x), n + 3})
			}
		case 'u':
			x, ok := hex(n+1, 4)
			if !ok {
				break
			}
			if utf16.IsSurrogate(x) {
				// The other half, after as many backslashes and a u.
				if low, ok := hex(2*n+6, 4); ok && b[2*n+5] == 'u' {
					if x = utf16.DecodeRune(x, low); x != utf8.RuneError {
						out = append(out, spelling{string(x), 2*n + 10})
					}
				}
				break
			}
			out = append(out, spelling{string(x), n + 5})
		}
	case '&': // HTML
		if i := bytes.IndexByte(b[:min(len(b), 12)], ';'); i > 0 {
			if was := string(b[:i+1]); html.UnescapeString(was) != was {
				out = append(out, spelling{html.UnescapeString(was), i + 1})
			}
		}
	}
	return out
}

// hide puts something else wherever b holds one of these.
func hide(all []secret, b []byte, fold bool, by func(secret) string) []byte {
	// The longest first: one may be the start of another.
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(x, y secret) int { return len(y.value) - len(x.value) })
	for _, s := range all {
		var out []byte
		done := 0
		for {
			from, to := s.find(b, done, fold)
			if from < 0 {
				break
			}
			out = append(append(out, b[done:from]...), by(s)...)
			done = to
		}
		if done > 0 {
			b = append(out, b[done:]...)
		}
	}
	return b
}

// hidden is words to show or log without any of these.
func hidden(all []secret, s string) string {
	return string(hide(all, []byte(s), true, func(x secret) string { return "[" + x.key + "]" }))
}
