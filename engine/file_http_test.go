package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

// fileMCP is a Streamable HTTP server serving one template's files as MCP
// resources, counting its sessions and the reads in each.
type fileMCP struct {
	*httptest.Server
	mu      sync.Mutex
	files   map[string][]byte // uri → bytes
	reads   map[string]int    // session → resources/read
	deleted map[string]bool
	n       int
	fail    int // requests still to answer 503
}

func newFileMCP(t *testing.T, files map[string][]byte) *fileMCP {
	t.Helper()
	m := &fileMCP{files: files, reads: map[string]int{}, deleted: map[string]bool{}}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.fail > 0 {
			m.fail--
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		sid := r.Header.Get("Mcp-Session-Id")
		if r.Method == http.MethodDelete {
			m.deleted[sid] = true
			return
		}
		var msg struct {
			ID     *int `json:"id"`
			Method string
			Params struct{ URI string }
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch msg.Method {
		case "initialize":
			m.n++
			sid = "s" + strings.Repeat("i", m.n)
			w.Header().Set("Mcp-Session-Id", sid)
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"resources": map[string]any{}}, "serverInfo": map[string]any{"name": "app"}}
		case "resources/read":
			if sid == "" || m.deleted[sid] {
				http.Error(w, "no session", http.StatusNotFound)
				return
			}
			m.reads[sid]++
			b, ok := m.files[msg.Params.URI]
			if !ok {
				out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "error": map[string]any{"code": -32002, "message": "Resource not found"}})
				w.Header().Set("Content-Type", "application/json")
				w.Write(out)
				return
			}
			result = map[string]any{"contents": []any{map[string]any{"uri": msg.Params.URI, "mimeType": "image/jpeg", "blob": base64.StdEncoding.EncodeToString(b)}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	t.Cleanup(m.Close)
	return m
}

// Found in the owner's live check, 2026-12-24: the desktop app's template
// server is a Streamable HTTP server on 127.0.0.1, and the engine answered
// every file Batiyao asked for with "This tool serves no files", so the
// check never started. A template on an HTTP server has its files read in
// a session of their own, each opened for the file and closed after, at
// the address the app named for this run, and a closed app is offline.
func TestFileFrameOverHTTP(t *testing.T) {
	resetOffers(t)
	jpg := func(n int) []byte {
		var b bytes.Buffer
		_ = jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, n, n)), nil)
		return b.Bytes()
	}
	cover, preview := jpg(16), jpg(24)
	entry := func(name string, b []byte) map[string]any {
		s := sha256.Sum256(b)
		return map[string]any{"file": name, "mime_type": "image/jpeg", "bytes": len(b), "sha256": hex.EncodeToString(s[:])}
	}
	raw, err := os.ReadFile("../spec/v1/samples/templates/valid/kite-festival.card.json")
	if err != nil {
		t.Fatal(err)
	}
	var c map[string]any
	_ = json.Unmarshal(raw, &c)
	c["cover"], c["preview"] = entry("cover.jpg", cover), entry("preview.jpg", preview)
	card, _ := json.Marshal(c)

	ask := func(e *Engine, tool EnrolledTool, name string) protocol.Frame {
		var got protocol.Frame
		e.file(context.Background(), protocol.Frame{Type: protocol.FrameFile, ID: "f-" + name, Tool: tool.ID(), Name: name}, func(f protocol.Frame) error { got = f; return nil })
		if got.Error == nil {
			if err := protocol.Verify(e.signer.PublicKey(), protocol.PurposeFile, protocol.FileMessage("f-"+name, tool.ID(), name, got.SHA256), *got.Signature); err != nil {
				t.Errorf("%s: signature: %v", name, err)
			}
		}
		return got
	}
	setup := func(srv MCPServer) (*Engine, EnrolledTool) {
		e, tool := engineWith(t, srv, "local")
		tool.Name, tool.Kind, tool.Template = "tpl_x", spec.TemplateKind, card
		e.cfg.Tools = []EnrolledTool{tool}
		e.byID[tool.ID()] = tool
		return e, tool
	}
	files := map[string][]byte{spec.FileURI("tpl_x", "cover.jpg"): cover, spec.FileURI("tpl_x", "preview.jpg"): preview}

	t.Run("a server with a URL", func(t *testing.T) {
		m := newFileMCP(t, files)
		e, tool := setup(MCPServer{Name: "web", URL: m.URL + "/mcp"})
		got := ask(e, tool, "cover.jpg")
		if got.Error != nil || !bytes.Equal(got.Data, cover) || got.MimeType != "image/jpeg" {
			t.Fatalf("cover: error %s, %d bytes", got.Error, len(got.Data))
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.n != 1 || m.reads["si"] != 1 || !m.deleted["si"] {
			t.Errorf("sessions %d, reads %v, deleted %v: want one session, one read, then DELETE", m.n, m.reads, m.deleted)
		}
		if len(e.clients) != 0 {
			t.Errorf("a client was kept for an HTTP server: %v", e.clients)
		}
	})

	t.Run("an app's server, at this run's address, all files at once", func(t *testing.T) {
		m := newFileMCP(t, files)
		// The saved address is a stand-in; the app names this run's.
		e, tool := setup(MCPServer{Name: "app", URL: "http://127.0.0.1:1/mcp", WhileHeld: true})
		if got := ask(e, tool, "cover.jpg"); got.Error == nil || !strings.Contains(string(got.Error), OfflineMessage) {
			t.Fatalf("before the app holds it: %s, want the offline answer", got.Error)
		}
		offers.Lock()
		offers.held["app"] = &heldOffer{n: 1, url: m.URL + "/mcp"}
		offers.Unlock()
		var wg sync.WaitGroup
		got := make([]protocol.Frame, 4)
		for i := range got {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				got[i] = ask(e, tool, []string{"cover.jpg", "preview.jpg"}[i%2])
			}(i)
		}
		wg.Wait()
		for i, g := range got {
			want := [][]byte{cover, preview}[i%2]
			if g.Error != nil || !bytes.Equal(g.Data, want) {
				t.Errorf("read %d: error %s, %d bytes", i, g.Error, len(g.Data))
			}
		}
		m.mu.Lock()
		if m.n != len(got) {
			t.Errorf("%d sessions for %d reads: want one each", m.n, len(got))
		}
		m.mu.Unlock()
		// The app closes: offline, not a fault of the machine's.
		offers.Lock()
		offers.held["app"].n = 0
		offers.Unlock()
		if g := ask(e, tool, "cover.jpg"); g.Error == nil || !strings.Contains(string(g.Error), OfflineMessage) {
			t.Errorf("after the app closed: %s, want the offline answer", g.Error)
		}
	})

	t.Run("a first try that fails is tried once more", func(t *testing.T) {
		m := newFileMCP(t, files)
		m.fail = 1
		e, tool := setup(MCPServer{Name: "web", URL: m.URL + "/mcp"})
		if g := ask(e, tool, "cover.jpg"); g.Error != nil || !bytes.Equal(g.Data, cover) {
			t.Fatalf("after one 503: error %s, %d bytes", g.Error, len(g.Data))
		}
		m.fail = 2 // both tries fail: the machine's fault, said once
		if g := ask(e, tool, "cover.jpg"); g.Error == nil || !strings.Contains(string(g.Error), "INTERNAL") {
			t.Errorf("after two 503s: %s", g.Error)
		}
	})

	t.Run("a file it doesn't serve, or that doesn't match the card", func(t *testing.T) {
		m := newFileMCP(t, map[string][]byte{spec.FileURI("tpl_x", "cover.jpg"): jpg(20)})
		e, tool := setup(MCPServer{Name: "web", URL: m.URL + "/mcp"})
		for _, name := range []string{"cover.jpg", "preview.jpg", "secrets.txt"} {
			if g := ask(e, tool, name); g.Error == nil || g.Data != nil {
				t.Errorf("%s: served", name)
			}
		}
	})
}
