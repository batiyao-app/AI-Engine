package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
	"github.com/batiyao-app/AI-Engine/adapters/plugin/plugintest"
	"github.com/batiyao-app/AI-Engine/engine"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == "adapter" && os.Args[2] == "plugin" {
		// The engine started a plugin (here: the test binary).
		if err := plugin.Command(context.Background(), os.Args[3:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type event struct {
	name string
	data map[string]any
}

func events(t *testing.T, body string) (out []event) {
	t.Helper()
	for _, b := range strings.Split(strings.TrimSpace(body), "\n\n") {
		name, data, _ := strings.Cut(b, "\ndata: ")
		e := event{name: strings.TrimPrefix(name, "event: ")}
		if err := json.Unmarshal([]byte(data), &e.data); err != nil {
			t.Fatalf("%q: %v", b, err)
		}
		out = append(out, e)
	}
	return out
}

func TestControlPlugins(t *testing.T) {
	g := plugintest.Start(t)
	c, home, _ := startTestControl(t)
	do := func(method, path string, in any, want int) (string, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(in)
		if in == nil {
			b = nil
		}
		r, body := call(t, c, method, path, string(b), nil)
		if r.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, body)
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		return body, m
	}
	type o = map[string]any

	// Only with the token, like everything.
	if r, _ := call(t, c, "GET", "/v1/plugins", "", func(r *http.Request) { r.Header.Del("Authorization") }); r.StatusCode != 401 {
		t.Error(r.StatusCode)
	}
	if body, _ := do("GET", "/v1/plugins", nil, 200); strings.TrimSpace(body) != `{"plugins":[]}` {
		t.Error(body)
	}
	if _, m := do("POST", "/v1/plugins/look", o{"address": "https://example.com/x"}, 400); m["code"] != "ADDRESS" {
		t.Error(m)
	}
	if _, m := do("POST", "/v1/plugins/look", o{"address": "https://github.com/acme/none"}, 404); m["code"] != "NOT_FOUND" {
		t.Error(m)
	}
	_, look := do("POST", "/v1/plugins/look", o{"address": plugintest.Address}, 200)
	for _, k := range []string{"name", "server", "display_name", "version", "description", "author", "author_url", "repository", "commit", "tag", "license", "privacy_policy", "age_rating", "icon", "hosts", "settings", "sign_ins", "storage", "kinds", "tools", "unknown_kinds", "missing", "warning", "agree"} {
		if look[k] == nil {
			t.Errorf("a look without %s", k)
		}
	}
	add := o{"address": plugintest.Address, "commit": look["commit"], "agree": look["agree"]}
	if _, m := do("POST", "/v1/plugins", add, 400); m["code"] != "SETTING" {
		t.Error(m)
	}
	if _, m := do("POST", "/v1/plugins", o{"address": plugintest.Address, "commit": look["commit"], "agree": "a.b"}, 409); m["code"] != "CHANGED" {
		t.Error(m)
	}
	if r, body := call(t, c, "POST", "/v1/plugins", `{"settings":{"token":"s3cret"`, nil); r.StatusCode != 400 || strings.Contains(body, "s3cret") {
		t.Error(body)
	}
	add["settings"] = o{"token": "s3cret"}
	body, _ := do("POST", "/v1/plugins", add, 200)
	ev := events(t, body)
	if last := ev[len(ev)-1]; last.name != "done" || last.data["passed"] != 1.0 || strings.Contains(body, "s3cret") {
		t.Fatal(body)
	}

	// Its place among the tools.
	body, m := do("GET", "/v1/tools", nil, 200)
	srv := m["servers"].([]any)[0].(o)
	if srv["adapter"] != "plugin" || srv["command"] != nil || srv["name"] != "plugin-echo" || strings.Contains(body, home) {
		t.Error(body)
	}
	body, m = do("GET", "/v1/plugins", nil, 200)
	p := m["plugins"].([]any)[0].(o)
	if p["version"] != "1.0.0" || p["commit"] != g.Commit || p["newer"] != nil || strings.Contains(body, "s3cret") {
		t.Error(body)
	}
	body, _ = do("PATCH", "/v1/plugins/echo", o{"settings": o{"token": "n3w"}}, 200)
	if strings.Contains(body, "n3w") {
		t.Error(body)
	}
	do("PATCH", "/v1/plugins/none", o{"settings": o{}}, 404)
	if _, m := do("PATCH", "/v1/plugins/echo", o{"settings": o{"token": 5}}, 400); m["code"] != "SETTING" {
		t.Error(m)
	}
	do("PATCH", "/v1/tools/plugin-echo", o{"paused": true}, 200)

	// A new version.
	if body, _ := do("GET", "/v1/plugins/echo/update", nil, 200); strings.TrimSpace(body) != `{"update":null}` {
		t.Error(body)
	}
	do("GET", "/v1/plugins/none/update", nil, 404)
	g.Publish("1.1.0", plugintest.More)
	_, m = do("GET", "/v1/plugins/echo/update", nil, 200)
	up, _ := m["update"].(o)
	if up["version"] != "1.1.0" || up["installed"].(o)["version"] != "1.0.0" || up["changes"] == nil || len(up["kinds"].([]any)) != 2 {
		t.Fatal(m)
	}
	body, _ = do("POST", "/v1/plugins/echo/update", o{"commit": up["commit"], "agree": up["agree"], "try": false}, 200)
	if ev = events(t, body); ev[len(ev)-1].name != "done" || strings.Contains(body, "prompt:") {
		t.Fatal(body)
	}
	if _, m = do("GET", "/v1/plugins", nil, 200); m["plugins"].([]any)[0].(o)["version"] != "1.1.0" {
		t.Error(m)
	}

	_, m = do("DELETE", "/v1/tools/plugin-echo", nil, 200)
	if m["files_deleted"] != true {
		t.Error(m)
	}
	if _, err := os.Stat(filepath.Join(home, "plugins", "echo")); err == nil {
		t.Error("its files are still there")
	}
}

func cli(t *testing.T, typed string, hidden ...string) (*pluginCLI, *bytes.Buffer) {
	t.Helper()
	e, err := engine.Open(engine.Home())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	return &pluginCLI{e: e, in: bufio.NewReader(strings.NewReader(typed)), out: &out, asks: true, hidden: func() (string, error) {
		if len(hidden) == 0 {
			return "", fmt.Errorf("asked for a secret")
		}
		s := hidden[0]
		hidden = hidden[1:]
		return s + "\n", nil
	}}, &out
}

func TestPluginCommands(t *testing.T) {
	g := plugintest.Start(t)
	t.Setenv("BATIYAO_ENGINE_HOME", t.TempDir())
	ctx := context.Background()
	at := []string{plugintest.Address}

	c, out := cli(t, "n\n")
	if _, err := c.add(ctx, at); err == nil || err.Error() != "nothing was added" {
		t.Error(err)
	}
	for _, want := range []string{"Echo 1.0.0\nSays it back.", "By:              Acme (https://acme.example)", "at v1.0.0\nCommit:          " + g.Commit, "text.generate        with acme/echo  [via acme]",
		"It contacts only:\n  api.acme.com  Writes the text.", "Token (needed; secret: kept on this computer, sent only to api.acme.com)", engine.PluginWarning, engine.PluginTrial} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("without %q:\n%s", want, out)
		}
	}
	// Yes, an optional setting skipped, and a needed one asked for twice.
	c, out = cli(t, "y\n\n", "", "s3cret")
	reports, err := c.add(ctx, at)
	if err != nil || len(reports) != 1 || !reports[0].OK || !strings.Contains(out.String(), "It needs this one.") || strings.Contains(out.String(), "s3cret") {
		t.Fatalf("%v %v\n%s", reports, err, out)
	}
	if n := pluginNotes(c.e)["plugin-echo"]; n != "plugin 1.0.0 from https://github.com/acme/echo" {
		t.Error(n)
	}

	c, out = cli(t, "\n", "-")
	if err := c.settings([]string{"echo"}); err == nil || !strings.Contains(err.Error(), "Token") {
		t.Error("cleared a needed setting: ", err)
	}
	c, out = cli(t, "more\n", "")
	if err := c.settings([]string{"plugin-echo"}); err != nil || !strings.Contains(out.String(), "Enter keeps the one you gave") {
		t.Error(err, out)
	}

	c, out = cli(t, "")
	if reports, err := c.update(ctx, []string{"echo"}); reports != nil || err != nil || !strings.Contains(out.String(), "up to date") {
		t.Error(reports, err, out)
	}
	g.Publish("1.1.0", func(m map[string]any) { m["age_rating"] = "18+"; plugintest.More(m) })
	c, _ = cli(t, "n\n")
	if _, err := c.update(ctx, []string{"echo"}); err == nil {
		t.Error("under 18, and it was added")
	}
	c, out = cli(t, "y\ny\n")
	if reports, err := c.update(ctx, []string{"echo"}); err != nil || len(reports) != 2 || !strings.Contains(out.String(), "Its age rating is now 18+ (it was 4+)") {
		t.Error(reports, err, out)
	}

	// With nobody there to ask.
	if err := c.e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(file, []byte(`{"token":"s3cret","mode":"more"}`), 0o600)
	c, out = cli(t, "")
	c.asks = false
	if _, err := c.add(ctx, at); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Error(err)
	}
	if _, err := c.add(ctx, append([]string{"--yes"}, at...)); err == nil || !strings.Contains(err.Error(), "--commit") {
		t.Error(err)
	}
	if reports, err := c.add(ctx, append([]string{"--yes", "--commit", g.Commit, "--settings", file}, at...)); err != nil || len(reports) != 2 || !strings.Contains(out.String(), "rated 18+") || strings.Contains(out.String(), "s3cret") {
		t.Error(reports, err, out)
	}
	if p := c.e.Plugins(); len(p) != 1 || p[0].Pinned || p[0].Commit != g.Commit {
		t.Errorf("%+v", p)
	}

	// One with nothing for Batiyao: added, and nothing is tried.
	g.Publish("1.2.0", func(m map[string]any) { m["tools"] = []any{plugintest.Tool("write", "")} })
	if err := c.e.RemovePlugin("plugin-echo"); err != nil {
		t.Fatal(err)
	}
	c, out = cli(t, "y\n\n", "s3cret")
	if reports, err := c.add(ctx, at); err != nil || len(reports) != 0 || !strings.Contains(out.String(), "It offers nothing to Batiyao: none of its tools") || !strings.Contains(out.String(), "Echo is added.") || strings.Contains(out.String(), engine.PluginTrial) {
		t.Error(reports, err, out)
	}
}

// The app has the person sign in while a plugin is added, and later.
func TestControlSignIn(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	c, _, _ := startTestControl(t)
	type o = map[string]any
	// stream reads a call's events as they come, and gives each to on.
	stream := func(path string, in any, on func(event)) (last event) {
		t.Helper()
		b, _ := json.Marshal(in)
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d%s", c.port, path), bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		r := bufio.NewReader(resp.Body)
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(r)
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		for {
			name, err := r.ReadString('\n')
			if err != nil {
				return last
			}
			data, _ := r.ReadString('\n')
			_, _ = r.ReadString('\n')
			last = events(t, name+data)[0]
			on(last)
		}
	}
	do := func(method, path, body string, want int) o {
		t.Helper()
		r, b := call(t, c, method, path, body, nil)
		if r.StatusCode != want {
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
		}
		var m o
		_ = json.Unmarshal([]byte(b), &m)
		return m
	}
	look := do("POST", "/v1/plugins/look", `{"address":"`+plugintest.Address+`"}`, 200)
	if s := look["sign_ins"].([]any)[0].(o); s["id"] != "acme" || s["title"] != "Sign in to Acme" || s["site"] != "accounts.example.net" || s["signed_in"] != false || s["sent_to"].([]any)[0] != "https://api.acme.com" || s["client_id"] != nil {
		t.Errorf("%v", s)
	}
	add := o{"address": plugintest.Address, "commit": look["commit"], "agree": look["agree"], "settings": o{"token": "a"}}
	signedIn := func() any {
		return do("GET", "/v1/plugins", "", 200)["plugins"].([]any)[0].(o)["sign_ins"].([]any)[0].(o)["signed_in"]
	}

	// Skipped; other changes go on while the person looks for their password.
	asked := 0
	if last := stream("/v1/plugins", add, func(e event) {
		if e.name == "sign_in" {
			asked++
			do("PATCH", "/v1/plugins/none", `{"settings":{}}`, 404)
			do("DELETE", "/v1/sign-ins/"+e.data["flow"].(string), "", 200)
		}
	}); last.name != "done" || asked != 1 || signedIn() != false {
		t.Fatal(last, asked)
	}
	// Refused, then done, with the address from another computer.
	come := func(code string) (last event, seen string) {
		last = stream("/v1/plugins/echo/sign-ins/acme", nil, func(e event) {
			seen += e.name + " "
			if e.name != "sign_in" {
				return
			}
			flow := "/v1/sign-ins/" + e.data["flow"].(string)
			if m := do("POST", flow, `{"address":"https://batiyao.com/"}`, 400); m["code"] != "ADDRESS" {
				t.Error(m)
			}
			b, _ := json.Marshal(o{"address": plugintest.Back(e.data["url"].(string), code)})
			if m := do("POST", flow, string(b), 200); m["signed_in"] != (code == "good") {
				t.Error(m)
			}
		})
		return
	}
	if last, seen := come(""); seen != "sign_in error " || !strings.Contains(last.data["message"].(string), "you chose not to allow it") {
		t.Error(last, seen)
	}
	if last, seen := come("good"); seen != "sign_in signed_in done " || last.name != "done" || signedIn() != true {
		t.Error(last, seen)
	}
	list := do("GET", "/v1/plugins/echo/activity", "", 200)["activity"].([]any)
	if a := list[0].(o); a["kind"] != "sign-in" || a["note"] != "signed in" || a["host"] != "https://accounts.example.net" || a["allowed"] != true || a["at"] == nil {
		t.Error(a)
	}
	do("DELETE", "/v1/plugins/echo/sign-ins/acme", "", 200)
	if signedIn() != false {
		t.Error("still signed in")
	}
	do("DELETE", "/v1/plugins/echo/sign-ins/none", "", 404)
	do("POST", "/v1/plugins/none/sign-ins/acme", "", 404)
	do("GET", "/v1/plugins/none/activity", "", 404)
	if m := do("POST", "/v1/sign-ins/none", `{"address":"x"}`, 404); m["code"] != "NOT_FOUND" {
		t.Error(m)
	}
}

func TestPluginSignInCommands(t *testing.T) {
	plugintest.StartService(t)
	g := plugintest.Start(t)
	g.Publish("1.1.0", plugintest.SignIn)
	t.Setenv("BATIYAO_ENGINE_HOME", t.TempDir())
	ctx := context.Background()

	// s goes on without.
	c, out := cli(t, "y\n\ns\n", "s3cret")
	c.open = func(string) error { t.Error("a browser opened"); return nil }
	if reports, err := c.add(ctx, []string{plugintest.Address}); err != nil || len(reports) != 1 {
		t.Fatalf("%v %v\n%s", reports, err, out)
	}
	for _, want := range []string{"It signs you in, in your own browser:\n  Sign in to Acme at accounts.example.net (completed by example.com); used only with api.acme.com\n", "chat_only            read-only", "You aren't signed in to accounts.example.net: batiyao-engine plugin sign-in echo acme"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("without %q:\n%s", want, out)
		}
	}
	// Later, from another computer: a wrong address, then the right one.
	c, out = cli(t, "")
	type in struct{ io.Reader }
	r, w := io.Pipe()
	c.in = bufio.NewReader(in{r})
	c.open = func(page string) error {
		go fmt.Fprintf(w, "https://batiyao.com/\n\n%s\n", plugintest.Back(page, "good"))
		return fmt.Errorf("no browser")
	}
	go fmt.Fprintln(w)
	if err := c.signInAgain(ctx, []string{"plugin-echo"}); err != nil || !strings.Contains(out.String(), "copy the whole of it") || !strings.Contains(out.String(), "Signed in to accounts.example.net.") || strings.Contains(out.String(), "t0ken") {
		t.Fatalf("%v\n%s", err, out)
	}
	c, out = cli(t, "")
	if err := c.activity([]string{"echo"}); err != nil || !strings.Contains(out.String(), "sign-in    https://accounts.example.net  (signed in)") {
		t.Errorf("%v\n%s", err, out)
	}
	if err := c.signOut([]string{"echo", "acme"}); err != nil || !strings.Contains(out.String(), "Signed out of accounts.example.net.") || c.e.Plugins()[0].SignIns[0].SignedIn {
		t.Errorf("%v\n%s", err, out)
	}
	if err := c.signInAgain(ctx, []string{"echo", "nope"}); err == nil || !strings.Contains(err.Error(), "it has: acme") {
		t.Error(err)
	}
	c.asks = false
	if err := c.signInAgain(ctx, []string{"echo"}); err == nil {
		t.Error("signed in with nobody there")
	}
}

func TestPluginNamedPlugin(t *testing.T) {
	g := plugintest.Start(t)
	g.Publish("1.0.1", func(m map[string]any) { m["name"] = "plugin-echo" })
	t.Setenv("BATIYAO_ENGINE_HOME", t.TempDir())
	c, out := cli(t, "y\n\n", "s3cret")
	if _, err := c.add(context.Background(), []string{plugintest.Address}); err != nil {
		t.Fatal(err, out)
	}
	for _, name := range []string{"plugin-echo", "plugin-plugin-echo"} {
		if err := c.activity([]string{name}); err != nil {
			t.Error(err)
		}
	}
	if err := c.activity([]string{"echo"}); err == nil {
		t.Error("found by another name")
	}
}
