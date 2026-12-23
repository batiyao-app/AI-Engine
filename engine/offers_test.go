package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// appMCP is an app's MCP server on 127.0.0.1 listing tools; redirect makes
// every request answer with a redirect instead.
func appMCP(t *testing.T, tools func() []map[string]any, redirect *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if redirect != nil && redirect.Load() {
			http.Redirect(w, r, "http://127.0.0.1:1/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "app"}}
		case "tools/list":
			result = map[string]any{"tools": tools()}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "hi"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func textTool(name, model string) map[string]any {
	return map[string]any{"name": name, "inputSchema": map[string]any{"type": "object"}, "_meta": map[string]any{"batiyao/kind": "text.generate", "batiyao/model": model}}
}

// resetOffers forgets every held offer between tests.
func resetOffers(t *testing.T) {
	t.Helper()
	old := OfferGrace
	OfferGrace = 50 * time.Millisecond
	t.Cleanup(func() {
		OfferGrace = old
		offers.Lock()
		offers.held = map[string]*heldOffer{}
		offers.Unlock()
	})
}

func offeredNames(e *Engine) []string {
	var out []string
	for _, t := range e.offered() {
		out = append(out, t.Name)
	}
	return out
}

func openWith(t *testing.T, cfg string) *Engine {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// A while_held server is offered only while held open: read again on
// opening (a tool never added stays out), hidden a moment after the last
// release, and a reopening within that moment changes nothing.
func TestOfferWhileHeld(t *testing.T) {
	resetOffers(t)
	app := appMCP(t, func() []map[string]any {
		return []map[string]any{textTool("hello", "m-1"), textTool("never_added", "m-1")}
	}, nil)
	e := openWith(t, `{"servers":[
		{"name":"plain","command":["true"]},
		{"name":"app","url":"`+app.URL+`/old","while_held":true,"headers":{"Authorization":"Bearer x"}},
		{"name":"off","command":["true"],"paused":true}],
	"tools":[
		{"server":"plain","name":"t","kind":"text.generate","model":"m-1"},
		{"server":"app","name":"hello","kind":"text.generate","model":"m-1"},
		{"server":"app","name":"gone","kind":"text.generate","model":"m-1"},
		{"server":"off","name":"t","kind":"text.generate","model":"m-1"}]}`)
	if got := strings.Join(offeredNames(e), " "); got != "plain/t" {
		t.Fatalf("before any app holds it: %q, want only plain/t", got)
	}
	if !e.closedApp("app", 0) || e.closedApp("plain", 0) {
		t.Fatal("closedApp should be true only for the while_held server nobody holds")
	}
	changed, _ := offerChange()
	tools, paused, release, err := e.Offer(context.Background(), "app", app.URL+"/mcp")
	if err != nil || paused {
		t.Fatalf("Offer: %v %v", err, paused)
	}
	if strings.Join(tools, " ") != "hello" {
		t.Fatalf("offered tools %v, want only hello (gone isn't listed, never_added was never added)", tools)
	}
	select {
	case <-changed:
	default:
		t.Fatal("opening should change what the hello carries")
	}
	if got := strings.Join(offeredNames(e), " "); got != "plain/t app/hello" {
		t.Fatalf("while held: %q", got)
	}
	if s, _ := e.server("app"); s.URL != app.URL+"/mcp" {
		t.Fatalf("calls should go to this run's address, got %s", s.URL)
	}
	if e.closedApp("app", 0) || !e.Offered("app") || e.Offered("off") {
		t.Fatal("held: closedApp false, Offered true; paused: not offered")
	}

	// Released and reopened at once: no second change.
	release()
	release() // twice is once
	if !e.closedApp("app", 0) {
		t.Fatal("a released server's calls should end UNSUPPORTED")
	}
	if !e.Offered("app") {
		t.Fatal("still in the hello during the grace")
	}
	changed, gen := offerChange()
	_, _, release2, err := e.Offer(context.Background(), "app", app.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * OfferGrace)
	if _, g := offerChange(); g != gen {
		t.Fatal("a reopening within the grace shouldn't change the hello")
	}
	select {
	case <-changed:
		t.Fatal("no change expected")
	default:
	}

	// Released for good: hidden after the grace.
	release2()
	time.Sleep(3 * OfferGrace)
	if got := strings.Join(offeredNames(e), " "); got != "plain/t" {
		t.Fatalf("after release: %q", got)
	}
	if _, g := offerChange(); g == gen {
		t.Fatal("hiding should change the hello")
	}
}

func TestOfferRefusals(t *testing.T) {
	resetOffers(t)
	var redirect atomic.Bool
	app := appMCP(t, func() []map[string]any { return []map[string]any{textTool("hello", "m-1")} }, &redirect)
	e := openWith(t, `{"servers":[
		{"name":"plain","url":"`+app.URL+`"},
		{"name":"app","url":"`+app.URL+`","while_held":true}],
	"tools":[{"server":"app","name":"hello","kind":"text.generate","model":"m-1"}]}`)
	if _, _, _, err := e.Offer(context.Background(), "nope", ""); !errors.Is(err, ErrNoServer) {
		t.Fatalf("unknown server: %v", err)
	}
	if _, _, _, err := e.Offer(context.Background(), "plain", ""); !errors.Is(err, ErrNotWhileHeld) {
		t.Fatalf("not while_held: %v", err)
	}
	for _, u := range []string{"https://127.0.0.1:9/x", "http://localhost:9/x", "http://10.0.0.1:9/x", "http://u:p@127.0.0.1:9/x", "http://127.0.0.1/x"} {
		if _, _, _, err := e.Offer(context.Background(), "app", u); err == nil {
			t.Errorf("%s should be refused", u)
		}
	}
	redirect.Store(true)
	if _, _, _, err := e.Offer(context.Background(), "app", ""); err == nil {
		t.Fatal("a server answering with a redirect shouldn't be followed")
	}
}

// A paused server stays paused whatever an app holds open, and add
// accepts while_held only for an app's server on 127.0.0.1.
func TestPauseAndWhileHeldAdd(t *testing.T) {
	resetOffers(t)
	app := appMCP(t, func() []map[string]any { return []map[string]any{textTool("hello", "m-1")} }, nil)
	e := openWith(t, `{"servers":[{"name":"app","url":"`+app.URL+`","while_held":true}],
	"tools":[{"server":"app","name":"hello","kind":"text.generate","model":"m-1"}]}`)
	if err := e.Pause("app", true); err != nil {
		t.Fatal(err)
	}
	if err := e.Pause("nope", true); err == nil {
		t.Fatal("pausing an unknown server should fail")
	}
	raw, _ := os.ReadFile(filepath.Join(e.home, "config.json"))
	if !strings.Contains(string(raw), `"paused": true`) {
		t.Fatalf("pause should be saved: %s", raw)
	}
	changed, _ := offerChange()
	_, paused, release, err := e.Offer(context.Background(), "app", "")
	if err != nil || !paused {
		t.Fatalf("Offer of a paused server: paused=%v err=%v", paused, err)
	}
	defer release()
	select {
	case <-changed:
		t.Fatal("holding a paused server shouldn't change the hello")
	default:
	}
	if len(e.offered()) != 0 || e.Offered("app") {
		t.Fatal("a paused server offers nothing")
	}
	for _, s := range []MCPServer{
		{Name: "x", Command: []string{"true"}, WhileHeld: true},
		{Name: "x", URL: "https://example.com/mcp", WhileHeld: true},
		{Name: "x", URL: "http://localhost:9/mcp", WhileHeld: true},
	} {
		if _, err := e.Add(context.Background(), s, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "while_held") {
			t.Errorf("%v: want a while_held refusal, got %v", s, err)
		}
	}
}

// The running engine finishes and says hello again when what an app holds
// changes, only when it has a while_held server.
func TestWatchReloadsOnOffers(t *testing.T) {
	resetOffers(t)
	for _, tc := range []struct {
		cfg  string
		want bool
	}{
		{`{"servers":[{"name":"app","url":"http://127.0.0.1:9/mcp","while_held":true}]}`, true},
		{`{"servers":[{"name":"plain","command":["true"]}]}`, false},
	} {
		e := openWith(t, tc.cfg)
		ctx, cancel := context.WithCancel(context.Background())
		why := make(chan *Reload, 1)
		done := make(chan struct{})
		go func() { e.watch(ctx, cancel, why); close(done) }()
		time.Sleep(20 * time.Millisecond)
		offers.Lock()
		offersChanged()
		offers.Unlock()
		select {
		case r := <-why:
			if !tc.want || !r.Offers || r.Error() != "the tools an app offers on this machine changed" {
				t.Fatalf("%s: reload %+v", tc.cfg, r)
			}
		case <-time.After(300 * time.Millisecond):
			if tc.want {
				t.Fatalf("%s: no reload", tc.cfg)
			}
		}
		cancel()
		<-done
	}
}

func TestSameCards(t *testing.T) {
	a := map[string]json.RawMessage{"x": json.RawMessage(`{"v":1}`), "y": nil}
	if !sameCards(a, map[string]json.RawMessage{"x": json.RawMessage(`{"v":1}`), "y": nil}) {
		t.Fatal("same")
	}
	if sameCards(a, map[string]json.RawMessage{"x": json.RawMessage(`{"v":2}`), "y": nil}) || sameCards(a, map[string]json.RawMessage{"x": json.RawMessage(`{"v":1}`)}) {
		t.Fatal("different")
	}
}
