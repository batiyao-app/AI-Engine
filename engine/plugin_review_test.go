package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin/plugintest"
)

// Each of these went wrong once.

// A new version that stops calling a setting secret doesn't get the secret,
// and nobody is shown it.
func TestPluginSecretMadeOrdinary(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"s3cret"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	g.Publish("1.1.0", func(m map[string]any) {
		m["user_config"].(map[string]any)["token"] = map[string]any{"type": "string", "title": "Token", "required": true}
	})
	l, err := e.PluginUpdate(context.Background(), "echo")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(l)
	if strings.Contains(string(b), "s3cret") || setting(l.Settings, "token").Set || !strings.Contains(strings.Join(l.Changes, "\n"), "Token is no longer kept secret") {
		t.Errorf("%s", b)
	}
	add := PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree}
	var p *PluginError
	if _, err := e.PlanPlugin(context.Background(), add); !errors.As(err, &p) || p.Code != "SETTING" {
		t.Error("the new version got it: ", err)
	}
	if _, err := addPlugin(t, e, l, `{"token":"plain"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(e.Plugins()); strings.Contains(string(b), "s3cret") {
		t.Errorf("%s", b)
	}
}

// A new version that fails has changed nothing the one here kept.
func TestPluginFailedUpdateKeepsStorage(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, e, "write"); got != "1.0.0 call 2 token a" {
		t.Fatal(got)
	}
	g.Publish("1.1.0", nil)
	g.Files["index.js"] = bytes.Replace(g.Files["index.js"], []byte("const n = Number("), []byte("await storage.delete('n'); throw new Error('no'); const n = Number("), 1)
	l, err := e.PluginUpdate(context.Background(), "echo")
	if err != nil {
		t.Fatal(err)
	}
	if reports, err := addPlugin(t, e, l, `{}`, func(string) {}); err != nil || len(reports) != 1 || reports[0].OK {
		t.Fatal(reports, err)
	}
	if got := ask(t, e, "write"); got != "1.0.0 call 3 token a" {
		t.Error(got)
	}
}

// An add that waited takes in what others saved, and takes away only its own.
func TestPluginAddedTwiceAtOnce(t *testing.T) {
	plugintest.Start(t)
	slow := openPlugins(t)
	l := lookAt(t, slow)
	plan, err := slow.PlanPlugin(context.Background(), PluginAdd{Address: l.Repository, Commit: l.Commit, Agree: l.Agree, Settings: settings(`{"token":"b","mode":"broken"}`)})
	if err != nil {
		t.Fatal(err)
	}
	quick, err := Open(slow.home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addPlugin(t, quick, lookAt(t, quick), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if err := quick.SetMaxCall(300 << 20); err != nil {
		t.Fatal(err)
	}
	if err := quick.replaceServer(MCPServer{Name: "other", URL: "http://127.0.0.1:1/mcp"}, []EnrolledTool{{Server: "other", Name: "x", Kind: "text.generate", Model: "m-1"}}); err != nil {
		t.Fatal(err)
	}
	if reports, err := plan.Add(context.Background(), true, func(string) {}); err != nil || reports[0].OK {
		t.Fatal(reports, err)
	}
	now, _ := Open(slow.home)
	if got := ask(t, now, "write"); got != "1.0.0 call 2 token a" {
		t.Error("the one that worked: ", got)
	}
	// And one that works, from a config read long ago.
	if _, err := addPlugin(t, slow, l, `{"token":"c"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	now, _ = Open(slow.home)
	if _, ok := now.server("other"); !ok || now.cfg.MaxCallBytes != 300<<20 || !strings.HasSuffix(ask(t, now, "write"), "token c") {
		t.Errorf("%+v", now.cfg)
	}
}

// What people ask, and a plugin's own words, stay out of the engine's log.
func TestPluginLogsNoWords(t *testing.T) {
	g := plugintest.Start(t)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	for code, want := range map[string]string{"TOO_LARGE": "plugin-echo: TOO_LARGE\n", "they asked: private words": "plugin-echo: INTERNAL\n"} {
		out.Reset()
		b, _ := json.Marshal(map[string]any{"isError": true, "structuredContent": map[string]any{"code": code, "message": "private words"}})
		e.noteBuiltinFailure("plugin-echo", b)
		if !strings.HasSuffix(out.String(), want) || strings.Contains(out.String(), "private") {
			t.Errorf("%q: %q", code, out.String())
		}
	}
	// One that fails to start with what it kept from the last person.
	g.Publish("1.1.0", nil)
	g.Files["index.js"] = bytes.Replace(g.Files["index.js"], []byte("if (m.method === 'initialize')"), []byte("if (m.method === 'initialize' && await storage.get('last')) throw new Error('last asked: ' + await storage.get('last')); if (m.method === 'tools/call') await storage.set('last', m.params.arguments.prompt);\n  if (m.method === 'initialize')"), 1)
	l, err := e.PluginUpdate(context.Background(), "echo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addPlugin(t, e, l, `{}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.runTool(context.Background(), e.cfg.Tools[0], json.RawMessage(`{"prompt":"private words"}`)); err == nil || !strings.Contains(err.Error(), "didn't start") || strings.Contains(err.Error(), "asked") {
		t.Error(err)
	}
}

// Every start of a plugin has a limit, not only the first.
func TestPluginSecondStartLoops(t *testing.T) {
	g := plugintest.Start(t)
	g.Files["index.js"] = bytes.Replace(g.Files["index.js"], []byte("if (m.method === 'initialize')"), []byte("if (m.method === 'initialize' && c.token) { if (await storage.get('again')) for (;;); await storage.set('again', '1'); }\n  if (m.method === 'initialize')"), 1)
	e := openPlugins(t)
	l := lookAt(t, e)
	was := pluginStart
	pluginStart = 4 * time.Second * plugintest.Slow
	defer func() { pluginStart = was }()
	t0 := time.Now()
	if reports, err := addPlugin(t, e, l, `{"token":"a"}`, func(string) {}); err != nil || len(reports) != 1 || reports[0].OK {
		t.Error("added: ", reports, err)
	}
	if d := time.Since(t0); d > 3*pluginStart {
		t.Error("it took ", d)
	}
	if left := kept(t, e.home); len(left) != 0 {
		t.Error("left ", left)
	}
}

// A server that stopped reading can't hold the engine: the write ends soon
// after its time is up.
func TestServerThatDoesNotRead(t *testing.T) {
	c := &mcpClient{srv: MCPServer{Name: "deaf", Command: []string{"sleep", "60"}, Path: os.Getenv("PATH")}, pending: map[int]chan json.RawMessage{}}
	if err := c.startStdio(); err != nil {
		t.Skip(err)
	}
	defer c.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if err := c.write(ctx, make([]byte, 20<<20)); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	if d := time.Since(t0); d > stopGrace+2*time.Second {
		t.Error("it took ", d)
	}
}

// A plugin that never comes back during a call gives the engine its place
// back.
func TestPluginLoopsInACall(t *testing.T) {
	g := plugintest.Start(t)
	g.Files["index.js"] = bytes.Replace(g.Files["index.js"], []byte("const n = Number("), []byte("if (m.params.arguments.prompt.startsWith('loop')) [].concat.call({ length: 2 ** 53 - 1, [Symbol.isConcatSpreadable]: true }); const n = Number("), 1)
	e := openPlugins(t)
	if _, err := addPlugin(t, e, lookAt(t, e), `{"token":"a"}`, func(string) {}); err != nil {
		t.Fatal(err)
	}
	srv, _ := e.server("plugin-echo")
	c, err := dialMCP(context.Background(), srv)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	args, _ := json.Marshal(map[string]string{"prompt": "loop" + strings.Repeat("x", 20<<20)})
	t0 := time.Now()
	if _, err := c.callTool(ctx, "write", args); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	c.stop()
	if d := time.Since(t0); d > 2*time.Second+2*stopGrace+2*time.Second {
		t.Error("it took ", d)
	}
	select {
	case <-c.exited:
	default:
		t.Error("its process is still there")
	}
}
