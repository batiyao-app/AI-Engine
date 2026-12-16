package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
)

// The built-in ChatGPT adapter, as `add chatgpt` connects it: its tools are
// enrolled and checked like any server's, labelled external:openai, run in
// a fresh process per request, and leave rotation when the sign-in expires.
func TestChatGPTAdapter(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/models":
			json.NewEncoder(w).Encode(map[string]any{"models": []any{map[string]any{"slug": "gpt-test", "visibility": "list"}}})
		case "/responses":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			bodies = append(bodies, b)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"Namaste, this is a sample answer.\"}\n\n")
			fmt.Fprint(w, "data: {\"type\":\"response.completed\"}\n\n")
		}
	}))
	defer api.Close()
	t.Setenv("BATIYAO_TEST_OPENAI_API", api.URL)
	t.Setenv("BATIYAO_TEST_OPENAI_AUTH", api.URL)

	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	creds := &chatgpt.Credentials{ClientID: "oaiapp_x", AccessToken: "at-1", RefreshToken: "rt-1",
		ExpiresAt: time.Now().Add(time.Hour), Models: []chatgpt.Model{{Slug: "gpt-test"}}}
	reports, err := e.AddChatGPT(context.Background(), ChatGPTServer, creds, true, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reports {
		if !r.OK {
			t.Errorf("%s refused: %s", r.Tool, r.Problem)
		}
		if r.Host != "external:openai" {
			t.Errorf("%s host %q", r.Tool, r.Host)
		}
	}
	if len(e.Config().Tools) != 2 || e.Capacity() != 1 {
		t.Fatalf("enrolled %d tools, capacity %d", len(e.Config().Tools), e.Capacity())
	}

	// Reopened as `run` would: two requests, each standalone.
	e2, err := Open(e.home)
	if err != nil {
		t.Fatal(err)
	}
	if len(e2.offered()) != 2 {
		t.Fatalf("offered %d tools", len(e2.offered()))
	}
	var gen EnrolledTool
	for _, tl := range e2.cfg.Tools {
		if tl.Kind == "text.generate" {
			gen = tl
		}
	}
	for i := 0; i < 2; i++ {
		res, err := e2.runTool(context.Background(), gen, json.RawMessage(`{"prompt":"hello"}`))
		if err != nil || textOf(t, res) == "" {
			t.Fatalf("call %d: %v %s", i, err, res)
		}
	}
	if len(e2.clients) != 0 {
		t.Error("a process of the adapter was kept between requests")
	}
	mu.Lock()
	for _, b := range bodies {
		if b["store"] != false {
			t.Errorf("store not false: %v", b)
		}
		if _, ok := b["previous_response_id"]; ok {
			t.Error("a request linked to another")
		}
	}
	mu.Unlock()

	// A second account, with its own sign-in and tools.
	creds2 := *creds
	creds2.ClientID = "oaiapp_y"
	if _, err := e2.AddChatGPT(context.Background(), "chatgpt-work", &creds2, false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	// Restarted, as `add` asks, it offers both accounts' tools.
	if e2, err = Open(e.home); err != nil {
		t.Fatal(err)
	}
	if len(e2.offered()) != 4 {
		t.Fatalf("two accounts offer %d tools", len(e2.offered()))
	}
	if c, _ := e2.ChatGPTSignIn("chatgpt-work"); c == nil || c.ClientID != "oaiapp_y" {
		t.Error("second account's sign-in mixed with the first's")
	}

	// The first account's sign-in expires for good: only its tools leave.
	first := chatgpt.Account{Home: e.home, Name: ChatGPTServer}
	c, _ := chatgpt.Load(first)
	c.SignedOut = true
	_ = chatgpt.Save(first, c)
	for _, tl := range e2.offered() {
		if e2.byID[tl.Name].Server == ChatGPTServer {
			t.Errorf("offered %s while signed out", tl.Name)
		}
	}
	if len(e2.offered()) != 2 {
		t.Errorf("the other account's tools went too")
	}

	// remove chatgpt deletes that sign-in and its tools only.
	if _, err := e2.RemoveChatGPT(context.Background(), ChatGPTServer); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.Path()); !os.IsNotExist(err) {
		t.Error("sign-in left on disk")
	}
	if len(e2.Config().Tools) != 2 {
		t.Errorf("%d tools left, want the other account's 2", len(e2.Config().Tools))
	}
}
