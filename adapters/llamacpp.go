package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// llamaLocal is a text model the engine runs itself with llama.cpp's
// server, for a machine that runs no text server of its own. The server
// listens on this machine's loopback only, on a free port, starts on the
// first request and ends with the engine.
//
// Options: "runtime" (the llama.cpp folder), "model" (the .gguf file).
type llamaLocal struct {
	c    Config
	mu   sync.Mutex
	cmd  *exec.Cmd
	text Adapter // the OpenAI-compatible adapter on the running server
}

func newLlamaLocal(c Config) (Adapter, error) {
	if c.Options["runtime"] == "" || c.Options["model"] == "" || c.Model == "" {
		return nil, fmt.Errorf("llamacpp adapter needs options.runtime, options.model and model")
	}
	return &llamaLocal{c: c}, nil
}

func (a *llamaLocal) Kinds() []string { return []string{"text.generate", "text.transform"} }

func (a *llamaLocal) Model() Model {
	return Model{Name: a.c.Model, Version: "gguf", Hash: "sha256:" + a.c.ModelHash}
}

func (a *llamaLocal) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	t, err := a.server(ctx)
	if err != nil {
		return nil, err
	}
	out, err := t.Run(ctx, kind, raw)
	if out != nil {
		out.Model = a.Model()
	}
	return out, err
}

// server starts llama-server once and waits until it answers.
func (a *llamaLocal) server(ctx context.Context) (Adapter, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cmd != nil && a.cmd.ProcessState == nil && a.text != nil {
		return a.text, nil
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	bin := filepath.Join(a.c.Options["runtime"], "llama-server")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	threads := runtime.NumCPU()
	if threads > 8 {
		threads = 8
	}
	cmd := exec.Command(bin, "-m", a.c.Options["model"], "--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--jinja", "-c", "8192", "-t", strconv.Itoa(threads), "--alias", a.c.Model)
	dir := a.c.Options["runtime"]
	cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+dir, "DYLD_LIBRARY_PATH="+dir, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	endWithEngine(cmd)
	var logs tailBuffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start llama-server: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(3 * time.Minute)
	for {
		resp, err := http.Get(url + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("llama-server did not become ready: %s", logs.String())
		}
		select {
		case <-exited:
			return nil, fmt.Errorf("llama-server stopped: %s", logs.String())
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	t, err := newOpenAI(Config{Type: "openai", URL: url, Model: a.c.Model})
	if err != nil {
		return nil, err
	}
	a.cmd, a.text = cmd, t
	return t, nil
}

// tailBuffer keeps the last 2 KB a child process wrote.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2048 {
		t.buf = t.buf[len(t.buf)-2048:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
