package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// mcp talks to Serve the way the engine does.
type mcp struct {
	t   *testing.T
	in  io.WriteCloser
	out *bufio.Scanner
	end chan error
	log *lockedBuffer
	n   int
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func talk(t *testing.T, p Running) *mcp {
	t.Helper()
	ir, iw := io.Pipe()
	or, ow := io.Pipe()
	c := &mcp{t: t, in: iw, out: bufio.NewScanner(or), end: make(chan error, 1), log: &lockedBuffer{}}
	c.out.Buffer(make([]byte, 1<<20), 400<<20)
	p.Log = c.log
	go func() { c.end <- Serve(context.Background(), p, ir, ow); ow.Close() }()
	t.Cleanup(func() { iw.Close(); go io.Copy(io.Discard, or); <-c.end })
	return c
}

func (c *mcp) ask(method string, params any) (map[string]any, string) {
	c.t.Helper()
	c.n++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.n, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	if !c.out.Scan() {
		c.t.Fatal("it ended: ", c.out.Err())
	}
	var r struct {
		ID     int            `json:"id"`
		Result map[string]any `json:"result"`
		Error  *struct{ Message string }
	}
	if err := json.Unmarshal(c.out.Bytes(), &r); err != nil || r.ID != c.n {
		c.t.Fatalf("answer %.300s", c.out.Bytes())
	}
	if r.Error != nil {
		return nil, r.Error.Message
	}
	return r.Result, ""
}

func (c *mcp) call(args any) map[string]any {
	c.t.Helper()
	r, e := c.ask("tools/call", map[string]any{"name": "x", "arguments": args})
	if e != "" {
		c.t.Fatal(e)
	}
	return r
}

// A plugin's tools come in pages, at most five.
func TestServe(t *testing.T) {
	p := testPlugin(`
let who = '';
batiyao.plugin.serve(async (m) => {
  const ok = (result) => ({ jsonrpc: '2.0', id: m.id, result });
  if (m.method === 'initialize') { who = m.params.clientInfo.name; return ok({ protocolVersion: m.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'p', version: '1' } }); }
  if (m.method === 'notifications/initialized') { console.log('hello', who, { a: 1 }); return null; }
  if (m.method === 'tools/list') { const n = Number(m.params.cursor || 1); return ok({ tools: [{ name: 'p' + n }], nextCursor: String(n + 1) }); }
  return ok({ content: [{ type: 'text', text: who + ':' + m.params.name }] });
});`)
	p.Manifest.Tools = nil
	for _, n := range []string{"p1", "x", "p5", "p6"} {
		p.Manifest.Tools = append(p.Manifest.Tools, Tool{Name: n, raw: json.RawMessage(`{"name":"` + n + `","inputSchema":{"type":"object"}}`)})
	}
	c := talk(t, p)
	r, e := c.ask("initialize", map[string]any{"protocolVersion": "2025-06-18", "clientInfo": map[string]string{"name": "batiyao-engine"}})
	if e != "" || r["protocolVersion"] != "2025-06-18" {
		t.Fatal(r, e)
	}
	fmt.Fprintln(c.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintln(c.in, `not json`)
	r, e = c.ask("tools/list", map[string]any{})
	if b, _ := json.Marshal(r["tools"]); e != "" || string(b) != `[{"inputSchema":{"type":"object"},"name":"p1"},{"inputSchema":{"type":"object"},"name":"p5"}]` {
		t.Errorf("%s %s", b, e)
	}
	if !strings.Contains(c.log.String(), `hello Batiyao {"a":1}`) || !strings.Contains(c.log.String(), "p6 isn't offered") {
		t.Error(c.log)
	}
	if got := words(c.call(nil)); got != "Batiyao:x" {
		t.Error(got)
	}
	if _, e := c.ask("resources/read", nil); e != "no such method" {
		t.Error(e)
	}
	if r, _ := c.ask("ping", nil); len(r) != 0 {
		t.Error(r)
	}
}

func TestServeProblems(t *testing.T) {
	for js, want := range map[string]string{
		"throw new Error('no')":                   "stopped with: Error: no",
		"batiyao.plugin.serve(async (m) => null)": "the plugin gave no answer",
		"batiyao.plugin.serve(async (m) => ({ error: { code: 1, message: 'busy' } }))":                           "busy",
		"batiyao.plugin.serve((m) => { throw new TypeError('bad') })":                                            "TypeError: bad",
		"batiyao.plugin.serve(async (m) => { const f = [f]; })":                                                  "ReferenceError",
		"setTimeout(() => batiyao.plugin.serve(async (m) => ({ error: { message: 'served late' } })), 30)":       "served late",
		"batiyao.plugin.serve(async (m) => { const a = []; for (;;) a.push(new Uint8Array(1 << 20).fill(1)); })": "memory",
	} {
		p := testPlugin(js)
		p.memory = 64 << 20
		c := talk(t, p)
		if _, e := c.ask("initialize", map[string]any{}); !strings.Contains(e, want) {
			t.Errorf("%s: %q, want %q", js, e, want)
		}
	}
	p := testPlugin("batiyao.plugin.serve(async (m) => { throw new Error('session expired'); })")
	c := talk(t, p)
	r := c.call(nil)
	if r["isError"] != true || r["structuredContent"].(map[string]any)["code"] != "INTERNAL" || !strings.Contains(words(r), "session expired") {
		t.Errorf("%v", r)
	}
}

func TestTooLarge(t *testing.T) {
	c := talk(t, testPlugin(serving(`return args.d.length`)))
	r := c.call(map[string]any{"d": strings.Repeat("x", MaxRequest)})
	if r["isError"] != true || r["structuredContent"].(map[string]any)["code"] != "TOO_LARGE" {
		t.Errorf("%v", r)
	}
	if got := words(c.call(map[string]any{"d": strings.Repeat("x", 20<<20)})); got != fmt.Sprint(20<<20) {
		t.Error(got)
	}
}

func TestFiles(t *testing.T) {
	png := "new Uint8Array([137,80,78,71,13,10,26,10,1,2,3])"
	mp4 := "new Uint8Array([0,0,0,24,102,116,121,112,1])"
	js := serving(`
const { files } = batiyao.plugin;
const link = (uri, mimeType, _meta) => ({ type: 'resource_link', uri, mimeType, name: 'n', _meta });
switch (args.what) {
  case 'put': return { content: [{ type: 'text', text: 'here' }, link(await files.put(` + png + `, { mimeType: 'image/png', name: 'a.png' }), 'image/png', { 'batiyao/stem': 'voice' })], _meta: { 'batiyao/model': { name: 'acme/x', version: '2' } } };
  case 'pieces': { const f = await files.open({ mimeType: 'video/mp4', name: 'a.mp4' }); const b = ` + mp4 + `; await f.write(b.subarray(0, 3)); await f.write(new Blob([b.subarray(3)])); return { content: [link(await f.close(), 'video/mp4')] }; }
  case 'stream': return { content: [link(await files.put(new Response(` + png + `).body, { mimeType: 'image/png' }), 'image/png')] };
  case 'big': { const f = await files.open({ mimeType: 'video/mp4' }); await f.write(` + mp4 + `); for (let i = 0; i < 101; i++) await f.write(new Uint8Array(1 << 20)); return 'took it'; }
  case 'many': for (let i = 0; i < 11; i++) await files.put(` + png + `, { mimeType: 'image/png' }); return 'took it';
  case 'liar': await files.put(` + png + `, { mimeType: 'video/mp4' }); return 'took it';
  case 'exe': await files.put(new Uint8Array(3), { mimeType: 'application/x-msdownload' }); return 'took it';
  case 'words': await files.put('words', { mimeType: 'text/plain' }); return 'took it';
  case 'failed': return { isError: true, content: [{ type: 'text', text: 'no' }, link(await files.put(` + png + `, { mimeType: 'image/png' }), 'image/png')] };
  case 'other': return { content: [{ type: 'text', text: 'a' }, link('batiyao-file:1', 'image/png'), link('https://example.com/x', 'image/png')] };
  case 'aborted': { const f = await files.open({ mimeType: 'image/png' }); await f.abort(); await f.write(` + png + `); return 'took it'; }
}`)
	c := talk(t, testPlugin(js+`
batiyao.plugin.files.put(new Uint8Array(1), { mimeType: 'text/plain' }).catch((e) => console.log('early', e.message));`))
	r := c.call(map[string]any{"what": "put"})
	b, _ := json.Marshal(r)
	data := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x01\x02\x03"))
	if want := `{"_meta":{"batiyao/model":{"name":"acme/x","version":"2"}},"content":[{"text":"here","type":"text"},{"_meta":{"batiyao/stem":"voice"},"data":"` + data + `","mimeType":"image/png","type":"image"}]}`; string(b) != want {
		t.Errorf("put: %s", b)
	}
	r = c.call(map[string]any{"what": "pieces"})
	b, _ = json.Marshal(r["content"])
	if !strings.Contains(string(b), `"blob":"`+base64.StdEncoding.EncodeToString([]byte("\x00\x00\x00\x18ftyp\x01"))+`"`) || !strings.Contains(string(b), `"type":"resource"`) {
		t.Errorf("pieces: %s", b)
	}
	if b, _ = json.Marshal(c.call(map[string]any{"what": "stream"})["content"]); !strings.Contains(string(b), data) {
		t.Errorf("stream: %s", b)
	}
	for what, want := range map[string]string{"big": "TypeError: files: over the size limit", "many": "TypeError: files: too many in one call", "liar": "TypeError: files: the bytes are image/png, not video/mp4",
		"exe": `TypeError: files: "application/x-msdownload" isn't a kind the app takes`, "aborted": "TypeError: files: already closed", "words": "TypeError: files: write takes an ArrayBuffer, a typed array or a Blob"} {
		if got := words(c.call(map[string]any{"what": what})); !strings.Contains(got, want) {
			t.Errorf("%s: %s", what, got)
		}
	}
	// An earlier call's file is gone, and named by another call it is left out.
	if b, _ = json.Marshal(c.call(map[string]any{"what": "other"})["content"]); strings.Contains(string(b), fileScheme) || !strings.Contains(string(b), "example.com") {
		t.Errorf("other: %s", b)
	}
	if b, _ = json.Marshal(c.call(map[string]any{"what": "failed"})["content"]); string(b) != `[{"text":"no","type":"text"}]` {
		t.Errorf("failed: %s", b)
	}
	if !strings.Contains(c.log.String(), "early files: only while answering a tools/call") {
		t.Error(c.log)
	}
}

func TestStorage(t *testing.T) {
	js := serving(`
const { storage } = batiyao.plugin;
switch (args.op) {
  case 'get': return JSON.stringify(await storage.get(args.key));
  case 'set': await storage.set(args.key, args.value); return 'kept';
  case 'delete': await storage.delete(args.key); return 'gone';
  case 'keys': return (await storage.keys()).join();
}`)
	p := testPlugin(js)
	p.Data = t.TempDir()
	r := running(t, p)
	do := func(r *runner, op, key string, value any) string {
		return words(r.tool(t, map[string]any{"op": op, "key": key, "value": value}))
	}
	if got := do(r, "get", "a", nil); got != "null" {
		t.Error(got)
	}
	do(r, "set", "../../b", "x")
	do(r, "set", "a", "é1")
	if got := do(r, "keys", "", nil); got != "../../b,a" {
		t.Error(got)
	}
	if got := do(r, "set", "n", 5) + do(r, "get", "n", nil) + do(r, "delete", "n", nil); got != `kept"5"gone` {
		t.Error(got)
	}
	if got := do(r, "set", "big", strings.Repeat("x", 64<<10)); got != "! Error: storage is full: 64 KB at most" {
		t.Error(got)
	}
	do(r, "delete", "../../b", nil)
	// Another process sees it, and the files are the owner's alone.
	r2 := running(t, p)
	if got := do(r2, "get", "a", nil) + do(r2, "keys", "", nil); got != `"é1"a` {
		t.Error(got)
	}
	_ = filepath.Walk(p.Data, func(f string, fi os.FileInfo, err error) error {
		if want := os.FileMode(0o600); runtime.GOOS != "windows" && !fi.IsDir() && fi.Mode().Perm() != want {
			t.Errorf("%s is %v", f, fi.Mode())
		}
		return nil
	})
	if list, _ := os.ReadDir(filepath.Join(p.Data, "storage")); len(list) != 1 {
		t.Errorf("%d files", len(list))
	}
	p.Manifest.Storage = false
	if got := do(running(t, p), "get", "a", nil); got != "! Error: storage isn't declared" {
		t.Error(got)
	}
}
