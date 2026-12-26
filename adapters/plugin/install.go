package plugin

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Where plugins are kept, in the engine's home, for its owner only:
//
//	plugins/<name>/storage, cookies   the plugin's own (store.go)
//	plugins/<name>/v-<commit>-<n>/    one version: its files, record.json,
//	                                  and settings.json, what the person typed in
//
// The engine's config names the version a server runs, so a new version is
// tried beside the one in use and takes its place in one step; one that
// fails goes away with everything of its own.

// ServerPrefix begins the name of every plugin's server.
const ServerPrefix = "plugin-"

// Record is what was agreed to when a version was added.
type Record struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Tag        string `json:"tag,omitempty"`
	// Pinned: the person added this very tag, branch or commit, so no
	// newer one is offered.
	Pinned bool `json:"pinned,omitempty"`
	// Kinds are what it may offer Batiyao: its marked tools as they were
	// when the person agreed.
	Kinds   []Kind            `json:"kinds"`
	Hashes  map[string]string `json:"sha256"`
	AddedAt time.Time         `json:"added_at"`
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Folder is where everything of one plugin is kept.
func Folder(home, name string) string { return filepath.Join(home, "plugins", name) }

var versionRe = regexp.MustCompile(`^v-[0-9a-f]{40}-[0-9a-f]{8}$`)

func checkName(name string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%q isn't a plugin's name", clip(name, 60))
	}
	return nil
}

// Save keeps one version of a plugin beside any other, to run with Load,
// and returns its id. The person has agreed to it as it is.
func (p *Package) Save(home string) (string, error) {
	name := p.Manifest.Name
	if err := checkName(name); err != nil {
		return "", err
	}
	n := make([]byte, 4)
	_, _ = rand.Read(n)
	id := "v-" + p.Commit + "-" + hex.EncodeToString(n)
	if !versionRe.MatchString(id) {
		return "", errors.New("the plugin has no commit")
	}
	rec := Record{Repository: p.Repository, Commit: p.Commit, Tag: p.Tag, Pinned: p.Pinned, Kinds: p.Manifest.Kinds(), Hashes: map[string]string{}, AddedAt: time.Now().UTC()}
	dir := filepath.Join(Folder(home, name), id)
	if err := os.MkdirAll(Folder(home, name), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(Folder(home, name), ".new-") // 0700
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	put := func(f string, b []byte) error {
		rec.Hashes[f] = sum(b)
		to := filepath.Join(tmp, "files", filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		return os.WriteFile(to, b, 0o600)
	}
	for f, b := range p.Files {
		if err := put(f, b); err != nil {
			return "", err
		}
	}
	if err := put(ManifestFile, p.Raw); err != nil {
		return "", err
	}
	if err := put(p.Manifest.Icon, p.Icon); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, "record.json"), b, 0o600); err != nil {
		return "", err
	}
	return id, os.Rename(tmp, dir)
}

// Load reads one kept version, and refuses it if any file isn't byte for
// byte what was agreed to.
func Load(home, name, id string) (*Package, *Record, error) {
	if err := checkName(name); err != nil {
		return nil, nil, err
	}
	if !versionRe.MatchString(id) {
		return nil, nil, fmt.Errorf("%q isn't a version", clip(id, 60))
	}
	dir := filepath.Join(Folder(home, name), id)
	b, err := os.ReadFile(filepath.Join(dir, "record.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("the plugin %s isn't on this computer", name)
	}
	var rec Record
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, nil, fmt.Errorf("the plugin %s is damaged: add it again", name)
	}
	get := func(f string) ([]byte, error) {
		b, err := os.ReadFile(filepath.Join(dir, "files", filepath.FromSlash(f)))
		if err != nil || rec.Hashes[f] != sum(b) {
			return nil, fmt.Errorf("the plugin %s was changed since you added it (%s): add it again", name, f)
		}
		return b, nil
	}
	p := &Package{Repository: rec.Repository, Commit: rec.Commit, Tag: rec.Tag, Pinned: rec.Pinned, Files: map[string][]byte{}}
	if p.Raw, err = get(ManifestFile); err != nil {
		return nil, nil, err
	}
	if p.Manifest, err = ParseManifest(p.Raw, ""); err != nil {
		return nil, nil, err
	}
	if p.Icon, err = get(p.Manifest.Icon); err != nil {
		return nil, nil, err
	}
	for _, f := range p.Manifest.Files {
		if p.Files[f], err = get(f); err != nil {
			return nil, nil, err
		}
	}
	return p, &rec, nil
}

func settingsFile(home, name, id string) string {
	return filepath.Join(Folder(home, name), id, "settings.json")
}

// LoadSettings is what the person typed in for a plugin.
func LoadSettings(home, name, id string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if b, err := os.ReadFile(settingsFile(home, name, id)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// SaveSettings keeps them, for this computer's owner only.
func SaveSettings(home, name, id string, v map[string]json.RawMessage) error {
	if checkName(name) != nil || !versionRe.MatchString(id) {
		return errors.New("not a plugin's version")
	}
	b, _ := json.Marshal(v)
	return writeFile(settingsFile(home, name, id), b)
}

// MergeSettings checks the values given against the manifest and puts them
// over the ones kept: null or "" clears one. What the manifest no longer
// asks for is forgotten. It names a needed setting that is missing.
func (m *Manifest) MergeSettings(kept, given map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for k := range given {
		if !slices.ContainsFunc(m.Settings, func(s Setting) bool { return s.Key == k }) {
			return nil, fmt.Errorf("the plugin has no setting %q", clip(k, 64))
		}
	}
	for _, s := range m.Settings {
		v := kept[s.Key]
		if g, ok := given[s.Key]; ok {
			v = g
		}
		v, err := s.Check(v)
		if err != nil {
			return nil, err
		}
		if v != nil {
			out[s.Key] = v
		} else if s.Required && len(s.Default) == 0 {
			return nil, &NeedsSetting{s}
		}
	}
	return out, nil
}

// NeedsSetting says a needed setting has no value.
type NeedsSetting struct{ Setting Setting }

func (e *NeedsSetting) Error() string { return "this plugin needs a setting: " + e.Setting.Title }

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func trialFolder(home, name, id string) string {
	return filepath.Join(Folder(home, name), id, "trial")
}

// What a plugin keeps between requests, in its folder: one file for each.
var keeps = []string{"storage", "cookies", "sign-ins"}

// Trial is a version being tried with a copy of what the plugin has kept,
// so one that isn't added leaves the version here before as it was.
type Trial struct {
	home, name, id string
	was            map[string]string // the copy's files and what was in them
	signed         []Signed          // what the person signed in to for it
}

func (t *Trial) files(dir string) map[string]string {
	out := map[string]string{}
	for _, k := range keeps {
		list, _ := os.ReadDir(filepath.Join(dir, k))
		for _, f := range list {
			if len(f.Name()) == 32 { // not one half written
				if b, err := os.ReadFile(filepath.Join(dir, k, f.Name())); err == nil {
					out[filepath.Join(k, f.Name())] = string(b)
				}
			}
		}
	}
	return out
}

// NewTrial begins one: from now until Keep or Drop that version uses the
// copy, and the sign-ins the person has just done for it.
func NewTrial(home, name, id string, signed []Signed) (*Trial, error) {
	if checkName(name) != nil || !versionRe.MatchString(id) {
		return nil, errors.New("not a plugin's version")
	}
	t := &Trial{home: home, name: name, id: id, signed: signed}
	t.was = t.files(Folder(home, name))
	to := trialFolder(home, name, id)
	for _, k := range keeps {
		if err := os.MkdirAll(filepath.Join(to, k), 0o700); err != nil {
			return nil, err
		}
	}
	for f, b := range t.was {
		if err := writeFile(filepath.Join(to, f), []byte(b)); err != nil {
			return nil, err
		}
	}
	k := &tokenStore{dir: filepath.Join(to, "sign-ins")}
	for _, s := range signed {
		if err := k.write(s.SignIn, s.tokens); err != nil {
			return nil, err
		}
	}
	return t, nil
}

// signIns moves the trial's sign-ins to the plugin's own, those of m. One the
// person signed in to, or out of, meanwhile stays as it is.
func (t *Trial) signIns(m *Manifest) error {
	from, to := trialFolder(t.home, t.name, t.id), Folder(t.home, t.name)
	for _, s := range m.SignIns {
		f := filepath.Join("sign-ins", s.file())
		b, err := os.ReadFile(filepath.Join(from, f))
		was, had := t.was[f]
		is, _ := os.ReadFile(filepath.Join(to, f))
		if err != nil || had && string(b) == was || string(is) != was {
			continue
		}
		if err := makeFolder(filepath.Join(to, "sign-ins")); err != nil {
			return err
		}
		if err := writeFile(filepath.Join(to, f), b); err != nil {
			return err
		}
	}
	return nil
}

// Drop ends the trial of a version that isn't added: everything of it goes,
// but for the sign-ins that old, the version here, has too. A service may
// have ended their old tokens when it gave the trial new ones.
func (t *Trial) Drop(old *Manifest) {
	if old != nil {
		_ = t.signIns(old)
	}
	_ = os.RemoveAll(trialFolder(t.home, t.name, t.id))
}

// Keep ends the trial of m, which is added: what it changed becomes the
// plugin's own, and what the version here before changed meanwhile stays.
func (t *Trial) Keep(m *Manifest) error {
	from, to := trialFolder(t.home, t.name, t.id), Folder(t.home, t.name)
	if err := t.signIns(m); err != nil {
		return err
	}
	now := t.files(from)
	for _, k := range keeps {
		if err := os.MkdirAll(filepath.Join(to, k), 0o700); err != nil {
			return err
		}
	}
	for f, b := range now {
		if strings.HasPrefix(f, "sign-ins") {
			continue
		}
		if was, ok := t.was[f]; !ok || was != b {
			if err := writeFile(filepath.Join(to, f), []byte(b)); err != nil {
				return err
			}
		}
	}
	for f, was := range t.was {
		if _, ok := now[f]; !ok {
			if is, _ := os.ReadFile(filepath.Join(to, f)); strings.HasPrefix(f, "sign-ins") && string(is) != was {
				continue
			}
			if err := os.Remove(filepath.Join(to, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	for _, s := range t.signed {
		recordSignIn(t.home, t.name, s.Page, "signed in")
	}
	return os.RemoveAll(from)
}

// Forgets is the sensitive settings of old that now no longer keeps
// secret: their values aren't carried over, since they would be shown.
func (m *Manifest) Forgets(old *Manifest) (out []Setting) {
	for _, s := range m.Settings {
		if i := slices.IndexFunc(old.Settings, func(o Setting) bool { return o.Key == s.Key }); i >= 0 && old.Settings[i].Sensitive && !s.Sensitive {
			out = append(out, s)
		}
	}
	return out
}

// Carry is what the person typed in for the version here, as far as the
// new one m may have it.
func (m *Manifest) Carry(home string, old *Manifest, id string) map[string]json.RawMessage {
	kept := LoadSettings(home, m.Name, id)
	for _, s := range m.Forgets(old) {
		delete(kept, s.Key)
	}
	return kept
}

// Delete takes everything of a plugin off this computer.
func Delete(home, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	err := os.RemoveAll(Folder(home, name))
	for i := 0; err != nil && i < 20; i++ {
		// It may be answering a request, and keep something, meanwhile.
		time.Sleep(10 * time.Millisecond)
		err = os.RemoveAll(Folder(home, name))
	}
	return err
}

// InUse marks a version as wanted now, so Sweep leaves it: one being added,
// or one just replaced that requests may still be starting with.
func InUse(home, name, id string) {
	if checkName(name) == nil && versionRe.MatchString(id) {
		now := time.Now()
		_ = os.Chtimes(Folder(home, name), now, now)
		_ = os.Chtimes(filepath.Join(Folder(home, name), id), now, now)
	}
}

// Ready is a kept version about to run.
func Ready(home, name, id string) (Running, error) {
	p, rec, err := Load(home, name, id)
	if err != nil {
		return Running{}, err
	}
	r := Running{Manifest: p.Manifest, Files: p.Files, Settings: LoadSettings(home, name, id), Data: Folder(home, name), Agreed: rec.Kinds,
		SignIns: signInFolder(home, name), Activity: filepath.Join(Folder(home, name), activityFile)}
	if t := trialFolder(home, name, id); isDir(t) {
		r.Data, r.SignIns = t, filepath.Join(t, "sign-ins")
	}
	return r, nil
}

// CacheFolder is where QuickJS's compiled form is kept between runs.
func CacheFolder(home string) string { return filepath.Join(home, "plugins", ".cache") }

// DeleteVersion takes one version's files away.
func DeleteVersion(home, name, id string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if !versionRe.MatchString(id) {
		return errors.New("not a version")
	}
	return os.RemoveAll(filepath.Join(Folder(home, name), id))
}

// Unadded clears away what adding a plugin left when it isn't added after
// all: here says whether another version of it is.
func Unadded(home, name string, here bool) {
	if checkName(name) != nil {
		return
	}
	if !here {
		_ = os.Remove(filepath.Join(Folder(home, name), activityFile))
		_ = os.Remove(filepath.Join(Folder(home, name), signInActivityFile))
	}
	_ = os.Remove(Folder(home, name)) // when nothing else is in it
}

// Sweep deletes what no server uses: versions replaced or never finished,
// and plugins removed while the engine was off. used gives the versions in
// use by plugin name. What changed in the last 15 minutes stays: it may be
// being added, or finishing a request.
func Sweep(home string, used map[string][]string) {
	root := filepath.Join(home, "plugins")
	list, _ := os.ReadDir(root)
	old := func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && time.Since(fi.ModTime()) > 15*time.Minute
	}
	for _, d := range list {
		if !d.IsDir() || !nameRe.MatchString(d.Name()) {
			continue
		}
		dir := filepath.Join(root, d.Name())
		if len(used[d.Name()]) == 0 {
			if old(dir) {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		versions, _ := os.ReadDir(dir)
		for _, v := range versions {
			p := filepath.Join(dir, v.Name())
			unused := versionRe.MatchString(v.Name()) && !slices.Contains(used[d.Name()], v.Name())
			if (unused || strings.HasPrefix(v.Name(), ".new-")) && old(p) {
				_ = os.RemoveAll(p)
			}
		}
	}
}
