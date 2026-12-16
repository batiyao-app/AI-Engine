package engine

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

func TestCheckURL(t *testing.T) {
	for _, c := range []struct {
		url   string
		ok    bool
		local bool
	}{
		{"http://127.0.0.1:9100/mcp", true, true},
		{"http://localhost:9100/mcp", true, true},
		{"http://[::1]:9100/mcp", true, true},
		{"https://gpu.example.com/mcp", true, false},
		{"http://gpu.example.com/mcp", false, false},
		{"http://192.168.1.20:9100/mcp", false, false},
		{"https://me:secret@gpu.example.com/mcp", false, false},
		{"ftp://gpu.example.com/mcp", false, false},
	} {
		s := MCPServer{URL: c.url}
		if err := s.CheckURL(); (err == nil) != c.ok {
			t.Errorf("CheckURL(%s) = %v, want ok=%v", c.url, err, c.ok)
		}
		if s.OnThisMachine() != c.local {
			t.Errorf("OnThisMachine(%s) = %v", c.url, !c.local)
		}
	}
	if !(MCPServer{Command: []string{"my-mcp"}}).OnThisMachine() {
		t.Error("a command the engine starts runs on this machine")
	}
}

// remoteMCP is an HTTPS MCP server that wants a bearer token, with tools
// declaring (or not) where they run.
func remoteMCP(t *testing.T) *httptest.Server {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := s.MCPKind("image.generate")
	tool := func(name, host, model string) map[string]any {
		meta := map[string]any{"batiyao/kind": "image.generate", "batiyao/model": model}
		if host != "" {
			meta["batiyao/host"] = host
		}
		return map[string]any{"name": name, "inputSchema": json.RawMessage(k.InputSchema), "_meta": meta}
	}
	tools := []map[string]any{
		tool("undeclared", "", "my-flux"),
		tool("says_local", "local", "my-flux"),
		tool("on_my_vm", "remote", "my-flux"),
		tool("via_openai", "external:openai", "openai/gpt-image-2"),
		tool("via_openai_unnamed", "external:openai", "gpt-image-2"),
		tool("bad_host", "cloud", "my-flux"),
	}
	return httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t0k" {
			w.WriteHeader(http.StatusUnauthorized)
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
		var result any = map[string]any{}
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "remote"}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
}

// reachAs sends requests for any host to srv, trusting its certificate
// (which names example.com), so a test can stand in for a remote server.
func reachAs(t *testing.T, srv *httptest.Server) {
	base := srv.Client().Transport.(*http.Transport).Clone()
	base.TLSClientConfig = base.TLSClientConfig.Clone()
	base.DialTLSContext = nil
	base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	old := mcpTransport
	mcpTransport = base
	t.Cleanup(func() { mcpTransport = old })
}

func TestAddRemoteServer(t *testing.T) {
	srv := remoteMCP(t)
	defer srv.Close()
	reachAs(t, srv)
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote := MCPServer{Name: "vm", URL: "https://example.com/mcp"}

	// Without its credentials the server refuses.
	if _, err := e.Add(context.Background(), remote, false, func(string) {}); err == nil {
		t.Fatal("added a server that answered 401")
	}

	remote.Headers = map[string]string{"Authorization": "Bearer t0k"}
	reports, err := e.Add(context.Background(), remote, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ToolReport{}
	for _, r := range reports {
		got[r.Tool] = r
	}
	for name, want := range map[string]string{
		"undeclared":         "must say remote",
		"says_local":         "must say remote",
		"on_my_vm":           "",
		"via_openai":         "",
		"via_openai_unnamed": "openai/gpt-image-2",
		"bad_host":           "not local, remote or external",
	} {
		r := got[name]
		if want == "" && !r.OK {
			t.Errorf("%s refused: %s", name, r.Problem)
		}
		if want != "" && (r.OK || !strings.Contains(r.Problem, want)) {
			t.Errorf("%s: want a problem about %q, got %+v", name, want, r)
		}
	}

	hosts := map[string]string{}
	for _, tl := range e.Config().Tools {
		hosts[tl.Name] = tl.Host
	}
	if len(hosts) != 2 || hosts["on_my_vm"] != "remote" || hosts["via_openai"] != "external:openai" {
		t.Fatalf("enrolled: %+v", e.Config().Tools)
	}
	if e.Config().Servers[0].Headers["Authorization"] != "Bearer t0k" {
		t.Error("the server's credentials were not kept")
	}

	// Reopened, it tells Batiyao where each tool runs and takes one at a time.
	e2, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range e2.tools {
		if tl.Host == "" {
			t.Errorf("%s offered without its host", tl.Name)
		}
	}
	if e2.Capacity() != 1 {
		t.Errorf("capacity with remote tools = %d, want 1", e2.Capacity())
	}

	// Plain http to another machine is refused before connecting.
	if _, err := e.Add(context.Background(), MCPServer{URL: "http://example.com/mcp"}, false, func(string) {}); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("plain http to another machine: %v", err)
	}
}

func TestLocalToolMayDeclareExternal(t *testing.T) {
	// A server on this machine may itself call a provider: it says so.
	srv := remoteMCP(t)
	defer srv.Close()
	reachAs(t, srv)
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reports, err := e.Add(context.Background(), MCPServer{Name: "here", URL: "https://127.0.0.1/mcp", Headers: map[string]string{"Authorization": "Bearer t0k"}}, false, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reports {
		if r.Tool == "undeclared" && !r.OK {
			t.Errorf("a tool on this machine needs no batiyao/host: %s", r.Problem)
		}
		if r.Tool == "via_openai" && !r.OK {
			t.Errorf("a local server calling a provider refused: %s", r.Problem)
		}
	}
}
