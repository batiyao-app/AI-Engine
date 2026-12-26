package plugin

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

//go:embed testdata/web.json
var webJSON []byte

// testPlugin is a small plugin around one file.
func testPlugin(js string) Running {
	return Running{Manifest: &Manifest{Spec: "1.3", Name: "test-plugin", EntryPoint: "a.js", Files: []string{"a.js"}, Repository: "https://github.com/x/test-plugin", Storage: true, Tools: []Tool{{Name: "x"}}},
		Files: map[string][]byte{"a.js": []byte(js)}, Own: true, Log: io.Discard, Cache: sharedCache}
}

// running starts a plugin and its loop.
func running(t *testing.T, p Running) *runner {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	r, err := start(ctx, p)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { r.loop(ctx); close(ended) }()
	t.Cleanup(func() { stop(); <-ended })
	return r
}

// tool calls the plugin's tool and gives its result.
func (r *runner) tool(t *testing.T, args any) map[string]any { return r.callTool(t, "x", args) }

func (r *runner) callTool(t *testing.T, name string, args any) map[string]any {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": json.RawMessage(params)})
	ch := make(chan any, 1)
	testCalls++
	r.call(1000+testCalls, raw, params, func(v any) { ch <- v })
	select {
	case v := <-ch:
		b, _ := json.Marshal(v)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	case <-time.After(time.Minute):
		t.Fatal("no answer in a minute")
		return nil
	}
}

var testCalls int64

// raceBuild is whether the race detector is in, many times slower.
var raceBuild bool

func words(v map[string]any) string {
	var out []string
	for _, c := range v["content"].([]any) {
		s, _ := c.(map[string]any)["text"].(string)
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// serving answers every tools/call with what body (an async function's
// body, given args) returns, as text.
func serving(body string) string {
	return `const hex = (b) => [...new Uint8Array(b)].map((x) => x.toString(16).padStart(2, '0')).join('');
batiyao.plugin.serve(async (m) => {
  if (m.id === undefined) return null;
  let text;
  try { text = await (async (args) => {` + body + `})(m.params.arguments); } catch (e) { text = '! ' + e.name + ': ' + e.message; }
  if (text && text.content) return { jsonrpc: '2.0', id: m.id, result: text };
  return { jsonrpc: '2.0', id: m.id, result: { content: [{ type: 'text', text: String(text) }] } };
});`
}

// The web's names in the sandbox answer as a browser's do.
func TestWebLikeBrowser(t *testing.T) {
	var cases [][2]string
	if err := json.Unmarshal(webJSON, &cases); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i, c := range cases {
		fmt.Fprintf(&b, "if (args.i === %d) return %s;\n", i, c[0])
	}
	r := running(t, testPlugin(serving(b.String())))
	for i, c := range cases {
		if got := words(r.tool(t, map[string]any{"i": i})); got != c[1] {
			t.Errorf("%s\n got %s\nwant %s", c[0], got, c[1])
		}
	}
}
