package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
	"github.com/batiyao-app/AI-Engine/adapters/plugin/plugintest"
)

func sayTo(lines *[]string) func(string) {
	var mu sync.Mutex // what the plugin prints comes from another goroutine
	return func(s string) { mu.Lock(); defer mu.Unlock(); *lines = append(*lines, s) }
}

func settings(s string) (m map[string]json.RawMessage) {
	_ = json.Unmarshal([]byte(s), &m)
	return m
}

func setting(l []PluginSetting, key string) PluginSetting {
	return l[slices.IndexFunc(l, func(s PluginSetting) bool { return s.Key == key })]
}

func openPlugins(t *testing.T) *Engine {
	t.Helper()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func lookAt(t *testing.T, e *Engine) *PluginLook {
	t.Helper()
	l, err := e.LookAtPlugin(context.Background(), plugintest.Address, "")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func addPlugin(t *testing.T, e *Engine, l *PluginLook, conf string, say func(string)) ([]ToolReport, error) {
	t.Helper()
	plan, err := e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(conf)})
	if err != nil {
		t.Fatal(err)
	}
	return plan.Add(context.Background(), true, say)
}

// kept is every file under home/plugins but the sandbox's compiled form. A
// removed plugin's lock goes with its last process, which may still be ending.
func kept(t *testing.T, home string) (out []string) {
	t.Helper()
	root := filepath.Join(home, "plugins")
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		locks, _ := filepath.Glob(filepath.Join(root, ".locks", "*"))
		if !slices.ContainsFunc(locks, func(p string) bool {
			_, err := os.Stat(plugin.Folder(home, filepath.Base(p)))
			return err != nil
		}) {
			break
		}
	}
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && p == filepath.Join(root, ".locks") {
			return nil
		}
		if err == nil && p == filepath.Join(root, ".cache") {
			return filepath.SkipDir
		}
		if err == nil && p != root {
			r, _ := filepath.Rel(root, p)
			out = append(out, r)
		}
		return nil
	})
	return out
}

func ask(t *testing.T, e *Engine, tool string) string {
	t.Helper()
	i := slices.IndexFunc(e.cfg.Tools, func(x EnrolledTool) bool { return x.Name == tool })
	if i < 0 {
		t.Fatalf("no tool %s in %+v", tool, e.cfg.Tools)
	}
	raw, err := e.runTool(context.Background(), e.cfg.Tools[i], json.RawMessage(`{"prompt":"private words"}`))
	if err != nil {
		t.Fatal(err)
	}
	return textOf(t, raw)
}

func TestPlugin(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	l := lookAt(t, e)
	if l.Server != "plugin-echo" || l.Tag != "v1.0.0" || l.Commit != g.Commit || l.Warning != PluginWarning || l.Installed != nil ||
		len(l.Kinds) != 1 || l.Kinds[0] != (plugin.Kind{Kind: "text.generate", Model: "acme/echo", Host: "external:acme", Tool: "write"}) ||
		len(l.Hosts) != 1 || l.Hosts[0].Purpose != "Writes the text." || !strings.HasPrefix(l.Icon, "data:image/png;base64,") || len(l.Settings) != 2 || l.Settings[0].Set {
		t.Fatalf("%+v", l)
	}
	if left := kept(t, e.home); len(left) != 0 {
		t.Errorf("a look left %v", left)
	}
	if len(e.cfg.Servers) != 0 {
		t.Error("a look added it")
	}

	var said []string
	reports, err := addPlugin(t, e, l, `{"token":"s3cret"}`, sayTo(&said))
	if err != nil || len(reports) != 1 || !reports[0].OK {
		t.Fatalf("%+v %v\n%s", reports, err, strings.Join(said, "\n"))
	}
	all := strings.Join(said, "\n")
	if strings.Count(all, "prompt:") != 1 || strings.Contains(all, "\x1b") || !strings.Contains(all, PluginTrial) || strings.Contains(all, "s3cret") {
		t.Errorf("said:\n%s", all)
	}
	// A restart later it is there, and each request is a process of its own
	// that keeps only its storage.
	if e, err = Open(e.home); err != nil {
		t.Fatal(err)
	}
	if a, b := ask(t, e, "write"), ask(t, e, "write"); a != "1.0.0 call 2 token s3cret" || b != "1.0.0 call 3 token s3cret" {
		t.Error(a, b)
	}
	if !e.IsPlugin("plugin-echo") || !sessionPerCall(e.cfg.Servers[0], nil) || e.Capacity() != 1 {
		t.Error("not run as a plugin")
	}
	b, _ := json.Marshal(e.cfg)
	if strings.Contains(string(b), "s3cret") {
		t.Error("the config holds its settings")
	}
	ps := e.Plugins()
	if len(ps) != 1 || ps[0].Version != "1.0.0" || !setting(ps[0].Settings, "token").Set || setting(ps[0].Settings, "token").Value != nil || setting(ps[0].Settings, "mode").Set || ps[0].Newer != nil || ps[0].Problem != "" {
		t.Errorf("%+v", ps)
	}
	b, _ = json.Marshal(ps)
	if strings.Contains(string(b), "s3cret") {
		t.Error("the list gives a secret back")
	}

	// New settings reach the next request; the kinds stay those agreed to.
	if _, err := e.SetPlugin("echo", settings(`{"token":"other","mode":"more"}`)); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, e, "write"); !strings.HasSuffix(got, "token other") {
		t.Error(got)
	}
	if _, err := e.SetPlugin("echo", settings(`{"token":null}`)); err == nil {
		t.Error("cleared a needed setting")
	}
	if _, err := e.SetPlugin("none", nil); !errors.Is(err, ErrNoPlugin) {
		t.Error(err)
	}
	srv, _ := e.server("plugin-echo")
	raw, err := callOnce(context.Background(), srv, "chat_only", json.RawMessage(`{"prompt":"x"}`))
	if err != nil || !strings.Contains(string(raw), "no tool chat_only") {
		t.Errorf("a tool nobody agreed to ran: %s %v", raw, err)
	}
	// Someone else's server can't take its name.
	if _, err := e.Add(context.Background(), MCPServer{Name: "plugin-echo", URL: "http://127.0.0.1:1/mcp"}, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "is a plugin") {
		t.Error(err)
	}

	if err := e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	if left := kept(t, e.home); len(left) != 0 || len(e.cfg.Servers) != 0 || len(e.cfg.Tools) != 0 {
		t.Errorf("removing left %v %+v", left, e.cfg)
	}
}

// GitHub answers its API only 60 times an hour to a network: adding what was
// just looked at doesn't use it again.
func TestPluginAsksOnce(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	l := lookAt(t, e)
	g.Full = true
	if _, err := addPlugin(t, e, l, `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if ps := e.Plugins(); len(ps) != 1 || ps[0].Tag != l.Tag || ps[0].Pinned {
		t.Errorf("%+v", ps)
	}
	// Only for that address, and only that commit.
	for _, a := range []PluginAdd{
		{Address: plugintest.Address + "/tree/" + l.Commit, Commit: l.Commit, Agree: l.Agree},
		{Address: plugintest.Address, Commit: strings.Repeat("9", 40), Agree: l.Agree},
	} {
		if _, err := e.PlanPlugin(context.Background(), a); err == nil || !strings.Contains(err.Error(), "try again in 20 minutes") {
			t.Error(err)
		}
	}
}

func TestPluginAgree(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	l := lookAt(t, e)
	try := func(a PluginAdd) string {
		_, err := e.PlanPlugin(context.Background(), a)
		var p *PluginError
		if !errors.As(err, &p) {
			return ""
		}
		return p.Code
	}
	good := PluginAdd{Address: plugintest.Address, Commit: l.Commit, Agree: l.Agree, Settings: settings(`{"token":"a"}`)}
	for want, edit := range map[string]func(*PluginAdd){
		"ADDRESS":   func(a *PluginAdd) { a.Address = "https://example.com/a/b" },
		"NOT_FOUND": func(a *PluginAdd) { a.Commit = strings.Repeat("9", 40) },
		"SETTING":   func(a *PluginAdd) { a.Settings = nil },
		"CHANGED":   func(a *PluginAdd) { a.Agree = "x.y" },
	} {
		a := good
		edit(&a)
		if got := try(a); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	// The page changed under the same commit, or was never shown.
	for _, a := range []PluginAdd{{Address: good.Address, Agree: good.Agree}, {Address: good.Address, Commit: good.Commit}, {Address: good.Address, Commit: good.Commit, Agree: good.Agree[1:]}} {
		if got := try(a); got != "CHANGED" {
			t.Errorf("%+v: %s", a, got)
		}
	}
	old := g.Files["index.js"]
	g.Files["index.js"] = append([]byte("// other\n"), old...)
	if got := try(good); got != "CHANGED" {
		t.Error("other code was taken: ", got)
	}
	g.Files["index.js"] = old
	// A newer release came out meanwhile: what was agreed to is added.
	g.Publish("2.0.0", nil)
	if reports, err := addPlugin(t, e, l, `{"token":"a"}`, func(string) {}); err != nil || len(reports) != 1 || e.Plugins()[0].Version != "1.0.0" {
		t.Error(reports, err)
	}
	if len(kept(t, e.home)) == 0 {
		t.Error("nothing kept")
	}
}

// A plugin with nothing for Batiyao is added once it starts, without a
// request; one marked with what this engine doesn't know yet says so.
func TestPluginWithoutKinds(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	bare := func(m map[string]any) {
		later := plugintest.Tool("later", "acme/echo")
		later["_meta"].(map[string]any)["batiyao/kind"] = "smell.generate"
		m["tools"] = []any{plugintest.Tool("write", ""), later}
	}
	g.Publish("1.1.0", bare)
	good := g.Files["index.js"]
	g.Files["index.js"] = []byte("throw new Error('\x1b[2Jno')")
	l := lookAt(t, e) // which runs nothing
	if len(l.Kinds) != 0 || !slices.Equal(l.Unknown, []string{"smell.generate"}) {
		t.Fatalf("%+v", l)
	}
	if _, err := addPlugin(t, e, l, `{"token":"a"}`, func(string) {}); err == nil || !strings.Contains(err.Error(), "didn't start") || !strings.Contains(err.Error(), "[2Jno") || strings.Contains(err.Error(), "\x1b") {
		t.Error(err)
	}
	if left := kept(t, e.home); len(left) != 0 || len(e.cfg.Servers) != 0 {
		t.Errorf("it left %v", left)
	}
	g.Files["index.js"] = good
	var said []string
	reports, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, sayTo(&said))
	if err != nil || len(reports) != 0 || strings.Contains(strings.Join(said, "\n"), "Try") {
		t.Fatal(reports, err, said)
	}
	if e, err = Open(e.home); err != nil {
		t.Fatal(err)
	}
	if p := e.Plugins(); len(p) != 1 || p[0].Kinds == nil || len(p[0].Kinds) != 0 || p[0].Problem != "" || len(e.cfg.Tools) != 0 {
		t.Errorf("%+v", p)
	}
	// An update brings one.
	g.Publish("1.2.0", plugintest.More)
	l, err = e.PluginUpdate(context.Background(), "echo")
	if err != nil || len(l.Kinds) != 2 {
		t.Fatal(l, err)
	}
	if reports, err := addPlugin(t, e, l, `{}`, func(string) {}); err != nil || len(reports) != 2 || len(e.cfg.Tools) != 2 {
		t.Fatal(reports, err)
	}
	if err := e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	if left := kept(t, e.home); len(left) != 0 {
		t.Errorf("removing left %v", left)
	}
}

// A plugin has one request at a time, also across processes: here the one
// that waits keeps what the one before it stored.
func TestPluginOneAtATime(t *testing.T) {
	g := plugintest.Start(t)
	g.Files["index.js"] = bytes.Replace(g.Files["index.js"], []byte("await storage.set('n', String(n));"), []byte("await new Promise((r) => setTimeout(r, 300)); await storage.set('n', String(n));"), 1)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	other, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 4)
	for _, e := range []*Engine{e, other, e, other} {
		go func() {
			raw, err := e.runTool(context.Background(), e.cfg.Tools[0], json.RawMessage(`{"prompt":"x"}`))
			got <- fmt.Sprint(string(raw), err)
		}()
	}
	all := ""
	for range 4 {
		all += <-got
	}
	for _, n := range []string{"2", "3", "4", "5"} {
		if !strings.Contains(all, "call "+n+" ") {
			t.Errorf("no call %s in %s", n, all)
		}
	}
	// One that can't wait any longer says so, and leaves the queue.
	free, err := lockPlugin(context.Background(), e.home, "echo")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := e.runTool(ctx, e.cfg.Tools[0], json.RawMessage(`{"prompt":"x"}`)); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	free()
	if got := ask(t, e, "write"); !strings.Contains(got, "call 6 ") {
		t.Error(got)
	}
}

func TestPluginLeavesNothing(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	l := lookAt(t, e)
	clean := func(what string) {
		t.Helper()
		if left := kept(t, e.home); len(left) != 0 || len(e.cfg.Servers) != 0 {
			t.Errorf("%s left %v", what, left)
		}
	}
	reports, err := addPlugin(t, e, l, `{"token":"a","mode":"broken"}`, func(string) {})
	if err != nil || len(reports) != 1 || reports[0].OK {
		t.Fatal(reports, err)
	}
	clean("a tool that fails")

	plan, err := e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(`{"token":"a"}`)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := plan.Add(ctx, true, func(s string) {
		if strings.HasPrefix(s, "Trying write") {
			cancel()
		}
	}); err == nil {
		t.Error("stopped, and no error")
	}
	clean("an add that was stopped")

	// Signed in, and then its tool fails: the sign-in goes too.
	plugintest.StartService(t)
	g.Publish("1.1.0", plugintest.SignIn)
	l = lookAt(t, e)
	plan, err = e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(`{"token":"a","mode":"broken"}`)})
	if err != nil {
		t.Fatal(err)
	}
	plan.SignIn = signInWith("good")
	if reports, err := plan.Add(context.Background(), true, func(string) {}); err != nil || len(reports) != 1 || reports[0].OK {
		t.Error(reports, err)
	}
	clean("a tool that fails, signed in")
	plan.SignIn = signInWith("")
	if _, err := plan.Add(context.Background(), true, func(string) {}); err == nil || !strings.Contains(err.Error(), "you aren't signed in to accounts.example.net, so nothing was added: you chose not to allow it") {
		t.Error(err)
	}
	clean("a sign-in that was refused")

	g.Publish("1.2.0", func(m map[string]any) { m["batiyao_plugin"] = "1.9" })
	var p *PluginError
	if _, err := e.LookAtPlugin(context.Background(), plugintest.Address, ""); !errors.As(err, &p) {
		t.Error(err)
	}
	clean("one this engine can't run")
}

// signInWith is a person who comes back with this code, or refuses.
func signInWith(code string) func(context.Context, *plugin.SignInFlow) error {
	return func(ctx context.Context, f *plugin.SignInFlow) error {
		_ = f.Paste(ctx, plugintest.Back(f.URL, code))
		return f.Wait(ctx)
	}
}

func TestPluginSignIn(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	l := lookAt(t, e)
	if len(l.SignIns) != 1 || l.SignIns[0].SignedIn || l.SignIns[0].Site != "accounts.example.net" || len(l.Missing) != 0 {
		t.Fatalf("%+v", l.SignIns)
	}
	if len(l.Tools) != 1 || l.Tools[0] != (PluginTool{"chat_only", "Writes.", "reads"}) {
		t.Errorf("%+v", l.Tools)
	}
	add := func(l *PluginLook, in func(context.Context, *plugin.SignInFlow) error) {
		t.Helper()
		plan, err := e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(`{"token":"a"}`)})
		if err != nil {
			t.Fatal(err)
		}
		plan.SignIn = in
		if reports, err := plan.Add(context.Background(), true, func(string) {}); err != nil || !reports[0].OK {
			t.Fatal(reports, err)
		}
	}
	is := func(want bool) {
		t.Helper()
		if s := e.Plugins()[0].SignIns; len(s) != 1 || s[0].SignedIn != want {
			t.Errorf("%+v, want %v", s, want)
		}
		if got := ask(t, e, "write"); !strings.Contains(got, "call") {
			t.Error(got)
		}
	}
	// Without signing in, then later.
	add(l, func(context.Context, *plugin.SignInFlow) error { return plugin.ErrSkipped })
	is(false)
	for _, name := range []string{"none", "echo"} {
		var p *PluginError
		if _, err := e.PluginSignIn(name, "nope"); !errors.Is(err, ErrNoPlugin) && (!errors.As(err, &p) || p.Code != "NOT_FOUND") {
			t.Error(err)
		}
	}
	f, err := e.PluginSignIn("echo", "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := signInWith("good")(context.Background(), f); err != nil {
		t.Error(err)
	}
	f.Close()
	is(true)

	// An update keeps it, unless its sign-in changed.
	g.Publish("1.2.0", plugintest.SignIn)
	l = lookAt(t, e)
	add(l, func(context.Context, *plugin.SignInFlow) error { t.Error("asked again"); return nil })
	is(true)
	g.Publish("1.3.0", func(m map[string]any) {
		plugintest.SignIn(m)
		m["sign_in"].([]any)[0].(map[string]any)["scopes"] = []any{"write", "delete"}
	})
	l, err = e.PluginUpdate(context.Background(), "echo")
	if err != nil || l.SignIns[0].SignedIn || !slices.Contains(l.Changes, "Its sign-in changed, so you sign in again: at accounts.example.net (Sign in to Acme, completed by example.com), used only with api.acme.com") {
		t.Fatalf("%v %+v", err, l)
	}
	plan, err := e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree})
	if err != nil {
		t.Fatal(err)
	}
	plan.SignIn = signInWith("bad")
	if _, err := plan.Add(context.Background(), true, func(string) {}); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Error(err)
	}
	is(true) // the old version is as it was
	add(l, signInWith("good"))
	is(true)
	list, err := e.PluginActivity("echo")
	if b, _ := json.Marshal(list); err != nil || len(list) < 3 || list[0].Note != "signed in" || strings.Contains(string(b), "t0ken") {
		t.Errorf("%v %s", err, b)
	}
	if err := e.PluginSignOut("echo", "acme"); err != nil {
		t.Error(err)
	}
	is(false)
	if err := e.RemovePlugin("plugin-echo"); err != nil || len(kept(t, e.home)) != 0 {
		t.Error(err, kept(t, e.home))
	}
	if _, err := e.PluginActivity("echo"); !errors.Is(err, ErrNoPlugin) {
		t.Error(err)
	}
}

func TestPluginLimits(t *testing.T) {
	asked, answer := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ai/limits/plugins" {
			t.Error(r.URL)
		}
		asked++
		fmt.Fprint(w, answer)
	}))
	defer srv.Close()
	e := openPlugins(t)
	e.cfg.Server = srv.URL
	e.RefreshPluginLimits(context.Background())
	if len(kept(t, e.home)) != 0 || asked != 1 {
		t.Error("an answer that isn't limits was kept")
	}
	answer = `{"plugin_call_seconds":61,"plugin_fetch_concurrent":100000}`
	e.RefreshPluginLimits(context.Background())
	e.RefreshPluginLimits(context.Background())
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
	b, _ := os.ReadFile(filepath.Join(e.home, "plugins", "limits.json"))
	if !strings.Contains(string(b), `"plugin_call_seconds": 61`) || !strings.Contains(string(b), `"plugin_fetch_concurrent": 6,`) {
		t.Errorf("%s", b)
	}
}

func TestPluginUpdate(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if l, err := e.PluginUpdate(context.Background(), "echo"); l != nil || err != nil {
		t.Fatal("an update to the same version: ", l, err)
	}
	if err := e.Pause("plugin-echo", true); err != nil {
		t.Fatal(err)
	}
	g.Publish("1.1.0", func(m map[string]any) {
		m["allowed_hosts"] = []any{"https://api.acme.com", "wss://live.acme.com"}
		m["host_purposes"] = map[string]any{"https://api.acme.com": "Writes the text.", "wss://live.acme.com": "Hears you."}
		m["age_rating"] = "18+"
	})
	asked := g.Asked
	e.CheckPluginVersions(context.Background())
	if g.Asked != asked || e.Plugins()[0].Newer != nil {
		t.Error("asked again within 6 hours")
	}
	long := time.Now().Add(-7 * time.Hour)
	_ = os.Chtimes(e.newerFile("echo"), long, long)
	e.CheckPluginVersions(context.Background())
	if n := e.Plugins()[0].Newer; n == nil || n.Version != "1.1.0" || n.Commit != g.Commit {
		t.Errorf("%+v", n)
	}
	if ask(t, e, "write") != "1.0.0 call 2 token a" {
		t.Error("the version here changed by itself")
	}
	l, err := e.PluginUpdate(context.Background(), "echo")
	if err != nil || l.Installed.Version != "1.0.0" || !slices.Equal(l.Changes, []string{"It now contacts live.acme.com (a live connection): Hears you.", "Its age rating is now 18+ (it was 4+)"}) || !setting(l.Settings, "token").Set {
		t.Fatalf("%+v %v", l, err)
	}
	// One that fails leaves the version here as it was, settings and all.
	if reports, err := addPlugin(t, e, l, `{"mode":"broken"}`, func(string) {}); err != nil || reports[0].OK {
		t.Fatal(reports, err)
	}
	if ask(t, e, "write") != "1.0.0 call 3 token a" || len(e.Plugins()) != 1 {
		t.Error("a failed update changed the version here")
	}
	if _, err := addPlugin(t, e, l, `{}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, e, "write"); got != "1.1.0 call 5 token a" { // its settings and storage came along
		t.Error(got)
	}
	if p := e.Plugins()[0]; p.Version != "1.1.0" || p.Newer != nil || !e.cfg.Servers[0].Paused {
		t.Errorf("%+v", p)
	}
	versions := func() (n int) {
		for _, f := range kept(t, e.home) {
			if strings.HasPrefix(filepath.Base(f), "v-") {
				n++
			}
		}
		return n
	}
	if versions() != 2 {
		t.Error("the version just replaced went at once: ", versions())
	}
	_ = filepath.Walk(plugin.Folder(e.home, "echo"), func(p string, fi os.FileInfo, err error) error { return os.Chtimes(p, long, long) })
	e.SweepPlugins()
	if versions() != 1 || ask(t, e, "write") == "" {
		t.Error("versions left: ", versions())
	}

	// Files changed on disk don't run, and say so.
	_ = filepath.Walk(plugin.Folder(e.home, "echo"), func(p string, fi os.FileInfo, err error) error {
		if filepath.Base(p) == "index.js" {
			_ = os.WriteFile(p, []byte("1"), 0o600)
		}
		return nil
	})
	if p := e.Plugins()[0].Problem; !strings.Contains(p, "changed since you added it") {
		t.Error(p)
	}
	if _, err := e.runTool(context.Background(), e.cfg.Tools[0], json.RawMessage(`{"prompt":"x"}`)); err == nil || !strings.Contains(err.Error(), "selftest plugin-echo shows more") {
		t.Error(err)
	}
	// Adding it again from its repository mends it.
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"b"}`, func(string) {}); err != nil || e.Plugins()[0].Problem != "" {
		t.Error(err, e.Plugins()[0].Problem)
	}
}

func TestPluginNameTaken(t *testing.T) {
	plugintest.Start(t)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := plugin.Fetch(context.Background(), plugin.Address{Owner: "acme", Name: "echo"}, e.Plugins()[0].Commit, "")
	if err != nil {
		t.Fatal(err)
	}
	for f, b := range map[string][]byte{plugin.ManifestFile: p.Raw, "icon.png": p.Icon, "index.js": p.Files["index.js"]} {
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err = e.LookAtPlugin(context.Background(), "", dir)
	if err == nil || !strings.Contains(err.Error(), "already here, from https://github.com/acme/echo") {
		t.Error(err)
	}
	// With the first gone, a developer's folder can be added, and is never
	// looked up on GitHub.
	if err := e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	l, err := e.LookAtPlugin(context.Background(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.PlanPlugin(context.Background(), PluginAdd{Folder: dir, Agree: l.Agree, Settings: settings(`{"token":"a"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Add(context.Background(), false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if l, err := e.PluginUpdate(context.Background(), "echo"); l != nil || err != nil || !e.Plugins()[0].Pinned {
		t.Error(l, err)
	}
}
