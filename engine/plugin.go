package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
)

// AI plugins (https://developer.batiyao.com/ai-plugins) as built-in MCP
// servers: the engine reads one from its GitHub repository, shows the
// person what it is and reaches, and once they agree offers the tools it
// tags with a Batiyao capability, checked like any server's.

// PluginWarning is what a person adding a plugin is told, word for word.
const PluginWarning = "Batiyao hasn't checked this plugin. It uses your own account at the services listed. " +
	"If this isn't a service's official way in, that service could restrict or close your account. " +
	"If you share its tools, other people's requests go through your account too. " +
	"It's your decision, and keeping to that service's terms is up to you."

// PluginTrial is said before its sample requests.
const PluginTrial = "Trying it makes one request of each kind with your own account."

// PluginLook is everything a person sees before they decide to add a
// plugin, or a new version of it.
type PluginLook struct {
	Name          string `json:"name"`
	Server        string `json:"server"`
	DisplayName   string `json:"display_name"`
	Version       string `json:"version"`
	Description   string `json:"description"`
	Author        string `json:"author"`
	AuthorURL     string `json:"author_url,omitempty"`
	Repository    string `json:"repository"`
	Commit        string `json:"commit"`
	Tag           string `json:"tag,omitempty"`
	License       string `json:"license,omitempty"`
	PrivacyPolicy string `json:"privacy_policy"`
	AgeRating     string `json:"age_rating"`
	Icon          string `json:"icon"` // a data: address of the PNG

	Hosts    []plugin.Host    `json:"hosts"`
	Settings []PluginSetting  `json:"settings"`
	SignIns  []PluginSignIn   `json:"sign_ins"`
	Storage  bool             `json:"storage"`
	Kinds    []plugin.Kind    `json:"kinds"`
	Tools    []PluginTool     `json:"tools"`         // its others, which do none of Batiyao's kinds of work
	Unknown  []string         `json:"unknown_kinds"` // marked with these, which this engine doesn't know: a newer one may
	Missing  []plugin.Feature `json:"missing"`       // what it needs and this engine can't do: it can't be added
	Warning  string           `json:"warning"`

	Installed *PluginVersion `json:"installed,omitempty"` // the version here now
	Changes   []string       `json:"changes,omitempty"`   // from that one, in words

	// Agree stands for all of this: POST it back to add exactly what was
	// shown.
	Agree string `json:"agree"`
}

// PluginSetting is a setting and whether the person has filled it in; the
// value of a sensitive one is never given back.
type PluginSetting struct {
	plugin.Setting
	Set   bool            `json:"set"`
	Value json.RawMessage `json:"value,omitempty"`
}

// PluginSignIn is a service the plugin has the person sign in to, and
// whether they are.
type PluginSignIn struct {
	plugin.SignIn
	Site string `json:"site"` // where they do it
	// CompletedBy is the other site that turns the sign-in into the key to
	// the account, where it isn't Site itself.
	CompletedBy string `json:"completed_by,omitempty"`
	SignedIn    bool   `json:"signed_in"`
}

// PluginTool is one of a plugin's tools that isn't marked with a kind.
type PluginTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Does        string `json:"does"` // reads, changes or deletes
}

// PluginVersion names one version of a plugin.
type PluginVersion struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Tag     string `json:"tag,omitempty"`
}

// PluginInfo is a plugin on this computer.
type PluginInfo struct {
	Name        string          `json:"name"`
	Server      string          `json:"server"`
	DisplayName string          `json:"display_name"`
	Description string          `json:"description"`
	Author      string          `json:"author"`
	License     string          `json:"license"`
	Privacy     string          `json:"privacy_policy"`
	Repository  string          `json:"repository"`
	Hosts       []plugin.Host   `json:"hosts"`
	Settings    []PluginSetting `json:"settings"`
	SignIns     []PluginSignIn  `json:"sign_ins"`
	Storage     bool            `json:"storage"`
	Kinds       []plugin.Kind   `json:"kinds"`
	Unknown     []string        `json:"unknown_kinds"`
	Tools       []PluginTool    `json:"tools"`
	AgeRating   string          `json:"age_rating"`
	Icon        string          `json:"icon"`
	PluginVersion
	Pinned  bool           `json:"pinned"`            // added at one tag or commit: no newer one is looked for
	Newer   *PluginVersion `json:"newer,omitempty"`   // a newer version to look at
	Problem string         `json:"problem,omitempty"` // it can't run: add it again
}

// PluginError is why a plugin can't be looked at or added.
type PluginError struct {
	Code string // ADDRESS, NOT_FOUND, PLUGIN, TAKEN, CHANGED, SETTING or UNSUPPORTED
	Text string
}

func (e *PluginError) Error() string { return e.Text }

func pluginError(code string, err error) error { return &PluginError{code, err.Error()} }

// pluginVersion says whether a server is one of the engine's plugins, and
// which plugin and version it runs.
func pluginVersion(s MCPServer) (name, id string, ok bool) {
	if len(s.Command) != 6 || s.Command[1] != "adapter" || s.Command[2] != "plugin" || s.Name != plugin.ServerPrefix+s.Command[4] {
		return "", "", false
	}
	return s.Command[4], s.Command[5], true
}

// IsPlugin says whether a server is a plugin added with AddPlugin.
func (e *Engine) IsPlugin(server string) bool {
	s, ok := e.server(server)
	_, _, is := pluginVersion(s)
	return ok && is
}

func (e *Engine) plugin(name string) (srv MCPServer, id string, ok bool) {
	if srv, ok = e.server(plugin.ServerPrefix + name); ok {
		_, id, ok = pluginVersion(srv)
	}
	return srv, id, ok
}

func dataURL(png []byte) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

func shortHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// agreeTo is what an `agree` stands for: these files, the manifest among
// them, from this place, with this warning.
func agreeTo(p *plugin.Package) string {
	return shortHash([]any{p.Repository, p.Commit, p.Hash(), PluginWarning, p.Manifest.Kinds()})
}

// readPlugin reads a plugin from its GitHub address, or a developer's
// folder. With commit "" it finds the newest.
func readPlugin(ctx context.Context, address, folder, commit string) (*plugin.Package, error) {
	if folder != "" {
		p, err := plugin.ReadFolder(folder)
		if err != nil {
			return nil, pluginError("PLUGIN", err)
		}
		return p, nil
	}
	a, err := plugin.ParseAddress(address)
	if err != nil {
		return nil, pluginError("ADDRESS", err)
	}
	if tag, ok := plugin.Seen(a, commit); ok {
		return fetchPlugin(ctx, a, commit, tag)
	}
	found, tag, err := plugin.Resolve(ctx, a)
	if err != nil {
		return nil, pluginError("NOT_FOUND", err)
	}
	if commit != "" && commit != found {
		// The person agreed to that commit, whatever is newest by now.
		if found, _, err = plugin.Resolve(ctx, plugin.Address{Owner: a.Owner, Name: a.Name, Ref: commit}); err != nil {
			return nil, pluginError("NOT_FOUND", err)
		}
		if found != commit {
			return nil, &PluginError{"CHANGED", "give the whole commit you looked at"}
		}
		tag = ""
	}
	return fetchPlugin(ctx, a, found, tag)
}

func fetchPlugin(ctx context.Context, a plugin.Address, commit, tag string) (*plugin.Package, error) {
	p, err := plugin.Fetch(ctx, a, commit, tag)
	if err != nil {
		return nil, pluginError("PLUGIN", err)
	}
	return p, nil
}

// taken refuses a plugin whose name another one here has.
func (e *Engine) taken(p *plugin.Package) error {
	name := p.Manifest.Name
	srv, ok := e.server(plugin.ServerPrefix + name)
	if !ok {
		return nil
	}
	_, id, is := pluginVersion(srv)
	if !is {
		return &PluginError{"TAKEN", fmt.Sprintf("a server named %s is already here (%s): remove it first", srv.Name, srv)}
	}
	_, rec, err := plugin.Load(e.home, name, id)
	if err == nil && !strings.EqualFold(rec.Repository, p.Repository) {
		return &PluginError{"TAKEN", fmt.Sprintf("another plugin named %s is already here, from %s: remove that one first (%s)", name, rec.Repository, srv.Name)}
	}
	return nil
}

// LookAtPlugin reads a plugin and says what it is, without adding it. None
// of its code runs: its manifest says what it can make.
func (e *Engine) LookAtPlugin(ctx context.Context, address, folder string) (*PluginLook, error) {
	plugin.UseLimits(e.home)
	p, err := readPlugin(ctx, address, folder, "")
	if err != nil {
		return nil, err
	}
	return e.look(p)
}

// RefreshPluginLimits asks Batiyao for the numbers plugins are held to, the
// same on phones, when the ones kept are some hours old. Those go on
// holding when it can't be reached.
func (e *Engine) RefreshPluginLimits(ctx context.Context) {
	if !plugin.LimitsOld(e.home, 6*time.Hour) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if b, err := get(ctx, strings.TrimRight(e.cfg.Server, "/")+plugin.LimitsFrom, 1<<20); err == nil {
		plugin.KeepLimits(e.home, b)
	}
}

func (e *Engine) look(p *plugin.Package) (*PluginLook, error) {
	if err := e.taken(p); err != nil {
		return nil, err
	}
	return e.describe(p), nil
}

// pluginServer is the server that runs one kept version of a plugin.
func pluginServer(home, name, id string) (MCPServer, error) {
	exe, err := os.Executable()
	if err != nil {
		return MCPServer{}, err
	}
	return MCPServer{Name: plugin.ServerPrefix + name, Command: []string{exe, "adapter", "plugin", home, name, id}, Path: os.Getenv("PATH")}, nil
}

// pluginStart is how long a plugin may take to start and list its tools.
var pluginStart = time.Minute

// startWithin is ctx for starting a server: a plugin has pluginStart.
func startWithin(ctx context.Context, srv MCPServer) (context.Context, context.CancelFunc) {
	if _, _, is := pluginVersion(srv); is {
		return context.WithTimeout(ctx, pluginStart)
	}
	return ctx, func() {}
}

// lockPlugin waits until no other request uses a plugin, in this process or
// another: two at once could both renew the same stored sign-in, and lose it.
func lockPlugin(ctx context.Context, home, name string) (free func(), err error) {
	dir := filepath.Join(home, "plugins", ".locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	at := filepath.Join(dir, name)
	for {
		f, err := os.OpenFile(at, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, err
		}
		if err = lockFile(f); err == nil {
			// Not one that its last user has just deleted.
			mine, e1 := f.Stat()
			there, e2 := os.Stat(at)
			if e1 == nil && e2 == nil && os.SameFile(mine, there) {
				var once sync.Once
				return func() {
					once.Do(func() {
						if _, err := os.Stat(plugin.Folder(home, name)); err != nil {
							_ = os.Remove(at) // the plugin is gone, and so is its name
						}
						_ = unlockFile(f)
						f.Close()
					})
				}, nil
			}
			_ = unlockFile(f)
		}
		f.Close()
		if err != nil && !errors.Is(err, errLocked) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// tooMany says why a plugin's tool isn't asked for a sample request with more
// files than it takes, or "".
func (e *Engine) tooMany(srv MCPServer, tool string, args json.RawMessage) string {
	if name, id, is := pluginVersion(srv); is {
		if p, _, err := plugin.Load(e.home, name, id); err == nil && p.Manifest.Tool(tool) != nil {
			return p.Manifest.Tool(tool).TooMany(args)
		}
	}
	return ""
}

// fitPlugin is a sample request for a tool, when its server is a plugin
// without the inputs the plugin doesn't take, and their names.
func (e *Engine) fitPlugin(srv MCPServer, tool string, args json.RawMessage) (json.RawMessage, []string) {
	name, id, is := pluginVersion(srv)
	if !is {
		return args, nil
	}
	p, _, err := plugin.Load(e.home, name, id)
	if err != nil || p.Manifest.Tool(tool) == nil {
		return args, nil // it says why when it is called
	}
	return p.Manifest.Tool(tool).Fit(args)
}

// startsWell runs a plugin once, as far as its list of tools: one with
// nothing to offer Batiyao is only started when it is added.
func startsWell(ctx context.Context, srv MCPServer) error {
	ctx, cancel := context.WithTimeout(ctx, pluginStart)
	defer cancel()
	c, err := dialMCP(ctx, srv)
	if err == nil {
		defer c.stop()
		_, err = c.listTools(ctx)
	}
	return notStarted(err)
}

// notStarted is why a plugin didn't start, in words for the person.
func notStarted(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the plugin didn't start: it didn't answer in a minute")
	}
	s := err.Error()
	if _, why, ok := strings.Cut(s, "error -32603: "); ok {
		s = why
	}
	return errors.New("the plugin didn't start: " + plugin.Clean(s))
}

func (e *Engine) describe(p *plugin.Package) *PluginLook {
	m := p.Manifest
	l := &PluginLook{Name: m.Name, Server: plugin.ServerPrefix + m.Name, DisplayName: m.DisplayName, Version: m.Version, Description: m.Description,
		Author: m.Author, AuthorURL: m.AuthorURL, Repository: p.Repository, Commit: p.Commit, Tag: p.Tag, License: m.License, PrivacyPolicy: m.PrivacyPolicy,
		AgeRating: m.AgeRating, Icon: dataURL(p.Icon), Hosts: m.Hosts, Storage: m.Storage, Kinds: m.Kinds(), Unknown: unknownKinds(m), Missing: m.Missing(), Warning: PluginWarning,
		Agree: agreeTo(p)}
	kept := map[string]json.RawMessage{}
	if _, id, ok := e.plugin(m.Name); ok {
		if old, rec, err := plugin.Load(e.home, m.Name, id); err == nil {
			kept = m.Carry(e.home, old.Manifest, id)
			l.Installed = &PluginVersion{old.Manifest.Version, rec.Commit, rec.Tag}
			l.Changes = pluginChanges(old.Manifest, m, rec.Kinds, l.Kinds)
		}
	}
	l.Settings, l.SignIns, l.Tools = settingsOf(m, kept), e.signInsOf(m), toolsOf(m)
	return l
}

func (e *Engine) signInsOf(m *plugin.Manifest) []PluginSignIn {
	out := []PluginSignIn{}
	for _, s := range m.SignIns {
		out = append(out, PluginSignIn{s, s.Site(), s.CompletedBy(), plugin.SignedIn(e.home, m.Name, s)})
	}
	return out
}

func toolsOf(m *plugin.Manifest) []PluginTool {
	out := []PluginTool{}
	for _, t := range m.Tools {
		if t.Kind.Kind == "" {
			out = append(out, PluginTool{t.Name, t.Description(), t.Does()})
		}
	}
	return out
}

// unknownKinds are what the plugin's tools are marked with that this engine
// doesn't know: a newer one may.
func unknownKinds(m *plugin.Manifest) []string {
	out := []string{}
	for _, t := range m.Tools {
		if t.Unknown != "" && !slices.Contains(out, t.Unknown) {
			out = append(out, t.Unknown)
		}
	}
	return out
}

func settingsOf(m *plugin.Manifest, kept map[string]json.RawMessage) []PluginSetting {
	out := []PluginSetting{}
	for _, s := range m.Settings {
		x := PluginSetting{Setting: s, Set: kept[s.Key] != nil}
		if !s.Sensitive {
			x.Value = kept[s.Key]
		}
		out = append(out, x)
	}
	return out
}

func hostWords(origin string) string {
	scheme, h, _ := strings.Cut(origin, "://")
	if scheme == "wss" {
		return h + " (a live connection)"
	}
	return h
}

func sitesWords(origins []string) string {
	var out []string
	for _, o := range origins {
		if _, h, _ := strings.Cut(o, "://"); !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return strings.Join(out, ", ")
}

// pluginChanges is how a new version differs from the one here, in words
// for the person.
func pluginChanges(old, now *plugin.Manifest, oldKinds, kinds []plugin.Kind) []string {
	out := []string{}
	add := func(f string, a ...any) { out = append(out, fmt.Sprintf(f, a...)) }
	host := func(m *plugin.Manifest, o string) *plugin.Host {
		if i := slices.IndexFunc(m.Hosts, func(h plugin.Host) bool { return h.Origin == o }); i >= 0 {
			return &m.Hosts[i]
		}
		return nil
	}
	for _, h := range now.Hosts {
		switch was := host(old, h.Origin); {
		case was == nil:
			add("It now contacts %s: %s", hostWords(h.Origin), h.Purpose)
		case was.Purpose != h.Purpose:
			add("Why it contacts %s changed: %s", hostWords(h.Origin), h.Purpose)
		}
	}
	for _, h := range old.Hosts {
		if host(now, h.Origin) == nil {
			add("It no longer contacts %s", hostWords(h.Origin))
		}
	}
	for _, s := range now.Settings {
		i := slices.IndexFunc(old.Settings, func(o plugin.Setting) bool { return o.Key == s.Key })
		if i < 0 {
			add("New setting: %s", s.Title)
			continue
		}
		if was := old.Settings[i]; was.Sensitive && !s.Sensitive {
			add("%s is no longer kept secret: it is shown, and may go to any address it contacts. The one you gave isn't handed over", s.Title)
			continue
		}
		for _, o := range s.SentTo {
			if !slices.Contains(old.Settings[i].SentTo, o) {
				add("%s now also goes to %s", s.Title, hostWords(o))
			}
		}
	}
	for _, s := range old.Settings {
		if !slices.ContainsFunc(now.Settings, func(o plugin.Setting) bool { return o.Key == s.Key }) {
			add("It no longer asks for %s", s.Title)
		}
	}
	for _, s := range now.SignIns {
		where := fmt.Sprintf("%s (%s), used only with %s", s.Site(), s.Title, sitesWords(s.SentTo))
		if at := s.CompletedBy(); at != "" {
			where = fmt.Sprintf("%s (%s, completed by %s), used only with %s", s.Site(), s.Title, at, sitesWords(s.SentTo))
		}
		switch was := old.SignIn(s.ID); {
		case was == nil:
			add("It now signs you in at %s", where)
		case !was.Same(s):
			add("Its sign-in changed, so you sign in again: at %s", where)
		}
	}
	for _, s := range old.SignIns {
		if now.SignIn(s.ID) == nil {
			add("It no longer signs you in at %s", s.Site())
		}
	}
	if now.Storage && !old.Storage {
		add("It now keeps a little data of its own on this computer")
	}
	if now.AgeRating != old.AgeRating {
		add("Its age rating is now %s (it was %s)", now.AgeRating, old.AgeRating)
	}
	for _, k := range kinds {
		if !slices.Contains(oldKinds, k) {
			add("It can now make %s with %s", k.Kind, k.Model)
		}
	}
	for _, k := range oldKinds {
		if !slices.Contains(kinds, k) {
			add("It no longer makes %s with %s", k.Kind, k.Model)
		}
	}
	if now.PrivacyPolicy != old.PrivacyPolicy {
		add("Its privacy policy is now at %s", now.PrivacyPolicy)
	}
	return out
}

// PluginAdd is what a person agreed to add.
type PluginAdd struct {
	Address string // its GitHub address
	Folder  string // or a developer's own folder
	Commit  string // the commit they looked at
	Agree   string // the look's agree
	// Settings over the ones kept: null clears one.
	Settings map[string]json.RawMessage
}

// PluginPlan is an addition whose files and settings have been checked
// against what the person agreed to.
type PluginPlan struct {
	e      *Engine
	p      *plugin.Package
	given  map[string]json.RawMessage
	signed []plugin.Signed // kept once it is added

	// SignIn has the person sign in to a service: it shows them the page
	// and gives how that ended. plugin.ErrSkipped goes on without. With no
	// SignIn nobody is asked: they can do it later.
	SignIn func(context.Context, *plugin.SignInFlow) error
}

// PlanPlugin reads the plugin again and checks that it is what the person
// agreed to. Nothing has changed yet.
func (e *Engine) PlanPlugin(ctx context.Context, a PluginAdd) (*PluginPlan, error) {
	if a.Folder == "" && a.Commit == "" {
		return nil, &PluginError{"CHANGED", "look at the plugin first, and send its commit and agree"}
	}
	plugin.UseLimits(e.home)
	p, err := readPlugin(ctx, a.Address, a.Folder, a.Commit)
	if err != nil {
		return nil, err
	}
	if err := e.taken(p); err != nil {
		return nil, err
	}
	if miss := p.Manifest.Missing(); len(miss) > 0 {
		return nil, &PluginError{"UNSUPPORTED", miss[0].Text}
	}
	if a.Agree != agreeTo(p) {
		return nil, &PluginError{"CHANGED", "the plugin isn't what was shown: look at it again"}
	}
	plan := &PluginPlan{e: e, p: p, given: a.Settings}
	if _, err := plan.settings(plan.here()); err != nil {
		return nil, err
	}
	return plan, nil
}

// pluginThere is the version of a plugin here before another.
type pluginThere struct {
	id string
	m  *plugin.Manifest // nil when it is damaged, or there is none
}

func (pl *PluginPlan) here() pluginThere {
	_, id, ok := pl.e.plugin(pl.p.Manifest.Name)
	if !ok {
		return pluginThere{}
	}
	if old, _, err := plugin.Load(pl.e.home, pl.p.Manifest.Name, id); err == nil {
		return pluginThere{id, old.Manifest}
	}
	return pluginThere{id: id}
}

// settings are the ones given over those the version here has now. A
// damaged one's aren't carried over: what was secret in it isn't known.
func (pl *PluginPlan) settings(old pluginThere) (map[string]json.RawMessage, error) {
	m, kept := pl.p.Manifest, map[string]json.RawMessage{}
	if old.m != nil {
		kept = m.Carry(pl.e.home, old.m, old.id)
	}
	conf, err := m.MergeSettings(kept, pl.given)
	if err != nil {
		return nil, pluginError("SETTING", err)
	}
	return conf, nil
}

// Add keeps the plugin, checks its marked tools (with live, one sample
// request each, on the person's own account) and offers those that pass. One
// with no marked tools is kept once it starts, and offers nothing. When it
// is stopped, or none of its marked tools pass, nothing of it stays, and a
// version here before goes on as it was.
func (pl *PluginPlan) Add(ctx context.Context, live bool, say func(string)) (reports []ToolReport, err error) {
	e, name := pl.e, pl.p.Manifest.Name
	// Nothing is on this computer yet while the person signs in: the same
	// plugin may be added by another command meanwhile.
	if err := pl.signIn(ctx); err != nil {
		return nil, err
	}
	// Requests to the version here now wait until this is done: both use
	// what the plugin keeps.
	free, err := lockPlugin(ctx, e.home, name)
	if err != nil {
		return nil, errors.New("stopped: nothing was added")
	}
	defer free()
	// What is here by now, which another command may have changed.
	fresh := func() error { return e.change(func(*Config) error { return errUnchanged }) }
	if err := fresh(); err != nil {
		return nil, err
	}
	old := pl.here()
	conf, err := pl.settings(old)
	if err != nil {
		return nil, err
	}
	id := ""
	var trial *plugin.Trial
	added := false
	defer func() {
		if added {
			return
		}
		if trial != nil {
			trial.Drop(old.m)
		}
		_ = plugin.DeleteVersion(e.home, name, id)
		plugin.Unadded(e.home, name, old.id != "")
	}()
	if id, err = pl.p.Save(e.home); err != nil {
		return nil, err
	}
	if err := plugin.SaveSettings(e.home, name, id, conf); err != nil {
		return nil, err
	}
	if trial, err = plugin.NewTrial(e.home, name, id, pl.signed); err != nil {
		return nil, err
	}
	srv, err := pluginServer(e.home, name, id)
	if err != nil {
		return nil, err
	}
	// SweepPlugins, in the running engine, leaves alone what is being added.
	busy := time.NewTicker(time.Minute)
	defer busy.Stop()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-busy.C:
				plugin.InUse(e.home, name, id)
			case <-done:
				return
			}
		}
	}()
	srv.logs, srv.locked = pluginLogs(name, say), true
	enrolled := []EnrolledTool{}
	if len(pl.p.Manifest.Kinds()) == 0 {
		if err := startsWell(ctx, srv); err != nil {
			return nil, err
		}
	} else {
		if live {
			say(PluginTrial)
		}
		if srv, reports, enrolled, err = e.inspect(ctx, srv, live, say); err != nil {
			return reports, notStarted(err)
		}
		if ctx.Err() == nil && len(enrolled) == 0 {
			return reports, nil
		}
	}
	if ctx.Err() != nil {
		return reports, errors.New("stopped before every tool was tried: nothing was added")
	}
	// The config as it is by now: another plugin may have taken the name.
	if err := fresh(); err != nil {
		return reports, err
	}
	if err := e.taken(pl.p); err != nil {
		return reports, err
	}
	if err := trial.Keep(pl.p.Manifest); err != nil {
		return reports, err
	}
	srv.logs, srv.locked = nil, false
	if err := e.replaceServer(srv, enrolled); err != nil {
		return reports, err
	}
	added = true
	// The person may have changed a setting of the version here before while
	// this one was tried (SetPlugin looks the other way round).
	if now, err := pl.settings(old); err == nil && !maps.EqualFunc(now, conf, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) }) {
		if err := plugin.SaveSettings(e.home, name, id, now); err != nil {
			say("  a setting changed meanwhile couldn't be kept: " + err.Error())
		}
	}
	plugin.KeepSignIns(e.home, pl.p.Manifest)
	plugin.InUse(e.home, name, old.id)
	e.SweepPlugins()
	return reports, nil
}

// signIn has the person sign in to what the plugin needs and they haven't.
func (pl *PluginPlan) signIn(ctx context.Context) error {
	if pl.SignIn == nil {
		return nil
	}
	m := pl.p.Manifest
	for _, s := range m.SignIns {
		if plugin.SignedIn(pl.e.home, m.Name, s) {
			continue
		}
		f, err := plugin.BeginSignIn(pl.e.home, m, s.ID, func(got plugin.Signed) error {
			pl.signed = append(pl.signed, got)
			return nil
		})
		if err != nil {
			return err
		}
		err = pl.SignIn(ctx, f)
		f.Close()
		switch {
		case ctx.Err() != nil:
			return errors.New("stopped: nothing was added")
		case err != nil && !errors.Is(err, plugin.ErrSkipped):
			return fmt.Errorf("you aren't signed in to %s, so nothing was added: %w", s.Site(), err)
		}
	}
	return nil
}

// pluginLogs says what a plugin prints while it answers the engine's own
// sample requests. While it answers people, that is dropped.
func pluginLogs(name string, say func(string)) func(string) {
	return func(s string) { say("  " + name + ": " + plugin.Clean(s)) }
}

// sayLogs lets a plugin's server speak while its tools are being tried.
func sayLogs(srv MCPServer, say func(string)) MCPServer {
	if name, _, ok := pluginVersion(srv); ok {
		srv.logs = pluginLogs(name, say)
	}
	return srv
}

// Plugins are the ones on this computer.
func (e *Engine) Plugins() []PluginInfo {
	out := []PluginInfo{}
	for _, s := range e.cfg.Servers {
		name, id, ok := pluginVersion(s)
		if !ok {
			continue
		}
		i := PluginInfo{Name: name, Server: s.Name, DisplayName: name, Hosts: []plugin.Host{}, Settings: []PluginSetting{}, SignIns: []PluginSignIn{}, Kinds: []plugin.Kind{}, Unknown: []string{}, Tools: []PluginTool{}}
		p, rec, err := plugin.Load(e.home, name, id)
		if err != nil {
			i.Problem = err.Error()
			out = append(out, i)
			continue
		}
		m := p.Manifest
		i.DisplayName, i.Repository, i.Hosts, i.Storage, i.Kinds, i.AgeRating, i.Icon, i.Pinned = m.DisplayName, rec.Repository, m.Hosts, m.Storage, rec.Kinds, m.AgeRating, dataURL(p.Icon), rec.Pinned
		i.PluginVersion = PluginVersion{m.Version, rec.Commit, rec.Tag}
		i.Description, i.Author, i.License, i.Privacy = m.Description, m.Author, m.License, m.PrivacyPolicy
		i.Settings, i.SignIns, i.Unknown, i.Tools = settingsOf(m, plugin.LoadSettings(e.home, name, id)), e.signInsOf(m), unknownKinds(m), toolsOf(m)
		if n, ok := e.newerKnown(name); ok && n.Commit != rec.Commit && !rec.Pinned {
			i.Newer = &n
		}
		out = append(out, i)
	}
	return out
}

// ErrNoPlugin says no plugin of that name is here.
var ErrNoPlugin = errors.New("no such plugin")

// SetPlugin changes a plugin's settings: null clears one. The next request
// uses them.
func (e *Engine) SetPlugin(name string, given map[string]json.RawMessage) (*PluginInfo, error) {
	for was := ""; ; {
		_, id, ok := e.plugin(name)
		if !ok {
			return nil, fmt.Errorf("%w: %q", ErrNoPlugin, name)
		}
		if id == was {
			break
		}
		p, _, err := plugin.Load(e.home, name, id)
		if err != nil {
			return nil, pluginError("PLUGIN", err)
		}
		conf, err := p.Manifest.MergeSettings(plugin.LoadSettings(e.home, name, id), given)
		if err != nil {
			return nil, pluginError("SETTING", err)
		}
		if err := plugin.SaveSettings(e.home, name, id, conf); err != nil {
			return nil, err
		}
		// A new version may have taken its place just now: then that one
		// gets them too.
		was = id
		if err := e.change(func(*Config) error { return errUnchanged }); err != nil {
			return nil, err
		}
	}
	for _, i := range e.Plugins() {
		if i.Name == name {
			return &i, nil
		}
	}
	return nil, ErrNoPlugin
}

// pluginHere is a plugin on this computer.
func (e *Engine) pluginHere(name string) (*plugin.Manifest, error) {
	_, id, ok := e.plugin(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoPlugin, name)
	}
	p, _, err := plugin.Load(e.home, name, id)
	if err != nil {
		return nil, pluginError("PLUGIN", err)
	}
	return p.Manifest, nil
}

// PluginSignIn begins signing in to one of the services of a plugin here:
// show the person its page, Wait, then Close.
func (e *Engine) PluginSignIn(name, id string) (*plugin.SignInFlow, error) {
	m, err := e.pluginHere(name)
	if err != nil {
		return nil, err
	}
	if m.SignIn(id) == nil {
		return nil, &PluginError{"NOT_FOUND", fmt.Sprintf("the plugin %s has no sign-in %q", name, id)}
	}
	s := *m.SignIn(id)
	return plugin.BeginSignIn(e.home, m, id, func(got plugin.Signed) error {
		return plugin.KeepSigned(e.home, name, got, func() bool {
			now := &Engine{home: e.home} // as the file has it: e is busy waiting
			if err := now.change(func(*Config) error { return errUnchanged }); err != nil {
				return false
			}
			m, err := now.pluginHere(name)
			if err != nil {
				return false
			}
			has := m.SignIn(id)
			return has != nil && has.Same(s)
		})
	})
}

// PluginSignOut forgets a sign-in of a plugin here.
func (e *Engine) PluginSignOut(name, id string) error {
	m, err := e.pluginHere(name)
	if err != nil {
		return err
	}
	s := m.SignIn(id)
	if s == nil {
		return &PluginError{"NOT_FOUND", fmt.Sprintf("the plugin %s has no sign-in %q", name, id)}
	}
	plugin.SignOut(e.home, name, *s)
	return nil
}

// PluginActivity is what a plugin here tried to reach, the newest first.
func (e *Engine) PluginActivity(name string) ([]*plugin.Activity, error) {
	if _, _, ok := e.plugin(name); !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoPlugin, name)
	}
	return plugin.LoadActivity(e.home, name), nil
}

// PluginUpdate looks at the newest version of a plugin here: nil when that
// is the one here. The one here goes on working until the person agrees.
func (e *Engine) PluginUpdate(ctx context.Context, name string) (*PluginLook, error) {
	_, id, ok := e.plugin(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoPlugin, name)
	}
	_, rec, err := plugin.Load(e.home, name, id)
	if err != nil {
		return nil, pluginError("PLUGIN", err)
	}
	if rec.Pinned {
		return nil, nil
	}
	p, err := readPlugin(ctx, rec.Repository, "", "")
	if err != nil {
		return nil, err
	}
	e.keepNewer(name, PluginVersion{p.Manifest.Version, p.Commit, p.Tag})
	if p.Commit == rec.Commit {
		return nil, nil
	}
	if p.Manifest.Name != name {
		return nil, &PluginError{"CHANGED", fmt.Sprintf("the plugin at %s is now called %s: remove this one, then add that", rec.Repository, p.Manifest.Name)}
	}
	return e.look(p)
}

// pluginNewest is the newest version of a plugin GitHub had, and when it
// was asked.
type pluginNewest struct {
	PluginVersion
	At time.Time `json:"at"`
}

func (e *Engine) newerFile(name string) string {
	return filepath.Join(plugin.Folder(e.home, name), "newest.json")
}

func (e *Engine) newerKnown(name string) (PluginVersion, bool) {
	var n pluginNewest
	b, err := os.ReadFile(e.newerFile(name))
	if err != nil || json.Unmarshal(b, &n) != nil {
		return PluginVersion{}, false
	}
	return n.PluginVersion, n.Commit != ""
}

func (e *Engine) keepNewer(name string, v PluginVersion) {
	b, _ := json.Marshal(pluginNewest{v, time.Now().UTC()})
	_ = os.WriteFile(e.newerFile(name), b, 0o600)
}

// CheckPluginVersions asks GitHub which plugins here have a newer version,
// each at most every 6 hours. It only reads their manifests.
func (e *Engine) CheckPluginVersions(ctx context.Context) {
	for _, i := range e.Plugins() {
		if i.Pinned || i.Problem != "" {
			continue
		}
		if fi, err := os.Stat(e.newerFile(i.Name)); err == nil && time.Since(fi.ModTime()) < 6*time.Hour {
			continue
		}
		a, err := plugin.ParseAddress(i.Repository)
		if err != nil {
			continue
		}
		v := i.PluginVersion // what is here, if GitHub doesn't say
		if commit, tag, err := plugin.Resolve(ctx, a); err == nil && commit != i.Commit {
			if m, err := plugin.FetchManifest(ctx, a, commit); err == nil {
				v = PluginVersion{m.Version, commit, tag}
			}
		} else if ctx.Err() != nil {
			return
		}
		e.keepNewer(i.Name, v)
	}
}

// RemovePlugin deletes a plugin: its files, its settings and what it kept.
func (e *Engine) RemovePlugin(server string) error {
	s, ok := e.server(server)
	name, _, is := pluginVersion(s)
	if !ok || !is {
		return fmt.Errorf("%w: %q", ErrNoPlugin, server)
	}
	if err := e.Remove(server); err != nil {
		return err
	}
	err := plugin.Delete(e.home, name)
	// Once nothing uses it, look again: a request it was answering may have
	// kept something as its folder went.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	free, locked := lockPlugin(ctx, e.home, name)
	if locked != nil {
		return err
	}
	defer free()
	if e.change(func(*Config) error { return errUnchanged }) == nil {
		if _, _, again := e.plugin(name); !again {
			err = plugin.Delete(e.home, name)
		}
	}
	return err
}

// SweepPlugins deletes versions no longer used.
func (e *Engine) SweepPlugins() {
	used := map[string][]string{}
	for _, s := range e.cfg.Servers {
		if name, id, ok := pluginVersion(s); ok {
			used[name] = append(used[name], id)
		}
	}
	plugin.Sweep(e.home, used)
}
