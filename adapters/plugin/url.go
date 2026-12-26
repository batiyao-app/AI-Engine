package plugin

import (
	"net/netip"
	"strconv"
	"strings"
)

// urlParts is what the URL class in the sandbox shows, and the address its
// requests give. The engine decides nothing by it: net.go reads it again.
type urlParts struct {
	Href     string  `json:"href"`
	Origin   string  `json:"origin"`
	Protocol string  `json:"protocol"`
	Username string  `json:"username"`
	Password string  `json:"password"`
	Host     *string `json:"host"`
	Hostname string  `json:"hostname"`
	Port     string  `json:"port"`
	Pathname string  `json:"pathname"`
	Search   string  `json:"search"`
	Hash     string  `json:"hash"`
}

var specialPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443", "ftp": "21", "file": ""}

type parsedURL struct {
	scheme, user, pass, host, port string
	hasHost, opaque                bool
	path                           []string // or one opaque string
	query, frag                    *string
}

func (u *parsedURL) special() bool { _, ok := specialPorts[u.scheme]; return ok }

// parseURL reads an address the way browsers do (the WHATWG URL standard,
// without international domain names), or nil when it isn't one.
func parseURL(in string, base *parsedURL) *parsedURL {
	in = strings.TrimFunc(in, func(r rune) bool { return r <= ' ' })
	in = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(in)
	in, frag, hasFrag := strings.Cut(in, "#")
	u := &parsedURL{}
	rest := in
	if i := strings.IndexByte(in, ':'); i > 0 && isScheme(in[:i]) {
		u.scheme, rest = strings.ToLower(in[:i]), in[i+1:]
		slashes := strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`)
		if u.special() && !slashes && base != nil && base.scheme == u.scheme {
			rest = in[i+1:] // "https:x" is relative to an https base
		} else {
			base = nil
		}
	} else if base == nil {
		return nil
	}
	if hasFrag {
		f := escape(frag, " \"<>`")
		u.frag = &f
	}
	rest, query, hasQuery := strings.Cut(rest, "?")
	if base != nil {
		u.scheme = base.scheme
	}
	if hasQuery {
		set := " \"#<>"
		if u.special() {
			set += "'"
		}
		q := escape(query, set)
		u.query = &q
	}
	if u.special() {
		rest = strings.ReplaceAll(rest, `\`, "/")
	}
	if base != nil && base.opaque {
		if rest != "" || hasQuery {
			return nil
		}
		c := *base
		c.frag = u.frag
		return &c
	}
	switch {
	case strings.HasPrefix(rest, "//") || base == nil && u.special() && u.scheme != "file":
		rest = strings.TrimPrefix(rest, "//")
		if u.special() && u.scheme != "file" {
			rest = strings.TrimLeft(rest, "/")
		}
		auth, path := rest, ""
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			auth, path = rest[:i], rest[i:]
		}
		if !u.authority(auth) {
			return nil
		}
		u.segments(path, nil)
	case base == nil && !strings.HasPrefix(rest, "/") && !u.special():
		u.opaque = true
		u.path = []string{escape(rest, "")}
	case base == nil:
		u.hasHost = u.scheme == "file"
		u.segments(rest, nil)
	default:
		u.user, u.pass, u.host, u.port, u.hasHost = base.user, base.pass, base.host, base.port, base.hasHost
		switch {
		case rest == "":
			u.path = base.path
			if !hasQuery {
				u.query = base.query
			}
		case strings.HasPrefix(rest, "/"):
			u.segments(rest, nil)
		default:
			var dir []string
			if n := len(base.path); n > 0 {
				dir = base.path[:n-1]
			}
			u.segments("/"+rest, dir)
		}
	}
	return u
}

func isScheme(s string) bool {
	for i, c := range []byte(s) {
		letter := c|0x20 >= 'a' && c|0x20 <= 'z'
		if !letter && (i == 0 || !(c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.')) {
			return false
		}
	}
	return true
}

const pathSet = " \"#<>?^`{}"
const userSet = pathSet + "/:;=@[\\]|"

func (u *parsedURL) authority(a string) bool {
	if i := strings.LastIndexByte(a, '@'); i >= 0 {
		user, pass, _ := strings.Cut(a[:i], ":")
		u.user, u.pass, a = escape(user, userSet), escape(pass, userSet), a[i+1:]
	}
	host, port := a, ""
	if i := strings.LastIndexByte(a, ':'); i >= 0 && !strings.HasSuffix(a, "]") {
		host, port = a[:i], a[i+1:]
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || port[0] == '+' {
			return false
		}
		if u.port = strconv.FormatUint(n, 10); u.port == specialPorts[u.scheme] {
			u.port = ""
		}
	}
	u.hasHost = true
	if strings.HasPrefix(host, "[") {
		ip, err := netip.ParseAddr(strings.TrimSuffix(host[1:], "]"))
		if err != nil || !ip.Is6() || ip.Zone() != "" || !strings.HasSuffix(host, "]") {
			return false
		}
		u.host = "[" + ip.String() + "]"
		return true
	}
	if !u.special() {
		if strings.ContainsAny(host, " <>^|%") {
			return false
		}
		u.host = escape(host, "")
		return true
	}
	// Only plain letters are made small: others would become plain ones here
	// and another name elsewhere.
	small := unescape(host)
	for i, c := range small {
		if c >= 'A' && c <= 'Z' {
			small[i] = c | 0x20
		}
	}
	host = string(small)
	if host == "" {
		return u.scheme == "file"
	}
	for _, c := range []byte(host) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte("#%/:<>?@[\\]^|", c) >= 0 {
			return false
		}
	}
	u.host = host
	last := host[strings.LastIndexByte(strings.TrimSuffix(host, "."), '.')+1:]
	if last != "" && strings.Trim(last, "0123456789.") == "" {
		ip, err := netip.ParseAddr(strings.TrimSuffix(host, "."))
		if err != nil {
			return false
		}
		u.host = ip.String()
	}
	return true
}

func (u *parsedURL) segments(p string, dir []string) {
	out := append([]string{}, dir...)
	if p == "" {
		if u.special() {
			out = append(out, "")
		}
		u.path = out
		return
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range parts {
		end := i == len(parts)-1
		switch strings.ReplaceAll(strings.ToLower(s), "%2e", ".") {
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if end {
				out = append(out, "")
			}
		case ".":
			if end {
				out = append(out, "")
			}
		default:
			out = append(out, escape(s, pathSet))
		}
	}
	u.path = out
}

// escape percent-encodes control characters, everything outside ASCII, and
// the characters in set.
func escape(s, set string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < ' ' || c > '~' || strings.IndexByte(set, c) >= 0 {
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func unescape(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out = append(out, byte(n))
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return out
}

func (u *parsedURL) parts() *urlParts {
	p := &urlParts{Protocol: u.scheme + ":", Username: u.user, Password: u.pass, Hostname: u.host, Port: u.port, Origin: "null"}
	if u.opaque {
		p.Pathname = u.path[0]
	} else if len(u.path) > 0 {
		p.Pathname = "/" + strings.Join(u.path, "/")
	}
	p.Href = p.Protocol
	if u.hasHost {
		h := u.host
		if u.port != "" {
			h += ":" + u.port
		}
		p.Host = &h
		p.Href += "//"
		if u.user != "" || u.pass != "" {
			p.Href += u.user
			if u.pass != "" {
				p.Href += ":" + u.pass
			}
			p.Href += "@"
		}
		p.Href += h
		if u.special() && u.scheme != "file" {
			p.Origin = u.scheme + "://" + h
		}
	}
	p.Href += p.Pathname
	if u.query != nil {
		p.Href += "?" + *u.query
		if *u.query != "" {
			p.Search = "?" + *u.query
		}
	}
	if u.frag != nil {
		p.Href += "#" + *u.frag
		if *u.frag != "" {
			p.Hash = "#" + *u.frag
		}
	}
	return p
}

// readURL answers new URL(ref, base).
func readURL(ref string, base *string) *urlParts {
	var b *parsedURL
	if base != nil {
		if b = parseURL(*base, nil); b == nil {
			return nil
		}
	}
	u := parseURL(ref, b)
	if u == nil {
		return nil
	}
	return u.parts()
}
