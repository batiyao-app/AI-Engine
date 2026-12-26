package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
	"github.com/batiyao-app/AI-Engine/engine"
)

// AI plugins from GitHub (https://developer.batiyao.com/ai-plugins): the
// commands, and the control API's calls.

const pluginUsage = `usage:
  batiyao-engine add plugin [--no-try] <https://github.com/owner/name>
  batiyao-engine add plugin --yes --commit SHA [--settings FILE] [--no-try] <https://github.com/owner/name>
  batiyao-engine add plugin --dir FOLDER [--yes] [--settings FILE] [--no-try]
  batiyao-engine plugin settings <name> [--settings FILE]
  batiyao-engine plugin update <name> [--yes --commit SHA] [--settings FILE] [--no-try]
  batiyao-engine plugin sign-in <name> [<id>]
  batiyao-engine plugin sign-out <name> [<id>]
  batiyao-engine plugin activity <name>
  batiyao-engine remove plugin-<name>

--yes adds it without asking: with --commit, the 40-character commit you looked at.
--settings is a JSON file of its settings, {"token": "..."}; - reads it from standard input.`

type pluginArgs struct {
	where    string // an address, or a plugin's name
	folder   string
	commit   string
	settings map[string]json.RawMessage
	yes      bool
	live     bool
}

var errPluginUsage = errors.New(pluginUsage)

func parsePlugin(args []string, in io.Reader) (*pluginArgs, error) {
	a := &pluginArgs{live: true}
	for len(args) > 0 {
		f := args[0]
		args = args[1:]
		switch f {
		case "--yes":
			a.yes = true
			continue
		case "--no-try":
			a.live = false
			continue
		case "--dir", "--commit", "--settings":
			if len(args) == 0 {
				return nil, fmt.Errorf("%s needs a value\n\n%w", f, errPluginUsage)
			}
			v := args[0]
			args = args[1:]
			switch f {
			case "--dir":
				a.folder = v
			case "--commit":
				a.commit = strings.ToLower(v)
			default:
				var b []byte
				var err error
				if v == "-" {
					b, err = io.ReadAll(io.LimitReader(in, 1<<20))
				} else {
					b, err = os.ReadFile(v)
				}
				if err != nil {
					return nil, err
				}
				if json.Unmarshal(b, &a.settings) != nil || a.settings == nil {
					return nil, errors.New(`the settings aren't a JSON object, like {"token": "..."}`) // and not what they hold
				}
			}
			continue
		}
		if strings.HasPrefix(f, "-") || a.where != "" {
			return nil, fmt.Errorf("unknown argument %q\n\n%w", f, errPluginUsage)
		}
		a.where = f
	}
	return a, nil
}

// pluginCLI talks with the person at the terminal.
type pluginCLI struct {
	e      *engine.Engine
	in     *bufio.Reader
	out    io.Writer
	hidden func() (string, error) // reads a line without showing it
	asks   bool                   // someone is there to answer
	open   func(string) error     // shows a page in their browser

	typing chan typed // a line being read already
}

type typed struct {
	text string
	err  error
}

// typed is the next line of in, read once whoever waits for it.
func (c *pluginCLI) typed() <-chan typed {
	if c.typing == nil {
		got := make(chan typed, 1)
		c.typing = got
		go func() {
			s, err := c.in.ReadString('\n')
			got <- typed{s, err}
		}()
	}
	return c.typing
}

func (c *pluginCLI) printf(f string, a ...any) { fmt.Fprintf(c.out, f, a...) }

func (c *pluginCLI) ask(q string) (string, error) {
	c.printf("%s", q)
	t := <-c.typed()
	c.typing = nil
	if t.err != nil && t.text == "" {
		return "", errors.New("stopped: nothing was added")
	}
	return strings.TrimSpace(t.text), nil
}

func (c *pluginCLI) yes(q string) (bool, error) {
	s, err := c.ask(q + " [y/N] ")
	s = strings.ToLower(s)
	return s == "y" || s == "yes", err
}

func (c *pluginCLI) say(s string) { c.printf("%s\n", s) }

// add is `add plugin`.
func (c *pluginCLI) add(ctx context.Context, args []string) ([]engine.ToolReport, error) {
	a, err := parsePlugin(args, c.in)
	if err != nil {
		return nil, err
	}
	if (a.where == "") == (a.folder == "") {
		return nil, errPluginUsage
	}
	if a.yes && a.folder == "" && a.commit == "" {
		return nil, errors.New("--yes needs --commit and the 40-character commit you looked at: look first with batiyao-engine add plugin " + a.where)
	}
	if err := c.someone(a); err != nil {
		return nil, err
	}
	at := a.where
	if a.commit != "" && a.folder == "" {
		p, err := plugin.ParseAddress(at)
		if err != nil {
			return nil, err
		}
		if len(a.commit) != 40 {
			return nil, errors.New("--commit takes the whole commit, 40 characters")
		}
		p.Ref = a.commit
		at = p.URL() + "/commit/" + a.commit
	}
	c.printf("Reading the plugin...\n")
	l, err := c.e.LookAtPlugin(ctx, at, a.folder)
	if err != nil {
		return nil, err
	}
	return c.agree(ctx, l, a)
}

func (c *pluginCLI) someone(a *pluginArgs) error {
	if !a.yes && !c.asks {
		return errors.New("adding a plugin asks you to agree to it: run this in a terminal, or see --yes\n\n" + pluginUsage)
	}
	return nil
}

// update is `plugin update`.
func (c *pluginCLI) update(ctx context.Context, args []string) ([]engine.ToolReport, error) {
	a, err := parsePlugin(args, c.in)
	if err != nil {
		return nil, err
	}
	if a.where == "" || a.folder != "" || a.yes != (a.commit != "") {
		return nil, errPluginUsage
	}
	if err := c.someone(a); err != nil {
		return nil, err
	}
	name := c.name(a.where)
	l, err := c.e.PluginUpdate(ctx, name)
	if err != nil {
		return nil, err
	}
	if l == nil {
		c.printf("%s is up to date.\n", name)
		return nil, nil
	}
	if a.yes && a.commit != l.Commit {
		return nil, fmt.Errorf("the newest version is now at commit %s: look at it first", l.Commit)
	}
	a.where = l.Repository
	return c.agree(ctx, l, a)
}

// agree shows a plugin, asks, and adds it.
func (c *pluginCLI) agree(ctx context.Context, l *engine.PluginLook, a *pluginArgs) ([]engine.ToolReport, error) {
	c.show(l)
	if len(l.Missing) > 0 {
		return nil, errors.New("this engine can't add it: " + l.Missing[0].Text)
	}
	c.printf("%s\n\n", l.Warning)
	if l.AgeRating == "18+" {
		c.printf("This plugin is rated 18+.\n")
		if !a.yes {
			if ok, err := c.yes("Are you 18 or over?"); err != nil || !ok {
				return nil, cmp(err, errors.New("nothing was added"))
			}
		}
	}
	given := a.settings
	if given == nil {
		given = map[string]json.RawMessage{}
	}
	if !a.yes {
		if a.live && len(l.Kinds) > 0 {
			c.printf("%s\n", engine.PluginTrial)
		}
		if ok, err := c.yes("Add " + l.DisplayName + "?"); err != nil || !ok {
			return nil, cmp(err, errors.New("nothing was added"))
		}
		if err := c.askSettings(l.Settings, given, false); err != nil {
			return nil, err
		}
	}
	plan, err := c.e.PlanPlugin(ctx, engine.PluginAdd{Address: a.where, Folder: a.folder, Commit: l.Commit, Agree: l.Agree, Settings: given})
	if err != nil {
		return nil, err
	}
	if !a.yes {
		plan.SignIn = c.signIn
	}
	reports, err := plan.Add(ctx, a.live, c.say)
	if err == nil && len(l.Kinds) == 0 {
		c.printf("%s is added. It offers nothing to Batiyao.\n", l.DisplayName)
	}
	if err == nil {
		for _, p := range c.e.Plugins() {
			for _, s := range p.SignIns {
				if p.Name == l.Name && !s.SignedIn {
					c.printf("You aren't signed in to %s: batiyao-engine plugin sign-in %s %s\n", s.Site, p.Name, s.ID)
				}
			}
		}
	}
	return reports, err
}

// siteText is where a person signs in, and the other site that completes it.
func siteText(site, by string) string {
	if by == "" {
		return site
	}
	return site + " (completed by " + by + ")"
}

// signIn has the person sign in to a service in their own browser, here or
// on another computer.
func (c *pluginCLI) signIn(ctx context.Context, f *plugin.SignInFlow) error {
	c.printf("\n%s, at %s. It is used only with %s.\n", f.Title, siteText(f.Site(), f.CompletedBy()), hostsText(f.SentTo))
	s, err := c.ask("Press Enter to open your browser, or type s to go on without it: ")
	if err != nil {
		return err
	}
	if strings.EqualFold(s, "s") {
		return plugin.ErrSkipped
	}
	if c.open == nil || c.open(f.URL) != nil {
		c.printf("No browser opened here.")
	}
	c.printf("\nOpen this page yourself if it didn't:\n\n  %s\n\nIf that browser is on another computer, choose \"Copy the address\" on the last page and paste it here.\nWaiting for you to sign in...\n", f.URL)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	over := make(chan error, 1)
	go func() { over <- f.Wait(ctx) }()
	in := c.typed()
	for {
		select {
		case err := <-over:
			if err == nil {
				c.printf("Signed in to %s.\n", f.Site())
			}
			return err
		case t := <-in:
			c.typing = nil
			if t.err != nil {
				in = nil // nothing more will be typed
			}
			if t.text = strings.TrimSpace(t.text); t.text != "" {
				if err := f.Paste(ctx, t.text); errors.Is(err, plugin.ErrNotThisSignIn) {
					c.printf("That isn't the address of the last page of this sign-in: copy the whole of it.\n")
				}
			}
			if in != nil {
				in = c.typed()
			}
		}
	}
}

// here is a plugin on this computer, by its name as commands take it, and
// the sign-ins a command is about.
func (c *pluginCLI) here(args []string) (*engine.PluginInfo, []engine.PluginSignIn, error) {
	if len(args) == 0 || len(args) > 2 || strings.HasPrefix(args[0], "-") {
		return nil, nil, errPluginUsage
	}
	name := c.name(args[0])
	for _, p := range c.e.Plugins() {
		if p.Name != name {
			continue
		}
		if p.Problem != "" {
			return nil, nil, errors.New(p.Problem)
		}
		var ids []string
		var list []engine.PluginSignIn
		for _, s := range p.SignIns {
			ids = append(ids, s.ID)
			if len(args) == 1 || s.ID == args[1] {
				list = append(list, s)
			}
		}
		if len(args) == 2 && len(list) == 0 {
			return nil, nil, fmt.Errorf("%s has no sign-in %q (it has: %s)", p.DisplayName, args[1], cmpText(strings.Join(ids, ", "), "none"))
		}
		return &p, list, nil
	}
	return nil, nil, fmt.Errorf("%w: %q (batiyao-engine list)", engine.ErrNoPlugin, name)
}

func cmpText(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// signInAgain is `plugin sign-in`.
func (c *pluginCLI) signInAgain(ctx context.Context, args []string) error {
	p, list, err := c.here(args)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		c.printf("%s signs you in to nothing.\n", p.DisplayName)
		return nil
	}
	if !c.asks {
		return errors.New("signing in needs you: run this in a terminal")
	}
	for _, s := range list {
		f, err := c.e.PluginSignIn(p.Name, s.ID)
		if err != nil {
			return err
		}
		err = c.signIn(ctx, f)
		f.Close()
		if err != nil && !errors.Is(err, plugin.ErrSkipped) {
			return fmt.Errorf("not signed in: %w", err)
		}
	}
	return nil
}

// signOut is `plugin sign-out`.
func (c *pluginCLI) signOut(args []string) error {
	p, list, err := c.here(args)
	if err != nil {
		return err
	}
	for _, s := range list {
		if err := c.e.PluginSignOut(p.Name, s.ID); err != nil {
			return err
		}
		c.printf("Signed out of %s.\n", s.Site)
	}
	return nil
}

// activity is `plugin activity`: what it tried to reach.
func (c *pluginCLI) activity(args []string) error {
	if len(args) != 1 {
		return errPluginUsage
	}
	p, _, err := c.here(args)
	if err != nil {
		return err
	}
	list, err := c.e.PluginActivity(p.Name)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		c.printf("%s hasn't tried to reach anything yet.\n", p.DisplayName)
	}
	for _, a := range list {
		c.printf("%s  %-9s  %s", a.At.Local().Format("2006-01-02 15:04:05"), a.Kind, plugin.Clean(a.Host))
		if a.Sent+a.Received > 0 {
			c.printf("  sent %d, received %d bytes", a.Sent, a.Received)
		}
		if a.Note != "" {
			c.printf("  (%s)", plugin.Clean(a.Note))
		}
		if !a.Allowed {
			c.printf("  REFUSED: %s", plugin.Clean(a.Refused))
		}
		c.printf("\n")
	}
	return nil
}

func cmp(err, or error) error {
	if err != nil {
		return err
	}
	return or
}

func hostsText(origins []string) string {
	var out []string
	for _, o := range origins {
		_, h, _ := strings.Cut(o, "://")
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return strings.Join(out, ", ")
}

func (c *pluginCLI) kinds(l *engine.PluginLook) {
	for _, k := range l.Kinds {
		c.printf("  %-20s with %s  [%s]\n", k.Kind, k.Model, hostLabel(strings.TrimPrefix(k.Host, "local")))
	}
}

func (c *pluginCLI) show(l *engine.PluginLook) {
	c.printf("\n%s %s\n%s\n\n", l.DisplayName, l.Version, l.Description)
	by := l.Author
	if l.AuthorURL != "" {
		by += " (" + l.AuthorURL + ")"
	}
	c.printf("By:              %s\n", by)
	at := l.Repository
	if l.Tag != "" {
		at += " at " + l.Tag
	}
	c.printf("From:            %s\nCommit:          %s\n", at, l.Commit)
	if l.License != "" {
		c.printf("Licence:         %s\n", l.License)
	}
	c.printf("Privacy policy:  %s\nAge rating:      %s\n", l.PrivacyPolicy, l.AgeRating)
	const newer = "something this version of the engine can't offer on a computer yet"
	switch {
	case len(l.Kinds) > 0:
		c.printf("\nIt can make:\n")
		c.kinds(l)
		if len(l.Unknown) > 0 {
			c.printf("  and %s (%s)\n", newer, strings.Join(l.Unknown, ", "))
		}
	case len(l.Unknown) > 0:
		c.printf("\nIt can make %s (%s).\n", newer, strings.Join(l.Unknown, ", "))
	default:
		c.printf("\nIt offers nothing to Batiyao: none of its tools is marked with a capability.\n")
	}
	if len(l.Tools) > 0 {
		c.printf("\nIts other tools, which nothing uses on a computer yet:\n")
		for _, t := range l.Tools {
			c.printf("  %-20s %s\n", t.Name, map[string]string{"reads": "read-only", "changes": "changes things", "deletes": "deletes"}[t.Does])
		}
	}
	if len(l.Hosts) == 0 {
		c.printf("\nIt contacts nothing.\n")
	} else {
		c.printf("\nIt contacts only:\n")
		for _, h := range l.Hosts {
			c.printf("  %s", strings.TrimPrefix(h.Origin, "https://"))
			if h.Purpose != "" {
				c.printf("  %s", h.Purpose)
			}
			c.printf("\n")
		}
	}
	if len(l.Settings) > 0 {
		c.printf("\nIt asks for:\n")
		for _, s := range l.Settings {
			var notes []string
			if s.Required {
				notes = append(notes, "needed")
			}
			if s.Sensitive {
				notes = append(notes, "secret: kept on this computer, sent only to "+hostsText(s.SentTo))
			}
			c.printf("  %s", s.Title)
			if len(notes) > 0 {
				c.printf(" (%s)", strings.Join(notes, "; "))
			}
			c.printf("\n")
		}
	}
	if len(l.SignIns) > 0 {
		c.printf("\nIt signs you in, in your own browser:\n")
		for _, s := range l.SignIns {
			c.printf("  %s at %s; used only with %s", s.Title, siteText(s.Site, s.CompletedBy), hostsText(s.SentTo))
			if s.SignedIn {
				c.printf(" (signed in)")
			}
			c.printf("\n")
		}
	}
	if l.Storage {
		c.printf("\nIt keeps a little data of its own on this computer.\n")
	}
	if l.Installed != nil {
		c.printf("\nYou have version %s.", l.Installed.Version)
		if len(l.Changes) == 0 {
			c.printf(" It asks for nothing new.")
		} else {
			c.printf(" What changes:")
			for _, x := range l.Changes {
				c.printf("\n  %s", x)
			}
		}
		c.printf("\n")
	}
	c.printf("\n")
}

// askSettings asks for each setting: Enter keeps what is there, a dash
// clears it. all asks also for those that have a value.
func (c *pluginCLI) askSettings(list []engine.PluginSetting, given map[string]json.RawMessage, all bool) error {
	for _, s := range list {
		if given[s.Key] != nil || (s.Set && !all) {
			continue
		}
		q := s.Title
		if s.Description != "" {
			q += "\n  " + s.Description + "\n "
		}
		has := s.Set || s.Default != nil
		switch {
		case s.Set && s.Sensitive:
			q += " (Enter keeps the one you gave)"
		case s.Set:
			q += fmt.Sprintf(" (Enter keeps %s)", plugin.Clean(string(s.Value)))
		case s.Default != nil:
			q += fmt.Sprintf(" (Enter for %s)", plugin.Clean(string(s.Default)))
		case !s.Required:
			q += " (optional)"
		}
		if s.Type == "boolean" {
			q += " [true/false]"
		}
		for {
			var text string
			var err error
			if s.Sensitive {
				c.printf("%s: ", q)
				text, err = c.hidden()
				c.printf("\n")
			} else {
				text, err = c.ask(q + ": ")
			}
			if err != nil {
				return err
			}
			text = strings.TrimSpace(text)
			if text == "" {
				if s.Required && !has {
					c.printf("It needs this one.\n")
					continue
				}
				break
			}
			if text == "-" && s.Set {
				given[s.Key] = json.RawMessage("null")
				break
			}
			v := json.RawMessage(text)
			if s.Type == "string" {
				v, _ = json.Marshal(text)
			}
			if v, err = s.Check(v); err != nil {
				c.printf("That isn't a %s.\n", s.Type)
				continue
			}
			given[s.Key] = v
			break
		}
	}
	return nil
}

// name is the plugin somebody means: they may give its own name or, with
// plugin- before it, its server's. A plugin's own name can begin so too.
func (c *pluginCLI) name(s string) string {
	for _, p := range c.e.Plugins() {
		if p.Name == s {
			return s
		}
	}
	return strings.TrimPrefix(s, plugin.ServerPrefix)
}

// settings is `plugin settings`.
func (c *pluginCLI) settings(args []string) error {
	a, err := parsePlugin(args, c.in)
	if err != nil {
		return err
	}
	if a.where == "" || a.folder != "" || a.commit != "" {
		return errPluginUsage
	}
	name := c.name(a.where)
	i := slices.IndexFunc(c.e.Plugins(), func(p engine.PluginInfo) bool { return p.Name == name })
	if i < 0 {
		return fmt.Errorf("%w: %q (batiyao-engine list)", engine.ErrNoPlugin, name)
	}
	p := c.e.Plugins()[i]
	if p.Problem != "" {
		return errors.New(p.Problem)
	}
	if len(p.Settings) == 0 {
		c.printf("%s has no settings.\n", p.DisplayName)
		return nil
	}
	given := a.settings
	if given == nil {
		if !c.asks {
			return errors.New("run this in a terminal, or give --settings\n\n" + pluginUsage)
		}
		given = map[string]json.RawMessage{}
		if err := c.askSettings(p.Settings, given, true); err != nil {
			return errors.New("stopped: nothing changed")
		}
	}
	if _, err := c.e.SetPlugin(name, given); err != nil {
		return err
	}
	c.printf("Saved. %s uses them from its next request.\n", p.DisplayName)
	return nil
}

// pluginNotes says, in list, what each plugin's server is.
func pluginNotes(e *engine.Engine) map[string]string {
	out := map[string]string{}
	for _, p := range e.Plugins() {
		s := "plugin " + p.Version + " from " + p.Repository
		switch {
		case p.Problem != "":
			s = "plugin: " + p.Problem
		case p.Newer != nil:
			s += "  (version " + p.Newer.Version + " is ready: batiyao-engine plugin update " + p.Name + ")"
		}
		out[p.Server] = s
	}
	return out
}

// tendPlugins deletes versions no longer used and asks GitHub for newer
// ones, now and every hour (each plugin at most every 6), while the engine
// runs. A new version is only told of: adding it is the person's decision.
func tendPlugins(ctx context.Context, home string) {
	for {
		if e, err := engine.Open(home); err == nil {
			e.RefreshPluginLimits(ctx)
			e.SweepPlugins()
			e.CheckPluginVersions(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// --- the control API ---

func failPlugin(w http.ResponseWriter, err error) {
	var p *engine.PluginError
	code, name := 500, ""
	switch {
	case errors.As(err, &p):
		name = p.Code
		code = map[string]int{"ADDRESS": 400, "SETTING": 400, "NOT_FOUND": 404, "TAKEN": 409, "CHANGED": 409}[p.Code]
		if code == 0 {
			code = 422
		}
	case errors.Is(err, engine.ErrNoPlugin):
		code, name = 404, "NOT_FOUND"
	}
	out := map[string]string{"error": err.Error()}
	if name != "" {
		out["code"] = name
	}
	writeJSON(w, code, out)
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		fail(w, 400, "not the JSON this takes") // not the reason: it could quote a secret
		return false
	}
	return true
}

func (c *control) lookAtPlugin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Address string `json:"address"`
	}
	if !readBody(w, r, &in) {
		return
	}
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	l, err := e.LookAtPlugin(r.Context(), in.Address, "")
	if err != nil {
		failPlugin(w, err)
		return
	}
	writeJSON(w, 200, l)
}

type pluginBody struct {
	Address  string                     `json:"address"`
	Commit   string                     `json:"commit"`
	Agree    string                     `json:"agree"`
	Settings map[string]json.RawMessage `json:"settings"`
	Try      *bool                      `json:"try"`
}

func (c *control) addPlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginBody
	if readBody(w, r, &in) {
		c.putPlugin(w, r, in, "")
	}
}

// updatePlugin adds the version a person agreed to in place of the one here.
func (c *control) updatePlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginBody
	if readBody(w, r, &in) {
		c.putPlugin(w, r, in, r.PathValue("name"))
	}
}

func (c *control) putPlugin(w http.ResponseWriter, r *http.Request, in pluginBody, update string) {
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if update != "" {
		i := slices.IndexFunc(e.Plugins(), func(p engine.PluginInfo) bool { return p.Name == update })
		if i < 0 {
			failPlugin(w, fmt.Errorf("%w: %q", engine.ErrNoPlugin, update))
			return
		}
		in.Address = e.Plugins()[i].Repository
	}
	plan, err := e.PlanPlugin(r.Context(), engine.PluginAdd{Address: in.Address, Commit: in.Commit, Agree: in.Agree, Settings: in.Settings})
	if err != nil {
		failPlugin(w, err)
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	plan.SignIn = func(ctx context.Context, f *plugin.SignInFlow) error {
		c.ops.Unlock() // the person may take minutes; Add looks at the engine's setup again after
		defer c.ops.Lock()
		return c.signIn(ctx, s, f)
	}
	reports, err := plan.Add(r.Context(), in.Try == nil || *in.Try, s.say)
	s.done(reports, err)
}

// signIn tells the app of a sign-in's page and waits for the person: they
// come back to this engine, or the app hands over the address they ended on.
func (c *control) signIn(ctx context.Context, s *sse, f *plugin.SignInFlow) error {
	flow := rand.Text()
	c.flows.Store(flow, f)
	defer c.flows.Delete(flow)
	page := map[string]any{"flow": flow, "id": f.ID, "title": f.Title, "site": f.Site(), "sent_to": f.SentTo, "url": f.URL, "expires_at": f.Expires}
	if by := f.CompletedBy(); by != "" {
		page["completed_by"] = by
	}
	s.event("sign_in", page)
	err := f.Wait(ctx)
	if err == nil {
		s.event("signed_in", map[string]any{"flow": flow, "id": f.ID})
	}
	return err
}

// signInPlugin signs in to one of the services of a plugin here.
func (c *control) signInPlugin(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	f, err := e.PluginSignIn(r.PathValue("name"), r.PathValue("id"))
	if err != nil {
		failPlugin(w, err)
		return
	}
	defer f.Close()
	s, ok := newSSE(w)
	if !ok {
		return
	}
	s.done(nil, c.signIn(r.Context(), s, f))
}

func (c *control) signOutPlugin(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if err := e.PluginSignOut(r.PathValue("name"), r.PathValue("id")); err != nil {
		failPlugin(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"signed_in": false})
}

// finishSignIn takes the address of the page a sign-in ended on, from a
// browser that couldn't reach this engine.
func (c *control) finishSignIn(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Address string `json:"address"`
	}
	if !readBody(w, r, &in) {
		return
	}
	f, ok := c.flows.Load(r.PathValue("flow"))
	if !ok {
		failPlugin(w, &engine.PluginError{Code: "NOT_FOUND", Text: "that sign-in is over: begin again"})
		return
	}
	if err := f.(*plugin.SignInFlow).Paste(r.Context(), in.Address); errors.Is(err, plugin.ErrNotThisSignIn) {
		failPlugin(w, &engine.PluginError{Code: "ADDRESS", Text: "that isn't the address of the last page of this sign-in"})
	} else {
		writeJSON(w, 200, map[string]any{"signed_in": err == nil}) // the stream says why not
	}
}

// skipSignIn goes on without one.
func (c *control) skipSignIn(w http.ResponseWriter, r *http.Request) {
	if f, ok := c.flows.Load(r.PathValue("flow")); ok {
		f.(*plugin.SignInFlow).Skip()
	}
	writeJSON(w, 200, map[string]any{"signed_in": false})
}

// pluginActivity is what a plugin tried to reach.
func (c *control) pluginActivity(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	list, err := e.PluginActivity(r.PathValue("name"))
	if err != nil {
		failPlugin(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"activity": list})
}

func (c *control) plugins(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"plugins": e.Plugins()})
}

func (c *control) setPlugin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if !readBody(w, r, &in) {
		return
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	p, err := e.SetPlugin(r.PathValue("name"), in.Settings)
	if err != nil {
		failPlugin(w, err)
		return
	}
	writeJSON(w, 200, p)
}

// pluginUpdate looks at a newer version of a plugin: {"update": null} when
// the one here is the newest.
func (c *control) pluginUpdate(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	l, err := e.PluginUpdate(r.Context(), r.PathValue("name"))
	if err != nil {
		failPlugin(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"update": l})
}
