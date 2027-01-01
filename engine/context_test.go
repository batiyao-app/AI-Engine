package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// reader is a text tool on a model that reads only so many words of a
// question: one that lost the beginning, or the middle, doesn't say so.
type reader struct {
	name, host string
	context    any // its _meta batiyao/context
	longest    int // its maxLength for prompt; 0: as published
	reads      int // words; 0: all
	keepsStart bool
	refuses    bool // a text that is too long, as it should
}

func (r reader) answer(prompt string) any {
	words := strings.Fields(prompt)
	if r.reads > 0 && len(words) > r.reads {
		if r.refuses {
			return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "too long"}},
				"structuredContent": map[string]any{"code": "INVALID_INPUT", "message": "It takes about 900 characters of such a text."}}
		}
		cut := len(words) - r.reads
		if r.keepsStart { // and the end: what is in between goes
			at := r.reads / 2
			words = append(words[:at:at], words[at+cut:]...)
		} else {
			words = words[cut:]
		}
	}
	said := []string{"I see"}
	for i := 3; i < len(words); i++ {
		if words[i-1] == "is" && words[i-2] == "word" && words[i-3] == "code" {
			said = append(said, strings.Trim(words[i], "."))
		}
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Join(said, " ")}}}
}

// Tool Spec 1.23: a model's window is tried before Batiyao hears of it.
func TestContextIsTried(t *testing.T) {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	kind, _ := s.MCPKind("text.generate")
	says := map[string]any{"window": 8192, "answer": 2048}
	all := []reader{
		{name: "honest", context: says},
		{name: "long", context: map[string]any{"window": 32768, "answer": 4096}, longest: 100000},
		{name: "forgets", context: says, reads: 3000},
		{name: "skips", context: says, reads: 3000, keepsStart: true},
		{name: "refuses", context: says, reads: 3000, refuses: true},
		{name: "silent"},
		{name: "unread", context: map[string]any{"window": 8192}},
		{name: "short", context: map[string]any{"window": 32768, "answer": 4096}},
		{name: "provider", host: "external:acme", context: says, reads: 3000},
	}
	var mu sync.Mutex
	longest := map[string]int{} // tool: the longest question it got
	var tools []map[string]any
	for _, r := range all {
		model := "words-" + r.name
		if r.host != "" {
			model = "acme/" + model
		}
		meta := map[string]any{"batiyao/kind": "text.generate", "batiyao/model": model}
		if r.host != "" {
			meta["batiyao/host"] = r.host
		}
		if r.context != nil {
			meta[spec.ContextMeta] = r.context
		}
		schema := json.RawMessage(kind.InputSchema)
		if r.longest > 0 {
			var m map[string]any
			_ = json.Unmarshal(schema, &m)
			m["properties"].(map[string]any)["prompt"].(map[string]any)["maxLength"] = r.longest
			schema, _ = json.Marshal(m)
		}
		tools = append(tools, map[string]any{"name": r.name, "inputSchema": schema, "_meta": meta})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string
				Arguments struct{ Prompt string }
			} `json:"params"`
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
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "words"}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "tools/call":
			mu.Lock()
			longest[m.Params.Name] = max(longest[m.Params.Name], len(m.Params.Arguments.Prompt))
			mu.Unlock()
			i := slices.IndexFunc(all, func(r reader) bool { return r.name == m.Params.Name })
			result = all[i].answer(m.Params.Arguments.Prompt)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
	}))
	defer srv.Close()
	home := t.TempDir()
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	var mine []string
	say := func(x string) { mine = append(mine, x) }
	reports, err := e.Add(context.Background(), MCPServer{Name: "words", URL: srv.URL}, true, say)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{ // tool: what its report warns of; "": nothing
		"honest": "", "long": "", "silent": "", "unread": "", "short": "", "provider": "",
		"forgets": "at its very beginning", "skips": "in its middle",
		"refuses": "INVALID_INPUT (It takes about 900 characters of such a text.)",
	}
	for _, r := range reports {
		w, ok := want[r.Tool]
		if !ok || !r.OK || (r.Warning == "") != (w == "") || !strings.Contains(r.Warning, w) {
			t.Errorf("%s: ok %v, warning %q, problem %q", r.Tool, r.OK, r.Warning, r.Problem)
		}
		delete(want, r.Tool)
	}
	if len(want) > 0 {
		t.Errorf("no report for %v", want)
	}
	// What Batiyao hears: every tool, and only the windows that were not
	// found wrong. One that can't be read goes on as written.
	if e, err = Open(home); err != nil {
		t.Fatal(err)
	}
	heard := map[string]string{}
	for _, x := range e.tools {
		b, _ := json.Marshal(x) // as it goes out
		var sent struct{ Context json.RawMessage }
		_ = json.Unmarshal(b, &sent)
		heard[strings.TrimPrefix(x.Name, "words/")] = string(sent.Context)
	}
	for name, w := range map[string]string{
		"honest": `{"answer":2048,"window":8192}`, "provider": `{"answer":2048,"window":8192}`, "unread": `{"window":8192}`,
		"forgets": "", "skips": "", "refuses": "", "silent": "",
	} {
		if got, ok := heard[name]; !ok || got != w {
			t.Errorf("%s: Batiyao hears %q (%v), want %q", name, got, ok, w)
		}
	}
	if longest["provider"] > 1000 {
		t.Errorf("add sent a provider's model %d characters", longest["provider"])
	}
	if longest["long"] < 99000 || longest["long"] > 100000 {
		t.Errorf("a tool that takes 100,000 characters was tried with %d", longest["long"])
	}
	if said := strings.Join(mine, "\n"); strings.Count(said, "larger maxLength") != 1 || !strings.Contains(said, "Note: short (text.generate): its model holds 32768 tokens, but it takes at most 20000 characters") {
		t.Errorf("about the length: %s", said)
	}
	if n := e.ListingNotes(nil); !slices.ContainsFunc(n, func(n spec.ListingNote) bool {
		return n.Code == spec.NoteMetaNotRead && n.Tool == "words/unread" && n.About["meta"] == spec.ContextMeta
	}) {
		t.Errorf("notes: %+v", n)
	}

	// selftest, before adding: a window that isn't so is a failed case, at a
	// provider too.
	clear(longest)
	_, cases, err := e.SelfTest(context.Background(), &MCPServer{Name: "words", URL: srv.URL}, "", say)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range cases {
		if strings.Contains(c.Case, "characters of prompt") {
			t.Errorf("the longest text is sent twice: %s, %s", c.Tool, c.Case)
		}
		if strings.HasPrefix(c.Case, "reads ") {
			if got[c.Tool] = c.Problem; c.OK != (c.Problem == "") {
				t.Errorf("%s: %+v", c.Tool, c)
			}
		} else if !c.OK {
			t.Errorf("%s, %s: %s", c.Tool, c.Case, c.Problem)
		}
	}
	for name, w := range map[string]string{"honest": "", "long": "", "short": "", "forgets": "at its very beginning", "skips": "in its middle",
		"refuses": "this text fits what it says it reads", "provider": "at its very beginning"} {
		if p, ok := got[name]; !ok || (p == "") != (w == "") || !strings.Contains(p, w) {
			t.Errorf("selftest of %s: %q (%v)", name, p, ok)
		}
	}
	if longest["long"] != 100000 {
		t.Errorf("selftest sent %d characters, not as many as the tool takes", longest["long"])
	}
	for _, name := range []string{"silent", "unread"} {
		if _, ok := got[name]; ok {
			t.Errorf("selftest tried a window %s doesn't say", name)
		}
	}
}

// Without sample calls (add --no-try) nothing is tried, and the window goes
// on as the tool says it.
func TestContextWithoutTrying(t *testing.T) {
	calls := 0
	s, _ := spec.Load()
	kind, _ := s.MCPKind("text.transform")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int
			Method string
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "words"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "t", "inputSchema": json.RawMessage(kind.InputSchema),
				"_meta": map[string]any{"batiyao/kind": "text.transform", "batiyao/model": "m-1", spec.ContextMeta: map[string]int{"window": 4096, "answer": 1024}}}}}
		case "tools/call":
			calls++
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
	}))
	defer srv.Close()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(context.Background(), MCPServer{Name: "w", URL: srv.URL}, false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || len(e.cfg.Tools) != 1 || !strings.Contains(string(e.cfg.Tools[0].Context), `4096`) {
		t.Errorf("%d calls, %+v", calls, e.cfg.Tools)
	}
}

// An add stopped while a long text is read changes nothing.
func TestStoppedWhileReading(t *testing.T) {
	s, _ := spec.Load()
	kind, _ := s.MCPKind("text.generate")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int
			Method string
			Params struct{ Arguments struct{ Prompt string } }
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "words"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "t", "inputSchema": json.RawMessage(kind.InputSchema),
				"_meta": map[string]any{"batiyao/kind": "text.generate", "batiyao/model": "m-1", spec.ContextMeta: map[string]int{"window": 8192, "answer": 1024}}}}}
		case "tools/call":
			if len(m.Params.Arguments.Prompt) > 5000 {
				stop()
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "Hello."}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
	}))
	defer srv.Close()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Add(ctx, MCPServer{Name: "w", URL: srv.URL}, true, func(string) {}); err == nil || !strings.Contains(err.Error(), "stopped before every tool was tried") {
		t.Errorf("stopped: %v", err)
	}
	if len(e.cfg.Tools) != 0 {
		t.Errorf("enrolled all the same: %+v", e.cfg.Tools)
	}
}
