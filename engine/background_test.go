package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Before an identity or tools, run waits instead of exiting, and the watch
// restarts it once enrol or add writes them (standard §7, 0.17.0).
func TestRunWaits(t *testing.T) {
	old := WatchEvery
	WatchEvery = 20 * time.Millisecond
	defer func() { WatchEvery = old }()

	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "config.json"), []byte(`{}`), 0o600)
	e := &Engine{home: home}
	done := make(chan error, 1)
	go func() { done <- e.Run(context.Background()) }()
	select {
	case err := <-done:
		t.Fatalf("run ended without an identity: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	os.WriteFile(filepath.Join(home, "certificate.json"), []byte(`{}`), 0o600) // enrol
	select {
	case err := <-done:
		if _, ok := IsReload(err); !ok {
			t.Fatalf("after enrol: %v, want a reload", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("enrol didn't restart the waiting engine")
	}
}

func TestCommandPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, "my-mcp")
	os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755)
	if got := lookIn("my-mcp", "/nowhere"+string(os.PathListSeparator)+dir); got != tool {
		t.Errorf("lookIn = %q, want %q", got, tool)
	}
	if got := lookIn("my-mcp", "/nowhere"); got != "my-mcp" {
		t.Errorf("not found: %q", got)
	}
	if got := lookIn("/bin/sh", ""); got != "/bin/sh" {
		t.Errorf("absolute: %q", got)
	}
	env := withPath([]string{"HOME=/h", "PATH=/usr/bin", "X=1"}, dir)
	if strings.Join(env, ";") != "HOME=/h;X=1;PATH="+dir {
		t.Errorf("withPath = %v", env)
	}
	if (MCPServer{Path: dir}).searchPath() != dir {
		t.Error("saved PATH not used")
	}
	p := (MCPServer{}).searchPath()
	if runtime.GOOS == "darwin" && !strings.Contains(p, "/opt/homebrew/bin") {
		t.Errorf("Mac fallback PATH misses Homebrew: %s", p)
	}

	// A server started by a command runs with the PATH it was added with,
	// even when this process's PATH can't find it.
	srv := filepath.Join(dir, "echo-mcp")
	os.WriteFile(srv, []byte("#!/bin/sh\nprintf '%s\\n' \"$PATH\" > \"$0.path\"\n"), 0o755)
	c := &mcpClient{srv: MCPServer{Command: []string{"echo-mcp"}, Path: dir + ":/usr/bin:/bin"}, pending: map[int]chan json.RawMessage{}}
	t.Setenv("PATH", "/usr/bin:/bin")
	if err := c.startStdio(); err != nil {
		t.Fatal(err)
	}
	<-c.dead
	b, _ := os.ReadFile(srv + ".path")
	if strings.TrimSpace(string(b)) != dir+":/usr/bin:/bin" {
		t.Errorf("server ran with PATH %q", b)
	}
}
