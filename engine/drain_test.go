package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/gorilla/websocket"
)

// A stopping engine closes only once the result it was making has gone
// out and Batiyao has acknowledged it (DH0K23YKPM, 2026-12-24: a finished
// video was lost when a self-update restarted the engine under it).
func TestStopDeliversResultFirst(t *testing.T) {
	// A slow tool with a large answer.
	big := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("v", 3<<20)))
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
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
		var result any
		switch m.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "slow"}}
		case "tools/call":
			time.Sleep(time.Second)
			result = map[string]any{"content": []any{map[string]any{"type": "video", "data": big, "mimeType": "video/mp4"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	defer mcp.Close()

	// Batiyao sends the task, then acknowledges the result 1.5 s after it
	// arrives.
	var mu sync.Mutex
	var seen []string
	note := func(s string) { mu.Lock(); seen = append(seen, s); mu.Unlock() }
	gotTask := make(chan struct{}, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameChallenge, Nonce: "nonce"})
		var hello protocol.Frame
		if c.ReadJSON(&hello) != nil {
			return
		}
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameWelcome, Name: "Batiyao-TEST"})
		req, _ := json.Marshal(map[string]any{"name": "s/slow", "arguments": map[string]any{"prompt": "a lamp"}})
		var wmu sync.Mutex
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameTask, TaskID: "t1", Request: req})
		gotTask <- struct{}{}
		for {
			var f protocol.Frame
			c.SetReadLimit(64 << 20)
			if c.ReadJSON(&f) != nil {
				note("closed")
				return
			}
			note(f.Type)
			if f.Type == protocol.FrameResult {
				go func() {
					time.Sleep(1500 * time.Millisecond)
					wmu.Lock()
					defer wmu.Unlock()
					if c.WriteJSON(protocol.Frame{Type: protocol.FrameAck, TaskID: f.TaskID}) == nil {
						note("acked")
					}
				}()
			}
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	batiyaoRoots = pool
	defer func() { batiyaoRoots = nil }()

	home := t.TempDir()
	cert, _ := json.Marshal(protocol.EnrolPollReply{Status: "approved", Certificate: &protocol.SignedCertificate{}})
	os.WriteFile(filepath.Join(home, "certificate.json"), cert, 0o600)
	os.WriteFile(filepath.Join(home, "config.json"), []byte(fmt.Sprintf(`{"server":%q,"servers":[{"name":"s","url":%q}],"tools":[{"server":"s","name":"slow","kind":"video.generate","model":"slow-1"}]}`, srv.URL, mcp.URL)), 0o600)
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { e.run(ctx); close(ended) }()
	select {
	case <-gotTask:
	case <-time.After(10 * time.Second):
		t.Fatal("no task sent")
	}
	time.Sleep(300 * time.Millisecond) // the call is running
	stop()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the engine didn't stop")
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	got := strings.Join(seen, " ")
	mu.Unlock()
	r, a, c := strings.Index(got, "result"), strings.Index(got, "acked"), strings.Index(got, "closed")
	if r < 0 || a < 0 || c < a || r > a {
		t.Errorf("Batiyao saw %q; want the result, then its ack, then the close", got)
	}
}

// An ack can be lost (or, before Batiyao's e1b0fbe, never sent for a
// refusal or a rejected result): a result sent more than AckWait ago is
// forgotten, so it doesn't hold up every later stop or update, while a
// call still running counts until it ends.
func TestUnackedResultIsForgotten(t *testing.T) {
	old := AckWait
	AckWait = 200 * time.Millisecond
	t.Cleanup(func() { AckWait = old })
	e, _ := engineWith(t, MCPServer{Name: "p", URL: "http://127.0.0.1:1/mcp"}, "")
	var cancelled atomic.Bool
	e.mu.Lock()
	e.inflight["sent"] = func() { cancelled.Store(true) }
	e.sentAt["sent"] = time.Now()
	e.inflight["running"] = func() {}
	e.mu.Unlock()
	if n := e.unfinished(); n != 2 {
		t.Fatalf("at once: %d unfinished, want 2", n)
	}
	time.Sleep(300 * time.Millisecond)
	if n := e.unfinished(); n != 1 || !cancelled.Load() {
		t.Fatalf("after AckWait: %d unfinished (want the running one only), forgotten: %v", n, cancelled.Load())
	}
	e.purge("running", nil)
	start := time.Now()
	if !e.finishWork(make(chan struct{})) || time.Since(start) > 100*time.Millisecond {
		t.Errorf("finishWork with nothing left took %v", time.Since(start))
	}
	// An ack that arrives in time still purges, as before.
	e.mu.Lock()
	e.inflight["t2"] = func() {}
	e.sentAt["t2"] = time.Now()
	e.mu.Unlock()
	e.purge("t2", nil)
	if n := e.unfinished(); n != 0 || len(e.sentAt) != 0 {
		t.Errorf("after the ack: %d unfinished, %d sent", n, len(e.sentAt))
	}
}

// A test run by Batiyao (§162.8) is run like any call, and the log says
// it is one; every answered task says when its result went out.
func TestProofTaskRunsAndSaysSo(t *testing.T) {
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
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
		var result any = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "w"}}
		if m.Method == "tools/call" {
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "hello"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	defer mcp.Close()
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "config.json"), []byte(fmt.Sprintf(`{"servers":[{"name":"s","url":%q}],"tools":[{"server":"s","name":"write","kind":"text.generate","model":"w-1"}]}`, mcp.URL)), 0o600)
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	var frame protocol.Frame
	if err := json.Unmarshal([]byte(`{"type":"task","task_id":"p1","proof":true,"request":{"name":"s/write","arguments":{"prompt":"hi"}}}`), &frame); err != nil || !frame.Proof {
		t.Fatalf("proof frame: %+v, %v", frame, err)
	}
	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	var sent []protocol.Frame
	e.connected(func(f protocol.Frame) error { sent = append(sent, f); return nil })
	ctx, done, _ := e.take(context.Background(), frame.TaskID)
	e.task(ctx, done, frame)
	if len(sent) != 1 || sent[0].Type != protocol.FrameResult {
		t.Fatalf("sent %+v", sent)
	}
	for _, want := range []string{"task p1: test run by Batiyao (s/write, text.generate)", "task p1: text.generate on s/write answered after"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logged.String())
		}
	}
	if e.unfinished() != 1 {
		t.Errorf("the sent result isn't waiting for its ack")
	}
}
