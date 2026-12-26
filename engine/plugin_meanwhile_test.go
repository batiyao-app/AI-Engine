package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
	"github.com/batiyao-app/AI-Engine/adapters/plugin/plugintest"
)

// planFor plans to add what was looked at, with in to sign the person in.
func planFor(t *testing.T, e *Engine, l *PluginLook, conf string, in func(context.Context, *plugin.SignInFlow) error) *PluginPlan {
	t.Helper()
	plan, err := e.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(conf)})
	if err != nil {
		t.Fatal(err)
	}
	plan.SignIn = in
	return plan
}

// tokenFiles are the sign-ins kept for any plugin.
func tokenFiles(home string) (out []string) {
	_ = filepath.Walk(filepath.Join(home, "plugins"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && strings.Contains(p, "sign-ins") {
			b, _ := os.ReadFile(p)
			out = append(out, string(b))
		}
		return nil
	})
	return out
}

// A look names the other site that completes a sign-in.
func TestPluginSignInCompletedBy(t *testing.T) {
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	b, _ := json.Marshal(lookAt(t, e).SignIns)
	if !strings.Contains(string(b), `"completed_by":"example.com"`) {
		t.Errorf("shown: %s", b)
	}
}

// Removed while the person is still at the service's page: nothing comes back.
func TestPluginRemovedWhileSigningIn(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	if _, err := planFor(t, e, lookAt(t, e), `{"token":"a"}`, nil).Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	f, err := e.PluginSignIn("echo", "acme")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	if signInWith("good")(context.Background(), f) == nil {
		t.Error("signed in to a plugin that isn't here")
	}
	if left := tokenFiles(e.home); len(left) > 0 {
		t.Errorf("removed, and then these came: %v", left)
	}
}

// A new version without the sign-in comes while the person is at its page.
func TestPluginChangedWhileSigningIn(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	if _, err := planFor(t, e, lookAt(t, e), `{"token":"a"}`, nil).Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	f, err := e.PluginSignIn("echo", "acme")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	g.Publish("1.2.0", nil) // no sign-in at all
	if _, err := planFor(t, e, lookAt(t, e), ``, nil).Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	_ = signInWith("good")(context.Background(), f)
	e.SweepPlugins()
	if left := tokenFiles(e.home); len(left) > 0 {
		t.Errorf("version %s signs in to nothing, and these are kept for good: %v", e.Plugins()[0].Version, left)
	}
}

// Two adds at once: the one that fails leaves the other's sign-in alone.
func TestPluginTwoAdds(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	l := lookAt(t, e)
	other, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	first := planFor(t, e, l, `{"token":"a"}`, func(ctx context.Context, f *plugin.SignInFlow) error {
		if err := signInWith("good")(ctx, f); err != nil {
			return err
		}
		// Meanwhile the other one is given up.
		if _, err := planFor(t, other, l, `{"token":"a","mode":"broken"}`, nil).Add(ctx, true, func(string) {}); err != nil && ctx.Err() != nil {
			t.Error(err)
		}
		return nil
	})
	if _, err := first.Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if !e.Plugins()[0].SignIns[0].SignedIn {
		t.Error("the person signed in, it was added, and it isn't signed in")
	}
}

// A new version that signs out in its trial, and isn't added, leaves the
// person signed in to the old one.
func TestPluginTrialSignsOut(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	e := openPlugins(t)
	if _, err := planFor(t, e, lookAt(t, e), `{"token":"a"}`, signInWith("good")).Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if !e.Plugins()[0].SignIns[0].SignedIn {
		t.Fatal("not signed in")
	}
	g.Publish("1.2.0", plugintest.SignIn)
	g.Files["index.js"] = []byte(strings.Replace(string(g.Files["index.js"]), "if (c.mode === 'broken')", "await batiyao.plugin.signOut('acme'); if (true)", 1))
	reports, err := planFor(t, e, lookAt(t, e), ``, nil).Add(context.Background(), true, func(string) {})
	if err != nil || reports[0].OK {
		t.Fatal(reports, err)
	}
	if p := e.Plugins()[0]; p.Version != "1.1.0" || !p.SignIns[0].SignedIn {
		t.Errorf("version %s goes on, signed in: %v", p.Version, p.SignIns[0].SignedIn)
	}
}

// Settings changed while an update waits for a sign-in stay changed.
func TestPluginSettingsDuringUpdate(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", nil)
	e := openPlugins(t)
	if reports, err := planFor(t, e, lookAt(t, e), `{"token":"was"}`, nil).Add(context.Background(), true, func(string) {}); err != nil || !reports[0].OK {
		t.Fatalf("%+v %v", reports, err)
	}
	g.Publish("1.2.0", plugintest.SignIn)
	up := planFor(t, e, lookAt(t, e), ``, func(ctx context.Context, f *plugin.SignInFlow) error {
		if _, err := e.SetPlugin("echo", settings(`{"token":"now"}`)); err != nil {
			t.Fatal(err)
		}
		return signInWith("good")(ctx, f)
	})
	if _, err := up.Add(context.Background(), true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, e, "write"); !strings.Contains(got, "token now") {
		t.Error("the person changed it to now; the plugin says: ", got)
	}
}

// Removed while a request runs: what the request keeps doesn't come back.
func TestPluginRemovedWhileRunning(t *testing.T) {
	g := plugintest.Start(t)
	g.Files["index.js"] = []byte(strings.Replace(string(g.Files["index.js"]), "await storage.set('n', String(n));", "await new Promise((r) => setTimeout(r, m.params.arguments.prompt === 'slow' ? 1500 : 0)); await storage.set('n', String(n));", 1))
	e := openPlugins(t)
	if r, err := planFor(t, e, lookAt(t, e), `{"token":"a"}`, nil).Add(context.Background(), true, func(string) {}); err != nil || !r[0].OK {
		t.Fatal(r, err)
	}
	tool, done := e.cfg.Tools[0], make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.runTool(context.Background(), tool, json.RawMessage(`{"prompt":"slow"}`))
	}()
	time.Sleep(700 * time.Millisecond)
	other, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	<-done
	if left := kept(t, e.home); len(left) > 0 {
		t.Errorf("removed, and then these came: %v", left)
	}
}
