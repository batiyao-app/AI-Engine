package engine

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
	"github.com/batiyao-app/AI-Engine/adapters/comfyui"
	"github.com/batiyao-app/AI-Engine/adapters/plugin"
)

// With BATIYAO_TEST_STDIO_MCP set, the test binary is a tiny stdio MCP
// server whose one tool answers with its process id.
func TestMain(m *testing.M) {
	if os.Getenv("BATIYAO_TEST_STDIO_MCP") != "" {
		serveStdioPID()
		return
	}
	if len(os.Args) > 3 && os.Args[1] == "adapter" && os.Args[2] == "plugin" {
		if err := plugin.Command(context.Background(), os.Args[3:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "adapter" && os.Args[2] == "comfyui" {
		if err := comfyui.Serve(context.Background(), os.Args[3], os.Args[4], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "adapter" && os.Args[2] == "chatgpt" {
		// The engine started its built-in adapter (here: the test binary).
		chatgpt.APIBase, chatgpt.AuthBase = os.Getenv("BATIYAO_TEST_OPENAI_API"), os.Getenv("BATIYAO_TEST_OPENAI_AUTH")
		if err := chatgpt.Serve(context.Background(), chatgpt.Account{Home: os.Args[3], Name: os.Args[4]}, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func serveStdioPID() {
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				RequestID *int `json:"requestId"`
				Arguments struct {
					Wait bool `json:"wait"`
				} `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "notifications/cancelled" && m.Params.RequestID != nil {
			_ = os.WriteFile(os.Getenv("BATIYAO_TEST_CANCELLED"), []byte(fmt.Sprint(*m.Params.RequestID)), 0o600)
		}
		if m.ID == nil || m.Params.Arguments.Wait {
			continue // a notification, or a call that waits to be cancelled
		}
		var result any = map[string]any{}
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "pid"}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprint(os.Getpid())}}}
		case "resources/read":
			// One resource: the file BATIYAO_TEST_FILE, as the tool t's
			// cover.jpg (TestFileFrame).
			var p struct {
				Params struct {
					URI string `json:"uri"`
				} `json:"params"`
			}
			_ = json.Unmarshal(sc.Bytes(), &p)
			b, err := os.ReadFile(os.Getenv("BATIYAO_TEST_FILE"))
			if err != nil || p.Params.URI != "batiyao-file://t/cover.jpg" {
				out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "error": map[string]any{"code": -32002, "message": "resource not found"}})
				fmt.Println(string(out))
				continue
			}
			result = map[string]any{"contents": []any{map[string]any{"uri": p.Params.URI, "mimeType": "image/jpeg", "blob": base64.StdEncoding.EncodeToString(b)}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		fmt.Println(string(out))
	}
}

func textOf(t *testing.T, raw json.RawMessage) string {
	var r struct {
		Content []struct{ Text string } `json:"content"`
	}
	if json.Unmarshal(raw, &r) != nil || len(r.Content) != 1 {
		t.Fatalf("result: %s", raw)
	}
	return r.Content[0].Text
}

func engineWith(t *testing.T, srv MCPServer, host string) (*Engine, EnrolledTool) {
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := EnrolledTool{Server: srv.Name, Name: "t", Kind: "text.generate", Model: "m-1", Host: host}
	e.cfg.Servers, e.cfg.Tools = []MCPServer{srv}, []EnrolledTool{tool}
	t.Cleanup(func() {
		for name := range e.clients {
			e.dropClient(name)
		}
	})
	return e, tool
}

// Each request to a Streamable HTTP server is a session of its own: a new
// initialize, one tools/call on that session, then DELETE of it.
func TestEveryHTTPCallIsItsOwnSession(t *testing.T) {
	var mu sync.Mutex
	n := 0
	calls := map[string]int{} // tools/call per session
	open := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sid := r.Header.Get("Mcp-Session-Id")
		if r.Method == http.MethodDelete {
			if !open[sid] {
				t.Errorf("DELETE of unknown session %q", sid)
			}
			delete(open, sid)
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
			n++
			sid = fmt.Sprintf("s%d", n)
			open[sid] = true
			w.Header().Set("Mcp-Session-Id", sid)
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "s"}}
		case "tools/call":
			if !open[sid] {
				t.Errorf("tools/call on session %q that isn't open", sid)
			}
			calls[sid]++
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": sid}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	defer srv.Close()

	// Local and remote HTTP servers alike.
	for _, host := range []string{"", "external:openai"} {
		e, tool := engineWith(t, MCPServer{Name: "h", URL: srv.URL}, host)
		seen := map[string]bool{}
		for i := 0; i < 3; i++ {
			res, err := e.runTool(context.Background(), tool, json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			sid := textOf(t, res)
			if seen[sid] {
				t.Fatalf("host %q: session %s used by two requests", host, sid)
			}
			seen[sid] = true
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(open) != 0 {
		t.Errorf("sessions left open: %v", open)
	}
	for sid, c := range calls {
		if c != 1 {
			t.Errorf("session %s had %d calls, want 1", sid, c)
		}
	}
	if len(calls) != 6 {
		t.Errorf("%d sessions for 6 requests", len(calls))
	}
}

// A stdio server with a remote or external tool is started fresh for each
// request; one with only local tools keeps running (models stay loaded).
func TestStdioSessions(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BATIYAO_TEST_STDIO_MCP", "1")
	for _, c := range []struct {
		host  string
		fresh bool
	}{{"", false}, {"remote", true}, {"external:openai", true}} {
		e, tool := engineWith(t, MCPServer{Name: "p", Command: []string{exe}}, c.host)
		pids := map[string]bool{}
		for i := 0; i < 3; i++ {
			res, err := e.runTool(context.Background(), tool, json.RawMessage(`{}`))
			if err != nil {
				t.Fatal(err)
			}
			pids[textOf(t, res)] = true
		}
		if want := map[bool]int{true: 3, false: 1}[c.fresh]; len(pids) != want {
			t.Errorf("host %q: %d processes for 3 requests, want %d", c.host, len(pids), want)
		}
	}
}

// Server, 2026-12-22: when Batiyao cancels a task (or it runs out of
// time), the engine tells the server with notifications/cancelled.
func TestCancelledIsSent(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "cancelled")
	t.Setenv("BATIYAO_TEST_STDIO_MCP", "1")
	t.Setenv("BATIYAO_TEST_CANCELLED", marker)
	e, tool := engineWith(t, MCPServer{Name: "p", Command: []string{exe}}, "")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := e.runTool(ctx, tool, json.RawMessage(`{"wait": true}`)); err == nil {
		t.Fatal("a call that never answers returned")
	}
	for i := 0; i < 40; i++ {
		if b, err := os.ReadFile(marker); err == nil {
			if string(b) != "2" { // 1 was initialize
				t.Errorf("cancelled request %s, want 2", b)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("no notifications/cancelled")
}
