package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// server is a text server of one sort: paths it knows, and the requests it
// got.
func server(t *testing.T, answers map[string]any) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := answers[r.URL.Path]
		if r.Method == http.MethodPost {
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			b["path"] = r.URL.Path
			got = append(got, b)
			if f, is := a.(func(map[string]any) (int, any)); is {
				status, x := f(b)
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(x)
				return
			}
		}
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(a)
	}))
	t.Cleanup(s.Close)
	return s, &got
}

func chat(text string) map[string]any {
	return map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": text}}}}
}

// said is what the two tools say of the model, and the most characters of
// a prompt and of a text.
func said(t *testing.T, m *model) (*spec.Context, int, int) {
	t.Helper()
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	var c *spec.Context
	lengths := map[string]int{}
	for _, x := range tools(s, m) {
		meta, kind := x["_meta"].(map[string]any), ""
		kind = meta["batiyao/kind"].(string)
		schema := x["inputSchema"].(json.RawMessage)
		if err := s.CheckToolSchema(kind, schema); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
		for name, n := range s.TextLimits(kind, schema) {
			lengths[name] = n
		}
		if raw, ok := meta[spec.ContextMeta]; ok {
			b, _ := json.Marshal(raw)
			if c, err = s.ToolContext(kind, b); err != nil {
				t.Errorf("%s: %s: %v", kind, b, err)
			}
		}
	}
	return c, lengths["prompt"], lengths["text"]
}

func TestWindowOfEachServer(t *testing.T) {
	llama := map[string]any{
		"/props":               map[string]any{"default_generation_settings": map[string]any{"n_ctx": 16384}, "total_slots": 4},
		"/v1/models":           map[string]any{"data": []any{map[string]any{"id": "m", "meta": map[string]any{"n_ctx_train": 131072}}}},
		"/v1/chat/completions": chat("Hello."),
	}
	vllm := map[string]any{
		"/v1/models":           map[string]any{"data": []any{map[string]any{"id": "other", "max_model_len": 4096}, map[string]any{"id": "m", "max_model_len": 200000}}},
		"/v1/chat/completions": chat("Hello."),
	}
	ollama := map[string]any{
		"/v1/models":    map[string]any{"data": []any{map[string]any{"id": "m:latest"}}},
		"/api/version":  map[string]any{"version": "0.40.26"},
		"/api/tags":     map[string]any{"models": []any{map[string]any{"name": "m:latest", "details": map[string]any{"context_length": 131072}}}},
		"/api/generate": map[string]any{"done": true},
		"/api/ps":       map[string]any{"models": []any{map[string]any{"name": "other:latest", "context_length": 9000}, map[string]any{"name": "m:latest", "context_length": 4096}}},
		"/api/chat":     map[string]any{"message": map[string]any{"content": "Hello."}},
	}
	plain := map[string]any{
		"/v1/models":           map[string]any{"data": []any{map[string]any{"id": "m"}}},
		"/v1/chat/completions": chat("Hello."),
	}
	for _, c := range []struct {
		name           string
		answers        map[string]any
		own            int // TEXT_WINDOW
		window, answer int // 0: says nothing
		prompt, text   int
		path           string
		numCtx         int
	}{
		{"llama.cpp, one slot's share", llama, 0, 16384, 4096, 49152, 49152, "/v1/chat/completions", 0},
		{"llama.cpp, the owner says more than there is", llama, 64000, 16384, 4096, 49152, 49152, "/v1/chat/completions", 0},
		{"llama.cpp, the owner says less", llama, 4096, 4096, 1024, 12288, 12288, "/v1/chat/completions", 0},
		{"vLLM", vllm, 0, 200000, 8192, 400000, 100000, "/v1/chat/completions", 0},
		{"Ollama, its own choice", ollama, 0, 4096, 1024, 12288, 12288, "/api/chat", 4096},
		{"Ollama, the owner's size", ollama, 32768, 32768, 8192, 98304, 98304, "/api/chat", 32768},
		{"a server that doesn't say", plain, 0, 0, 0, 20000, 100000, "/v1/chat/completions", 0},
		{"a server that doesn't say, the owner does", plain, 8192, 8192, 2048, 24576, 24576, "/v1/chat/completions", 0},
	} {
		srv, got := server(t, c.answers)
		m := &model{Name: "m", URL: srv.URL, Window: c.own}
		says, prompt, text := said(t, m)
		if c.window == 0 && says != nil || c.window > 0 && (says == nil || says.Window != c.window || says.Answer != c.answer) {
			t.Errorf("%s: says %+v", c.name, says)
		}
		if prompt != c.prompt || text != c.text {
			t.Errorf("%s: a prompt of %d, a text of %d", c.name, prompt, text)
		}
		r, _ := json.Marshal(call(json.RawMessage(`{"name":"text_generate","arguments":{"prompt":"Hi","max_tokens":8192}}`), m))
		if !strings.Contains(string(r), `"Hello."`) {
			t.Errorf("%s: %s", c.name, r)
		}
		last := (*got)[len(*got)-1]
		if last["path"] != c.path {
			t.Errorf("%s: asked at %v", c.name, last["path"])
		}
		options, _ := last["options"].(map[string]any)
		most := last["max_tokens"]
		if c.path == "/api/chat" {
			most = options["num_predict"]
			if options["num_ctx"] != float64(c.numCtx) || last["truncate"] != false || last["shift"] != false {
				t.Errorf("%s: asked with %v", c.name, last)
			}
		}
		if want := float64(c.answer); c.answer > 0 && most != want {
			t.Errorf("%s: an answer of %v tokens, want %v", c.name, most, want)
		}
	}
}

// A server that isn't up yet is asked again, not taken for one that
// doesn't say.
func TestServerNotUpYet(t *testing.T) {
	m := &model{Name: "m", URL: "http://127.0.0.1:1"}
	if c, _, _ := said(t, m); c != nil {
		t.Errorf("says %+v", c)
	}
	srv, _ := server(t, map[string]any{"/props": map[string]any{"default_generation_settings": map[string]any{"n_ctx": 8192}}})
	m.URL = srv.URL
	if c, _, _ := said(t, m); c == nil || c.Window != 8192 {
		t.Errorf("then says %+v", c)
	}
}

// Too long is INVALID_INPUT, which the person can change; any other
// failure is the server's.
func TestTooLongIsSaid(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		answer any
		code   string
		says   string
	}{
		{"llama.cpp", 400, map[string]any{"error": map[string]any{"code": 400, "type": "exceed_context_size_error", "message": "the request exceeds the available context size", "n_prompt_tokens": 10000, "n_ctx": 5024}},
			"INVALID_INPUT", "about 7200 characters"}, // 20,000 characters were 10,000 tokens; 4,000 are left, less a tenth
		{"vLLM", 400, map[string]any{"error": map[string]any{"message": "This model's maximum context length is 4096 tokens. However, your request has 9000 input tokens.", "type": "BadRequestError", "code": 400}},
			"INVALID_INPUT", "Shorten it"},
		{"Ollama", 400, map[string]any{"error": "the prompt is longer than the context length currently available to the model; shorten the prompt"}, "INVALID_INPUT", "Shorten it"},
		{"another mistake", 400, map[string]any{"error": "unknown field"}, "INTERNAL", "answered 400"},
		{"a broken server", 500, map[string]any{"error": "context length"}, "INTERNAL", "answered 500"},
	} {
		srv, _ := server(t, map[string]any{"/v1/chat/completions": func(map[string]any) (int, any) { return c.status, c.answer }})
		m := &model{Name: "m", URL: srv.URL, looked: true}
		r, _ := json.Marshal(call(json.RawMessage(fmt.Sprintf(`{"name":"text_generate","arguments":{"prompt":%q}}`, strings.Repeat("ab ", 6667)[:20000])), m))
		var got struct {
			Structured struct{ Code, Message string } `json:"structuredContent"`
		}
		_ = json.Unmarshal(r, &got)
		if got.Structured.Code != c.code || !strings.Contains(got.Structured.Message, c.says) {
			t.Errorf("%s: %s", c.name, r)
		}
	}
}
