package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/engine"
)

func startTestControl(t *testing.T) (*control, string, context.CancelFunc) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BATIYAO_ENGINE_HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	logs := newLogRing(50)
	c, err := startControl(ctx, home, logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return c, home, cancel
}

func call(t *testing.T, c *control, method, path, body string, edit func(*http.Request)) (*http.Response, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(c.port)+path, rd)
	req.Header.Set("Authorization", "Bearer "+c.token)
	if edit != nil {
		edit(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestControlGuard(t *testing.T) {
	c, home, _ := startTestControl(t)

	// The token and port files.
	fi, err := os.Stat(filepath.Join(home, tokenFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(filepath.Join(home, portFile)); strings.TrimSpace(string(b)) != strconv.Itoa(c.port) {
		t.Errorf("port file %q, port %d", b, c.port)
	}
	if len(c.token) != 64 {
		t.Errorf("token %d characters", len(c.token))
	}

	for _, tc := range []struct {
		name string
		edit func(*http.Request)
		want int
	}{
		{"no token", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"wrong token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+strings.Repeat("0", 64)) }, 401},
		{"DNS rebinding", func(r *http.Request) { r.Host = "evil.example:" + strconv.Itoa(c.port) }, 403},
		{"other port", func(r *http.Request) { r.Host = "127.0.0.1:1" }, 403},
		{"web page", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403},
		{"null origin", func(r *http.Request) { r.Header.Set("Origin", "null") }, 403},
		{"https loopback origin", func(r *http.Request) { r.Header.Set("Origin", "https://127.0.0.1:"+strconv.Itoa(c.port)) }, 403},
		{"loopback origin", func(r *http.Request) { r.Header.Set("Origin", "http://localhost:"+strconv.Itoa(c.port)) }, 200},
		{"localhost host", func(r *http.Request) { r.Host = "localhost:" + strconv.Itoa(c.port) }, 200},
		{"plain", nil, 200},
	} {
		resp, body := call(t, c, "GET", "/v1/settings", "", tc.edit)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, resp.StatusCode, body, tc.want)
		}
		if resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: sent a CORS header", tc.name)
		}
	}
	// A preflight from a browser gets nothing usable.
	if resp, _ := call(t, c, "OPTIONS", "/v1/status", "", func(r *http.Request) {
		r.Header.Del("Authorization")
		r.Header.Set("Origin", "https://evil.example")
	}); resp.StatusCode < 400 || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("preflight: %d", resp.StatusCode)
	}
}

func TestControlTokenReplacedWhenOthersCanRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix modes")
	}
	home := t.TempDir()
	p := filepath.Join(home, tokenFile)
	os.WriteFile(p, []byte(strings.Repeat("a", 64)+"\n"), 0o644)
	os.Chmod(p, 0o644)
	tok, err := controlToken(home)
	if err != nil {
		t.Fatal(err)
	}
	if tok == strings.Repeat("a", 64) {
		t.Error("kept a token others could read")
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if again, _ := controlToken(home); again != tok {
		t.Error("token changed between starts")
	}
}

func TestControlRoutes(t *testing.T) {
	c, _, _ := startTestControl(t)

	if resp, _ := call(t, c, "GET", "/v1/status", "", nil); resp.StatusCode != 503 {
		t.Errorf("status before the engine runs: %d", resp.StatusCode)
	}
	e, err := engine.Open(c.home)
	if err != nil {
		t.Fatal(err)
	}
	c.cur.Store(e)
	resp, body := call(t, c, "GET", "/v1/status", "", nil)
	var st map[string]any
	if json.Unmarshal([]byte(body), &st); resp.StatusCode != 200 || st["state"] != "stopped" || st["enrolled"] != false || st["version"] != engine.Version {
		t.Errorf("status: %d %s", resp.StatusCode, body)
	}

	if resp, body := call(t, c, "GET", "/v1/tools", "", nil); resp.StatusCode != 200 || !strings.Contains(body, `"servers":[]`) {
		t.Errorf("tools: %d %s", resp.StatusCode, body)
	}

	// Settings: set, show, back to the default, refuse nonsense.
	resp, body = call(t, c, "PATCH", "/v1/settings", `{"max_call_bytes": 314572800}`, nil)
	if resp.StatusCode != 200 || !strings.Contains(body, `"max_call_bytes":314572800`) || !strings.Contains(body, `"max_call_set":true`) {
		t.Errorf("set max call: %d %s", resp.StatusCode, body)
	}
	if resp, body = call(t, c, "PATCH", "/v1/settings", `{"max_call_bytes": null}`, nil); !strings.Contains(body, `"max_call_set":false`) {
		t.Errorf("reset max call: %d %s", resp.StatusCode, body)
	}
	// Updating by itself: on by default, the owner can pin it.
	if resp, body = call(t, c, "GET", "/v1/settings", "", nil); !strings.Contains(body, `"auto_update":true`) || !strings.Contains(body, `"auto_update_never":"this is a development build`) {
		t.Errorf("auto update by default: %d %s", resp.StatusCode, body)
	}
	if resp, body = call(t, c, "PATCH", "/v1/settings", `{"auto_update": false}`, nil); !strings.Contains(body, `"auto_update":false`) {
		t.Errorf("pin: %d %s", resp.StatusCode, body)
	}
	if resp, body = call(t, c, "PATCH", "/v1/settings", `{"auto_update": true}`, nil); !strings.Contains(body, `"auto_update":true`) {
		t.Errorf("unpin: %d %s", resp.StatusCode, body)
	}
	for _, bad := range []string{`{"max_call_bytes": 5}`, `{"colour": "red"}`, `nope`, `{"auto_update": "yes"}`} {
		if resp, body := call(t, c, "PATCH", "/v1/settings", bad, nil); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s", bad, resp.StatusCode, body)
		}
	}

	// ComfyUI: the mapping is checked before anything starts; names are the adapter's.
	if resp, body := call(t, c, "POST", "/v1/adapters/comfyui", `{"url":"http://10.0.0.5:8188","kind":"video.animate"}`, nil); resp.StatusCode != 400 || !strings.Contains(body, "this machine") {
		t.Errorf("comfyui on another machine: %d %s", resp.StatusCode, body)
	}
	if resp, body := call(t, c, "POST", "/v1/adapters/comfyui", `{"workflows":{}}`, nil); resp.StatusCode != 400 {
		t.Errorf("comfyui with an unknown field: %d %s", resp.StatusCode, body)
	}
	if resp, body := call(t, c, "POST", "/v1/tools", `{"name":"comfyui","command":["x"]}`, nil); resp.StatusCode != 400 || !strings.Contains(body, "/v1/adapters/comfyui") {
		t.Errorf("a comfyui name for another server: %d %s", resp.StatusCode, body)
	}
	if resp, _ := call(t, c, "GET", "/v1/adapters/comfyui/comfyui", "", nil); resp.StatusCode != 404 {
		t.Errorf("no mapping: %d", resp.StatusCode)
	}

	// Self-test: with nothing enrolled it says so; url and command are one or the other.
	if resp, body := call(t, c, "POST", "/v1/selftest", `{}`, nil); resp.StatusCode != 200 || !strings.Contains(body, "event: error") || !strings.Contains(body, "no tools enrolled yet") {
		t.Errorf("selftest of nothing: %d %s", resp.StatusCode, body)
	}
	if resp, body := call(t, c, "POST", "/v1/selftest", `{"url":"http://127.0.0.1:1/mcp","command":["x"]}`, nil); resp.StatusCode != 400 {
		t.Errorf("selftest of url and command: %d %s", resp.StatusCode, body)
	}

	// Adding: one of url or command; chatgpt names belong to the adapter.
	for _, bad := range []string{`{}`, `{"url":"http://127.0.0.1:1/mcp","command":["x"]}`, `{"name":"chatgpt","command":["x"]}`} {
		if resp, body := call(t, c, "POST", "/v1/tools", bad, nil); resp.StatusCode != 400 {
			t.Errorf("add %s: %d %s", bad, resp.StatusCode, body)
		}
	}
	if resp, body := call(t, c, "POST", "/v1/adapters/chatgpt", `{"method":"magic"}`, nil); resp.StatusCode != 400 {
		t.Errorf("chatgpt method: %d %s", resp.StatusCode, body)
	}
	if resp, _ := call(t, c, "DELETE", "/v1/tools/nothing", "", nil); resp.StatusCode != 404 {
		t.Errorf("remove unknown: %d", resp.StatusCode)
	}

	// A stream: check with nothing enrolled ends with an error event.
	resp, body = call(t, c, "POST", "/v1/tools/check", "", nil)
	if resp.Header.Get("Content-Type") != "text/event-stream" || !strings.Contains(body, "event: error") || !strings.Contains(body, "no tools enrolled yet") {
		t.Errorf("check stream: %s %q", resp.Header.Get("Content-Type"), body)
	}

	for _, bad := range []string{`{"again":"yes"}`, `{"colour":"red"}`, `nope`} {
		if resp, body := call(t, c, "POST", "/v1/enrol", bad, nil); resp.StatusCode != 400 {
			t.Errorf("enrol %s: %d %s", bad, resp.StatusCode, body)
		}
	}

	if resp, _ := call(t, c, "GET", "/v1/model", "", nil); resp.StatusCode != 404 {
		t.Errorf("model route: %d (the engine runs no models)", resp.StatusCode)
	}
}

func TestControlLogStream(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logs := newLogRing(10)
	l := log.New(logs, "", 0)
	l.Print("before the app connected")
	c, err := startControl(ctx, home, logs)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(c.port)+"/v1/log", nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
	defer rcancel()
	resp, err := http.DefaultClient.Do(req.WithContext(rctx))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	go func() {
		time.Sleep(100 * time.Millisecond)
		l.Print("connected to Batiyao as Batiyao-TEST")
	}()
	sc := bufio.NewScanner(resp.Body)
	var got []string
	for sc.Scan() && len(got) < 2 {
		if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			got = append(got, d)
		}
	}
	if len(got) < 2 || !strings.Contains(got[0], "before the app connected") || !strings.Contains(got[1], "Batiyao-TEST") {
		t.Errorf("log stream: %v", got)
	}
}

func TestControlPortKept(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	c1, err := startControl(ctx, home, newLogRing(1))
	if err != nil {
		t.Fatal(err)
	}
	port := c1.port
	cancel()
	time.Sleep(200 * time.Millisecond)
	os.WriteFile(filepath.Join(home, portFile), []byte(strconv.Itoa(port)), 0o600) // as after a restart into a new version
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	c2, err := startControl(ctx2, home, newLogRing(1))
	if err != nil {
		t.Fatal(err)
	}
	if c2.port != port {
		t.Logf("port changed %d -> %d (it was taken)", port, c2.port)
	}
	if c2.token != c1.token {
		t.Error("token changed across a restart")
	}
}
