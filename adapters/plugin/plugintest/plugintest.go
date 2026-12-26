// Package plugintest is a pretend GitHub with one small plugin, for tests.
package plugintest

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/plugin"
)

// Address is where the plugin is.
const Address = "https://github.com/acme/echo"

// Code is the plugin: it answers whatever it is asked, and keeps a count.
const Code = `
const { serve, config: c, storage } = batiyao.plugin;
const ok = (id, result) => ({ jsonrpc: '2.0', id, result });
serve(async (m) => {
  if (m.method === 'initialize') return ok(m.id, { protocolVersion: m.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'echo', version: 'VERSION' } });
  if (m.method === 'tools/list') return ok(m.id, { tools: ['write', 'write_more', 'chat_only'].map((name) => ({ name, inputSchema: { type: 'object' } })) });
  if (m.method !== 'tools/call') return m.id === undefined ? null : { jsonrpc: '2.0', id: m.id, error: { code: -32601, message: 'no' } };
  console.log('\u001b[31mprompt:', m.params.arguments.prompt);
  if (c.mode === 'broken') return ok(m.id, { isError: true, content: [{ type: 'text', text: 'broken' }], structuredContent: { code: 'INTERNAL', message: 'broken' } });
  if (m.params.arguments.prompt === 'signed in?') return ok(m.id, { content: [{ type: 'text', text: String(await batiyao.plugin.signedIn('acme')) }] });
  const n = Number((await storage.get('n')) || 0) + 1;
  await storage.set('n', String(n));
  return ok(m.id, { content: [{ type: 'text', text: 'VERSION call ' + n + ' token ' + (c.token || 'none') }] });
});`

// GitHub is the pretend one.
type GitHub struct {
	mu     sync.Mutex
	Tag    string
	Commit string
	Files  map[string][]byte            // by path, at Commit
	Older  map[string]map[string][]byte // by commit
	Forks  map[string]bool              // the ones in Older that are someone else's
	Asked  int                          // requests it had
	Full   bool                         // its API answers no more requests for 20 minutes
}

// Tool is one of the manifest's; with a model, it is marked as writing text.
func Tool(name, model string) map[string]any {
	t := map[string]any{"name": name, "description": "Writes.", "annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false},
		"inputSchema": map[string]any{"type": "object", "required": []any{"prompt"}, "properties": map[string]any{"prompt": map[string]any{"type": "string"}}}}
	if model != "" {
		t["_meta"] = map[string]any{"batiyao/kind": "text.generate", "batiyao/model": model, "batiyao/host": "external:acme"}
	}
	return t
}

// More gives the plugin a second marked tool.
func More(m map[string]any) {
	m["tools"] = append(m["tools"].([]any), Tool("write_more", "acme/echo-2"))
}

// Manifest is the plugin's, changed by edit.
func Manifest(version string, edit func(map[string]any)) []byte {
	m := map[string]any{
		"batiyao_plugin": "1.1", "name": "echo", "display_name": "Echo", "version": version, "description": "Says it back.",
		"author": map[string]any{"name": "Acme", "url": "https://acme.example"}, "repository": Address, "license": "MIT",
		"privacy_policy": "https://acme.example/privacy", "age_rating": "4+", "icon": "icon.png", "entry_point": "index.js",
		"files": []any{"index.js"}, "tools": []any{Tool("write", "acme/echo"), Tool("chat_only", "")}, "storage": true, "capabilities": []any{},
		"user_config": map[string]any{
			"token": map[string]any{"type": "string", "title": "Token", "sensitive": true, "required": true, "sent_to": []any{"https://api.acme.com"}},
			"mode":  map[string]any{"type": "string", "title": "Mode"},
		},
		"allowed_hosts": []any{"https://api.acme.com"}, "host_purposes": map[string]any{"https://api.acme.com": "Writes the text."},
	}
	if edit != nil {
		edit(m)
	}
	b, _ := json.Marshal(m)
	return b
}

// SignIn gives the plugin a sign-in, at the service StartService starts.
func SignIn(m map[string]any) {
	m["batiyao_plugin"] = "1.2"
	m["allowed_hosts"] = append(m["allowed_hosts"].([]any), "https://example.com")
	m["host_purposes"].(map[string]any)["https://example.com"] = "Signs you in."
	m["sign_in"] = []any{map[string]any{"id": "acme", "title": "Sign in to Acme", "authorization_endpoint": "https://accounts.example.net/auth",
		"token_endpoint": "https://example.com/token", "client_id": "abc", "scopes": []any{"write"}, "sent_to": []any{"https://api.acme.com"}}}
}

// StartService answers that sign-in's token requests until the test ends.
func StartService(t *testing.T) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" || r.FormValue("code") != "good" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"t0ken-secret","token_type":"Bearer","refresh_token":"r"}`)
	}))
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	plugin.TestRoots = roots
	plugin.TestDial = func(ctx context.Context, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	t.Cleanup(func() { plugin.TestDial, plugin.TestRoots = nil, nil; srv.Close() })
}

// Back is the address a sign-in's page ends on: with an error, or a code.
func Back(page, code string) string {
	u, _ := url.Parse(page)
	q := url.Values{"state": {u.Query().Get("state")}, "code": {code}}
	if code == "" {
		q = url.Values{"state": q["state"], "error": {"access_denied"}}
	}
	return plugin.ReturnAddress + "?" + q.Encode()
}

// Publish puts a version of the plugin there as the newest release.
func (g *GitHub) Publish(version string, edit func(map[string]any)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.Commit != "" {
		g.Older[g.Commit] = g.Files
	}
	var icon bytes.Buffer
	_ = png.Encode(&icon, image.NewGray(image.Rect(0, 0, 256, 256)))
	g.Tag, g.Commit = "v"+version, fmt.Sprintf("%040x", len(g.Older)+0xabc)
	g.Files = map[string][]byte{plugin.ManifestFile: Manifest(version, edit), "icon.png": icon.Bytes(), "index.js": []byte(strings.ReplaceAll(Code, "VERSION", version))}
}

// Start serves version 1.0.0 of the plugin as GitHub until the test ends.
func Start(t *testing.T) *GitHub {
	t.Helper()
	g := &GitHub{Older: map[string]map[string][]byte{}, Forks: map[string]bool{}}
	g.Publish("1.0.0", nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.Asked++
		p := strings.ToLower(r.URL.Path)
		if g.Full && strings.HasPrefix(p, "/api/") {
			w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(20*time.Minute).Unix(), 10))
			w.WriteHeader(403)
			return
		}
		switch {
		case p == "/api/repos/acme/echo/releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q}`, g.Tag)
			return
		case p == "/api/repos/acme/echo":
			fmt.Fprint(w, `{"default_branch":"main"}`)
			return
		case strings.HasPrefix(p, "/api/repos/acme/echo/compare/main..."):
			status := "ahead" // a fork's
			if c := strings.TrimPrefix(p, "/api/repos/acme/echo/compare/main..."); c == g.Commit || g.Older[c] != nil && !g.Forks[c] {
				status = "behind"
			}
			fmt.Fprintf(w, `{"status":%q}`, status)
			return
		case p == "/api/repos/acme/echo/commits/tags/"+strings.ToLower(g.Tag):
			fmt.Fprint(w, g.Commit)
			return
		case strings.HasPrefix(p, "/api/repos/acme/echo/commits/"):
			c := strings.TrimPrefix(p, "/api/repos/acme/echo/commits/")
			if c == g.Commit || g.Older[c] != nil {
				fmt.Fprint(w, c)
				return
			}
		case strings.HasPrefix(p, "/raw/acme/echo/"):
			c, f, _ := strings.Cut(r.URL.Path[len("/raw/acme/echo/"):], "/")
			files := g.Older[c]
			if c == g.Commit {
				files = g.Files
			}
			if b, ok := files[f]; ok {
				_, _ = w.Write(b)
				return
			}
		}
		w.WriteHeader(404)
	}))
	api, raw := plugin.GitHubAPI, plugin.GitHubRaw
	plugin.GitHubAPI, plugin.GitHubRaw = srv.URL+"/api", srv.URL+"/raw"
	t.Cleanup(func() { plugin.GitHubAPI, plugin.GitHubRaw = api, raw; srv.Close() })
	return g
}
