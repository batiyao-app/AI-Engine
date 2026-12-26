// Package plugin runs Batiyao AI plugins (https://developer.batiyao.com/ai-plugins)
// on this machine as stdio MCP servers, so the tools they tag with a Batiyao
// capability are enrolled and called like any MCP server's. A plugin's
// JavaScript runs in a sandbox of its own (vm.go) in a process of its own,
// started fresh for every request. It has no files, no programs and no
// network: all it can do is send messages to this package, which reaches
// only the hosts its manifest lists (net.go).
package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

const maxHosts = 5

// ManifestFile is the manifest's name in a plugin's repository.
const ManifestFile = "batiyao-plugin.json"

// Setting is one of a plugin's user_config entries.
type Setting struct {
	Key         string          `json:"key"`
	Type        string          `json:"type"` // string, number or boolean
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Sensitive   bool            `json:"sensitive"`
	Required    bool            `json:"required"`
	Default     json.RawMessage `json:"default,omitempty"`
	SentTo      []string        `json:"sent_to,omitempty"`
}

// Host is one address a plugin may reach, and why.
type Host struct {
	Origin  string `json:"origin"`
	Purpose string `json:"purpose,omitempty"`
}

// Manifest is a plugin's checked batiyao-plugin.json.
type Manifest struct {
	Spec          string
	Name          string
	DisplayName   string
	Version       string
	Description   string
	Author        string
	AuthorURL     string
	Repository    string
	License       string
	PrivacyPolicy string
	AgeRating     string
	Icon          string
	EntryPoint    string
	Files         []string
	Settings      []Setting
	Hosts         []Host
	Storage       bool
	SignIns       []SignIn
	Tools         []Tool
}

// v says whether the manifest is of this plugin spec or a later one.
func (m *Manifest) v(spec string) bool { return m.Spec >= spec }

func (m *Manifest) allows(origin string) bool {
	return slices.ContainsFunc(m.Hosts, func(h Host) bool { return h.Origin == origin })
}

// Missing is what this plugin needs that this engine can't do yet, each
// with words for the person. Such a plugin is refused: it never half works.
func (m *Manifest) Missing() []Feature { return []Feature{} }

// Feature is something a plugin needs that this engine doesn't have.
type Feature struct {
	Feature string `json:"feature"`
	Text    string `json:"text"`
}

var (
	specs       = []string{"1.0", "1.1", "1.2", "1.3"}
	specLike    = regexp.MustCompile(`^\d+\.\d+$`)
	nameRe      = regexp.MustCompile(`^[a-z0-9-]{3,40}$`)
	semverRe    = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	settingRe   = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)
	pathRe      = regexp.MustCompile(`^[A-Za-z0-9_@+.\-/ ]{1,200}$`)
	hostRe      = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9-]{2,63}$`)
	fileTypes   = []string{".js", ".mjs", ".wasm", ".json", ".txt", ".md", ".png"}
	ageRatings  = []string{"4+", "9+", "13+", "18+"}
	localEnding = []string{".local", ".localhost", ".internal", ".lan", ".home.arpa", ".onion", ".test", ".invalid"}
)

// Origin is s as the address a plugin may list: https://host or, when live,
// wss://host, with a port if it isn't 443; on the public internet, with no
// path. "" when it isn't one.
func Origin(s string, live bool) string {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Opaque != "" {
		return ""
	}
	if u.Scheme != "https" && !(live && u.Scheme == "wss") {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if _, err := netip.ParseAddr(h); err == nil || !plainHost(u.Host) || !hostRe.MatchString(h) {
		return ""
	}
	for _, e := range localEnding {
		if strings.HasSuffix(h, e) {
			return ""
		}
	}
	if p := u.Port(); p != "" && p != "443" {
		h += ":" + p
	}
	return u.Scheme + "://" + h
}

// plainHost says whether a host is ASCII as written. Others are refused, not
// lowercased: some of their letters become plain ones here and another name
// where the connection is made.
func plainHost(h string) bool {
	return !strings.ContainsFunc(h, func(r rune) bool { return r <= ' ' || r >= 0x7f })
}

func batiyaos(origin string) bool {
	u, _ := url.Parse(origin)
	h := u.Hostname()
	return h == "batiyao.com" || strings.HasSuffix(h, ".batiyao.com")
}

func safePath(p string) bool {
	return pathRe.MatchString(p) && !strings.HasPrefix(p, "/") && path.Clean(p) == p && p != "." && p != ".." && !strings.HasPrefix(p, "../")
}

// Clean takes out of a plugin's words what could disguise them where they
// are shown: terminal codes, and marks that turn text around.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r), r == 0x061c, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}

// line is Clean text on one line, or "" when nothing of it can be seen.
func line(s string) string {
	s = strings.Join(strings.Fields(Clean(s)), " ")
	if !strings.ContainsFunc(s, visible) {
		return ""
	}
	return s
}

// visible says whether a character leaves a mark of its own.
func visible(r rune) bool {
	switch r {
	case 0x115f, 0x1160, 0x2800, 0x3164, 0xffa0: // letters by name, blank
		return false
	}
	return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S)
}

// ParseManifest checks a batiyao-plugin.json by the plugin page's rules.
// repo is the GitHub repository it sits in ("owner/name"), or "" for a
// developer's own folder.
func ParseManifest(raw []byte, repo string) (*Manifest, error) {
	broken := func(f string, a ...any) error {
		return fmt.Errorf("this plugin's "+ManifestFile+" breaks a rule: "+f, a...)
	}
	var j struct {
		Spec          any                        `json:"batiyao_plugin"`
		Name          string                     `json:"name"`
		DisplayName   string                     `json:"display_name"`
		Version       string                     `json:"version"`
		Description   string                     `json:"description"`
		Author        json.RawMessage            `json:"author"`
		Repository    string                     `json:"repository"`
		License       string                     `json:"license"`
		PrivacyPolicy string                     `json:"privacy_policy"`
		AgeRating     string                     `json:"age_rating"`
		Icon          string                     `json:"icon"`
		EntryPoint    string                     `json:"entry_point"`
		Files         []string                   `json:"files"`
		Tools         []json.RawMessage          `json:"tools"`
		UserConfig    json.RawMessage            `json:"user_config"`
		AllowedHosts  []string                   `json:"allowed_hosts"`
		HostPurposes  map[string]json.RawMessage `json:"host_purposes"`
		Storage       bool                       `json:"storage"`
		SignIn        json.RawMessage            `json:"sign_in"`
		Capabilities  []any                      `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, broken("%v", err)
	}
	m := &Manifest{Name: strings.TrimSpace(j.Name), DisplayName: line(j.DisplayName), Version: strings.TrimSpace(j.Version),
		Description: line(j.Description), Repository: j.Repository, License: clip(line(j.License), 100), PrivacyPolicy: line(j.PrivacyPolicy),
		AgeRating: j.AgeRating, Icon: j.Icon, EntryPoint: j.EntryPoint, Settings: []Setting{}, Hosts: []Host{}}
	m.Spec, _ = j.Spec.(string)
	if !slices.Contains(specs, m.Spec) {
		if specLike.MatchString(m.Spec) {
			return nil, fmt.Errorf("this plugin needs a newer engine (it is made for plugin spec %s): update the engine, then add it again", m.Spec)
		}
		return nil, broken(`batiyao_plugin must be "1.0", "1.1", "1.2" or "1.3"`)
	}
	switch {
	case !nameRe.MatchString(m.Name):
		return nil, broken("name is 3 to 40 lowercase letters, digits and -")
	case m.DisplayName == "" || length(j.DisplayName) > 40:
		return nil, broken("display_name is 1 to 40 characters")
	case m.Description == "" || length(j.Description) > 300:
		return nil, broken("description is 1 to 300 characters")
	case !semverRe.MatchString(m.Version):
		return nil, broken("version must be a semantic version, like 1.2.0")
	case !slices.Contains(ageRatings, m.AgeRating):
		return nil, broken("age_rating is 4+, 9+, 13+ or 18+")
	case len(j.Capabilities) > 0:
		return nil, broken("capabilities must be []")
	}
	var a struct{ Name, URL string }
	if json.Unmarshal(j.Author, &a) != nil {
		_ = json.Unmarshal(j.Author, &a.Name)
	}
	if m.Author = clip(line(a.Name), 100); m.Author == "" {
		return nil, broken("author is missing")
	}
	m.AuthorURL = webPage(a.URL)
	if m.PrivacyPolicy = webPage(m.PrivacyPolicy); m.PrivacyPolicy == "" {
		return nil, broken("privacy_policy must be an https address")
	}
	if repo != "" {
		p, err := ParseAddress(m.Repository)
		if err != nil || !strings.EqualFold(p.Repo(), repo) {
			return nil, broken("repository must be the repository it is in (github.com/%s)", repo)
		}
	}
	if len(j.Files) == 0 {
		return nil, broken("files is missing")
	}
	for _, f := range j.Files {
		if !safePath(f) {
			return nil, broken("files lists %q, which is not a path in the repository", f)
		}
		if !slices.Contains(fileTypes, strings.ToLower(path.Ext(f))) {
			return nil, broken("files lists %q: a plugin's files are %s", f, strings.Join(fileTypes, ", "))
		}
		if !slices.Contains(m.Files, f) {
			m.Files = append(m.Files, f)
		}
	}
	if !slices.Contains(m.Files, m.EntryPoint) {
		return nil, broken("entry_point must be listed in files")
	}
	if x := strings.ToLower(path.Ext(m.EntryPoint)); x != ".js" && x != ".mjs" {
		return nil, broken("entry_point must be a JavaScript file")
	}
	if !safePath(m.Icon) {
		return nil, broken("icon must be a path in the repository")
	}
	if j.Tools == nil {
		return nil, broken("tools is missing")
	}

	live := m.v("1.1")
	if len(j.AllowedHosts) > maxHosts {
		return nil, broken("allowed_hosts lists at most %d addresses", maxHosts)
	}
	for _, h := range j.AllowedHosts {
		o := Origin(h, live)
		if o == "" {
			return nil, broken("allowed_hosts lists %q: each is an https:// (or, from spec 1.1, wss://) address on the public internet, with no path", h)
		}
		if batiyaos(o) {
			return nil, broken("allowed_hosts can't list Batiyao's own addresses")
		}
		if !m.allows(o) {
			m.Hosts = append(m.Hosts, Host{Origin: o})
		}
	}
	for k, v := range j.HostPurposes {
		o := Origin(k, live)
		i := slices.IndexFunc(m.Hosts, func(h Host) bool { return h.Origin == o })
		var why string
		_ = json.Unmarshal(v, &why)
		long := length(why) > 100
		why = line(why)
		switch {
		case i < 0 && live:
			return nil, broken("host_purposes names %q, which isn't in allowed_hosts", k)
		case i < 0:
		case why == "" || long:
			if live {
				return nil, broken("host_purposes for %s is one sentence of at most 100 characters", o)
			}
		default:
			m.Hosts[i].Purpose = why
		}
	}
	if live {
		for _, h := range m.Hosts {
			if h.Purpose == "" {
				return nil, broken("host_purposes needs a sentence for %s: why it reaches it", h.Origin)
			}
		}
	}

	var conf map[string]struct {
		Type        string          `json:"type"`
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Sensitive   bool            `json:"sensitive"`
		Required    bool            `json:"required"`
		Default     json.RawMessage `json:"default"`
		SentTo      []string        `json:"sent_to"`
	}
	if len(j.UserConfig) > 0 {
		if err := json.Unmarshal(j.UserConfig, &conf); err != nil {
			return nil, broken("user_config: %v", err)
		}
	}
	for _, key := range keysInOrder(j.UserConfig) {
		c := conf[key]
		s := Setting{Key: key, Type: c.Type, Title: clip(line(c.Title), 100), Description: clip(line(c.Description), 500), Sensitive: c.Sensitive, Required: c.Required, Default: c.Default}
		switch {
		case !settingRe.MatchString(key):
			return nil, broken("the setting %s needs a name of letters, digits and _", key)
		case !slices.Contains([]string{"string", "number", "boolean"}, s.Type):
			return nil, broken("the setting %s is a string, number or boolean", key)
		case s.Title == "":
			return nil, broken("the setting %s needs a title", key)
		case live && s.Sensitive && len(c.SentTo) == 0:
			return nil, broken("the sensitive setting %s needs sent_to: the allowed_hosts it goes to", key)
		}
		for _, t := range c.SentTo {
			o := Origin(t, true)
			if o == "" || !m.allows(o) {
				if live {
					return nil, broken("the setting %s is sent_to %q, which isn't in allowed_hosts", key, t)
				}
				continue
			}
			s.SentTo = append(s.SentTo, o)
		}
		if len(s.Default) > 0 {
			if _, err := s.Check(s.Default); err != nil {
				return nil, broken("the setting %s has a default that isn't a %s", key, s.Type)
			}
		}
		if s.Sensitive && len(s.SentTo) == 0 {
			// Spec 1.0 needn't say: then it can go to all of them.
			for _, h := range m.Hosts {
				s.SentTo = append(s.SentTo, h.Origin)
			}
		}
		m.Settings = append(m.Settings, s)
	}

	if err := m.readSignIns(j.SignIn); err != nil {
		return nil, broken("%w", err)
	}
	m.Storage = live && j.Storage
	if err := m.readTools(j.Tools); err != nil {
		return nil, broken("%w", err)
	}
	return m, nil
}

// Check says whether v is a value for this setting, and gives it without
// spaces around it. A null or empty value is "not set": nil.
func (s Setting) Check(v json.RawMessage) (json.RawMessage, error) {
	v = bytes.TrimSpace(v)
	if len(v) == 0 || string(v) == "null" {
		return nil, nil
	}
	var err error
	switch s.Type {
	case "string":
		var t string
		if err = json.Unmarshal(v, &t); err == nil {
			if t = strings.TrimSpace(t); t == "" {
				return nil, nil
			}
			v, _ = json.Marshal(t)
		}
	case "number":
		var n float64
		err = json.Unmarshal(v, &n)
	case "boolean":
		var b bool
		err = json.Unmarshal(v, &b)
	}
	if err != nil {
		return nil, fmt.Errorf("%s must be a %s", s.Title, s.Type)
	}
	return v, nil
}

// webPage is an https address as it can be shown and opened, or "".
func webPage(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.User != nil || !plainHost(u.Host) || !hostRe.MatchString(strings.ToLower(u.Hostname())) || len(s) > 2000 {
		return ""
	}
	return u.String() // its path escaped
}

// keysInOrder is a JSON object's keys as they are written.
func keysInOrder(raw json.RawMessage) []string {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return keys
		}
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return keys
		}
		if s, ok := k.(string); ok && !slices.Contains(keys, s) {
			keys = append(keys, s)
		}
	}
	return keys
}

// length counts characters as the plugin page has it, and so as phones do:
// as JavaScript's length counts them, an emoji mostly as two, with the
// spaces around the words.
func length(s string) (n int) {
	for _, r := range s {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}
