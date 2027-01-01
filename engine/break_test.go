package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
	"github.com/gorilla/websocket"
)

// slowTool is a supplier's MCP server whose one tool answers when it is
// let go, and says when a call of its was cancelled.
type slowTool struct {
	*httptest.Server
	started   chan struct{}
	release   chan struct{}
	cancelled chan string
	asked     chan string // each call's arguments
}

func newSlowTool(t *testing.T) *slowTool {
	s := &slowTool{started: make(chan struct{}, 9), release: make(chan struct{}, 9), cancelled: make(chan string, 9), asked: make(chan string, 9)}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			return
		}
		var m struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
			Params struct {
				Reason    string          `json:"reason"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		if m.ID == nil {
			if m.Method == "notifications/cancelled" {
				s.cancelled <- m.Params.Reason
			}
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "s"}}
		if m.Method == "tools/call" {
			s.asked <- string(m.Params.Arguments)
			s.started <- struct{}{}
			select {
			case <-s.release:
			case <-r.Context().Done():
				return
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "made"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	t.Cleanup(s.Close)
	return s
}

// batiyaoConn is one of the engine's connections, as Batiyao sees it.
type batiyaoConn struct {
	hello  protocol.Frame
	c      *websocket.Conn
	mu     sync.Mutex
	frames chan protocol.Frame
}

func (b *batiyaoConn) send(f protocol.Frame) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_ = b.c.WriteJSON(f)
}

func (b *batiyaoConn) next(t *testing.T, what string) protocol.Frame {
	t.Helper()
	select {
	case f := <-b.frames:
		return f
	case <-time.After(10 * time.Second):
		t.Fatalf("nothing came: %s", what)
	}
	return protocol.Frame{}
}

func (b *batiyaoConn) task(id string, limit int) {
	req, _ := json.Marshal(map[string]any{"name": "s/slow", "arguments": map[string]any{"prompt": "a lamp"}})
	b.send(protocol.Frame{Type: protocol.FrameTask, TaskID: id, Request: req, LimitS: limit})
}

// startEngine runs an engine with the slow tool against a Batiyao whose
// connections come out of the channel.
func startEngine(t *testing.T, tool *slowTool) (*Engine, chan *batiyaoConn, func()) {
	t.Helper()
	return startEngineOn(t, tool, func(l net.Listener) net.Listener { return l })
}

// startEngineOn is startEngine over a line that line makes.
func startEngineOn(t *testing.T, tool *slowTool, line func(net.Listener) net.Listener) (*Engine, chan *batiyaoConn, func()) {
	t.Helper()
	conns := make(chan *batiyaoConn, 9)
	up := websocket.Upgrader{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		b := &batiyaoConn{c: c, frames: make(chan protocol.Frame, 20)}
		b.send(protocol.Frame{Type: protocol.FrameChallenge, Nonce: "nonce"})
		if c.ReadJSON(&b.hello) != nil {
			return
		}
		b.send(protocol.Frame{Type: protocol.FrameWelcome, Name: "Batiyao-TEST"})
		conns <- b
		for {
			var f protocol.Frame
			if c.ReadJSON(&f) != nil {
				return
			}
			b.frames <- f
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}
	srv.Listener = line(srv.Listener)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	batiyaoRoots = pool
	t.Cleanup(func() { batiyaoRoots = nil })
	home := t.TempDir()
	cert, _ := json.Marshal(protocol.EnrolPollReply{Status: "approved", Certificate: &protocol.SignedCertificate{}})
	os.WriteFile(filepath.Join(home, "certificate.json"), cert, 0o600)
	os.WriteFile(filepath.Join(home, "config.json"), []byte(fmt.Sprintf(`{"server":%q,"servers":[{"name":"s","url":%q}],"tools":[{"server":"s","name":"slow","kind":"text.generate","model":"slow-1","languages":["tl","en"],"time":{"fixed_s":28,"per":{"prompt":2}},"longest_s":{"no":1}}]}`, srv.URL, tool.URL)), 0o600)
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { e.run(ctx); close(ended) }()
	once := sync.OnceFunc(func() {
		stop()
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			t.Error("the engine didn't stop")
		}
	})
	t.Cleanup(once)
	return e, conns, once
}

func nextConn(t *testing.T, conns chan *batiyaoConn, what string) *batiyaoConn {
	t.Helper()
	select {
	case b := <-conns:
		return b
	case <-time.After(15 * time.Second):
		t.Fatalf("no connection: %s", what)
	}
	return nil
}

func got(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("never: %s", what)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// The hello says what each tool states as the tool wrote it, even one that
// can't be read (Batiyao's note says why).
func TestHelloCarriesWhatAToolStates(t *testing.T) {
	_, conns, _ := startEngine(t, newSlowTool(t))
	h := nextConn(t, conns, "the first").hello
	if h.Spec != spec.Version || len(h.Running) != 0 || len(h.Tools) != 1 {
		t.Fatalf("hello %+v", h)
	}
	if string(h.Tools[0].Time) != `{"fixed_s":28,"per":{"prompt":2}}` || string(h.Tools[0].LongestS) != `{"no":1}` {
		t.Errorf("time %s, longest_s %s", h.Tools[0].Time, h.Tools[0].LongestS)
	}
}

// Batiyao gets a tool's languages as it lists them, and a request in one of
// them reaches the tool with the code it lists (app §151.37): a phone may say
// "fil" for "tl".
func TestRequestInAListedLanguage(t *testing.T) {
	tool := newSlowTool(t)
	_, conns, _ := startEngine(t, tool)
	b := nextConn(t, conns, "the first")
	if says := strings.Join(b.hello.Tools[0].Languages, " "); says != "tl en" {
		t.Errorf("hello says %q", says)
	}
	for said, want := range map[string]string{"fil": `"language":"tl"`, "en-GB": `"language":"en-GB"`} {
		req, _ := json.Marshal(map[string]any{"name": "s/slow", "arguments": map[string]any{"prompt": "a lamp", "language": said}})
		b.send(protocol.Frame{Type: protocol.FrameTask, TaskID: "in-" + said, Request: req})
		got(t, tool.started, "the call")
		if args := <-tool.asked; !strings.Contains(args, want) || !strings.Contains(args, "a lamp") {
			t.Errorf("%s: the tool got %s", said, args)
		}
		tool.release <- struct{}{}
		if f := b.next(t, "the result"); f.Type != protocol.FrameResult {
			t.Fatalf("%s: %+v", said, f)
		}
		b.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "in-" + said})
		if f := b.next(t, "that it is deleted"); f.Type != protocol.FramePurged {
			t.Fatalf("%s: %+v", said, f)
		}
	}
}

// A short break in the connection doesn't end a job (PLATFORM_REQUIREMENTS
// §151.35): the call goes on, the next hello names it, and its result goes
// out on the new connection.
func TestJobGoesOnThroughABreak(t *testing.T) {
	tool := newSlowTool(t)
	e, conns, _ := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	first.task("t1", 0)
	got(t, tool.started, "the call")
	first.c.Close()
	second := nextConn(t, conns, "after the break")
	if strings.Join(second.hello.Running, " ") != "t1" {
		t.Errorf("hello names %v", second.hello.Running)
	}
	tool.release <- struct{}{}
	if f := second.next(t, "the result"); f.Type != protocol.FrameResult || f.TaskID != "t1" || f.Signature == nil {
		t.Fatalf("got %+v", f)
	}
	second.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
	if f := second.next(t, "purged"); f.Type != protocol.FramePurged {
		t.Errorf("got %s", f.Type)
	}
	if len(tool.cancelled) > 0 {
		t.Error("the tool was told to stop")
	}
	if e.unfinished() != 0 || len(e.answers) != 0 {
		t.Errorf("%d unfinished, %d answers kept after the ack", e.unfinished(), len(e.answers))
	}
}

// A result that was made during the break, or sent and never acknowledged
// before it, goes out (again) on the next connection, the same bytes.
func TestResultWaitsForTheConnection(t *testing.T) {
	tool := newSlowTool(t)
	e, conns, _ := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	first.task("t1", 0)
	got(t, tool.started, "the call")
	tool.release <- struct{}{}
	was := first.next(t, "the result")
	first.c.Close() // before the ack
	second := nextConn(t, conns, "after the first break")
	if strings.Join(second.hello.Running, " ") != "t1" {
		t.Errorf("hello names %v", second.hello.Running)
	}
	again := second.next(t, "the result again")
	if again.TaskID != "t1" || string(again.Result) != string(was.Result) {
		t.Fatalf("got %+v", again)
	}
	second.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
	second.next(t, "purged")

	second.task("t2", 0)
	got(t, tool.started, "the second call")
	e.mu.Lock()
	drop := e.dropConn
	e.mu.Unlock()
	drop()
	eventually(t, "the engine sees the break", func() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.breakEnds != nil })
	tool.release <- struct{}{} // made with no connection at all, or on the new one
	third := nextConn(t, conns, "after the second break")
	if strings.Join(third.hello.Running, " ") != "t2" {
		t.Errorf("hello names %v", third.hello.Running)
	}
	if f := third.next(t, "the second result"); f.Type != protocol.FrameResult || f.TaskID != "t2" {
		t.Fatalf("got %+v", f)
	}
	third.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t2"})
}

// A task Batiyao doesn't take back gets a cancel after the welcome: the
// call stops and nothing of it is left.
func TestTaskNotTakenBackIsStopped(t *testing.T) {
	tool := newSlowTool(t)
	e, conns, _ := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	first.task("t1", 0)
	got(t, tool.started, "the call")
	first.c.Close()
	second := nextConn(t, conns, "after the break")
	second.send(protocol.Frame{Type: protocol.FrameCancel, TaskID: "t1"})
	select {
	case <-tool.cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the tool wasn't told to stop")
	}
	eventually(t, "forgotten", func() bool { return e.unfinished() == 0 && e.InFlight() == 0 })

	// One that was finished already is dropped too, without a call to stop.
	second.task("t2", 0)
	got(t, tool.started, "the second call")
	tool.release <- struct{}{}
	for second.next(t, "the second result").Type != protocol.FrameResult {
	}
	second.send(protocol.Frame{Type: protocol.FrameCancel, TaskID: "t2"})
	eventually(t, "the finished one forgotten", func() bool { return e.unfinished() == 0 })
}

// While something is kept, the tries begin 10 s apart, whether one is refused
// at once or runs into its time limit on a dead line.
func TestTriesAgainSoon(t *testing.T) {
	for _, c := range []struct{ wait, took, want time.Duration }{
		{time.Second, 0, time.Second},
		{4 * time.Second, 20 * time.Second, time.Second},
		{32 * time.Second, 300 * time.Millisecond, 9700 * time.Millisecond},
		{time.Minute, 4 * time.Second, 6 * time.Second},
		{time.Minute, 20 * time.Second, time.Second},
		{time.Second, time.Hour, time.Second},
	} {
		if got := soonAgain(c.wait, c.took); got != c.want {
			t.Errorf("after a try of %v, %v to wait: %v, want %v", c.took, c.wait, got, c.want)
		}
	}
}

// The hello says how long a break may last: 15 minutes, the most there is.
func TestHelloSaysHowLongJobsAreKept(t *testing.T) {
	_, conns, _ := startEngine(t, newSlowTool(t))
	if s := nextConn(t, conns, "the first").hello.KeepsS; s != 900 {
		t.Errorf("keeps_s is %d, want 900", s)
	}
}

// A break that lasts too long ends the jobs, as every break did before.
func TestLongBreakDropsTheJobs(t *testing.T) {
	old := BreakWait
	BreakWait = 300 * time.Millisecond
	t.Cleanup(func() { BreakWait = old })
	tool := newSlowTool(t)
	e, conns, _ := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	first.task("t1", 0)
	got(t, tool.started, "the call")
	first.c.Close() // the engine tries again after 1 s
	select {
	case <-tool.cancelled:
	case <-time.After(10 * time.Second):
		t.Fatal("the tool wasn't told to stop")
	}
	second := nextConn(t, conns, "after the break")
	if len(second.hello.Running) != 0 || e.unfinished() != 0 {
		t.Errorf("hello names %v, %d unfinished", second.hello.Running, e.unfinished())
	}
}

// Batiyao says when a job is stopped (limit_s). It counts from handing the
// call to the tool, and a break doesn't start it again.
func TestLimitIsBatiyaos(t *testing.T) {
	tool := newSlowTool(t)
	e, conns, _ := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	first.task("t1", 3)
	got(t, tool.started, "the call")
	began := time.Now()
	time.Sleep(300 * time.Millisecond)
	first.c.Close()
	second := nextConn(t, conns, "after the break")
	f := second.next(t, "the failure")
	took := time.Since(began)
	var why struct{ Code string }
	_ = json.Unmarshal(f.Error, &why)
	if f.Type != protocol.FrameFailed || why.Code != "TIMEOUT" {
		t.Fatalf("got %+v", f)
	}
	if took < 2500*time.Millisecond || took > 4500*time.Millisecond {
		t.Errorf("stopped after %v, want 3 s", took)
	}
	if reason := <-tool.cancelled; reason != "The request took too long." {
		t.Errorf("the tool heard %q", reason)
	}
	eventually(t, "forgotten", func() bool { return e.unfinished() == 0 })
	if taskLimit(0) != 15*time.Minute || taskLimit(-4) != 15*time.Minute || taskLimit(1240) != 1240*time.Second {
		t.Error("the limit without limit_s isn't 15 minutes")
	}
}

// A stop waits for a job up to its own limit when that is later than
// DrainFor, and ends with nothing left; it isn't a break.
func TestStopWaitsForALongJob(t *testing.T) {
	tool := newSlowTool(t)
	e, conns, stop := startEngine(t, tool)
	first := nextConn(t, conns, "the first")
	if d := time.Until(e.drainLimit()); d > DrainFor {
		t.Errorf("with nothing running a stop waits %v", d)
	}
	first.task("t1", 3900)
	got(t, tool.started, "the call")
	if d := time.Until(e.drainLimit()); d < 3890*time.Second || d > 3900*time.Second {
		t.Errorf("a stop waits up to %v for a job of 3900 s", d)
	}
	go stop()
	if f := first.next(t, "drain"); f.Type != protocol.FrameDrain {
		t.Fatalf("got %s", f.Type)
	}
	tool.release <- struct{}{}
	if f := first.next(t, "the result"); f.Type != protocol.FrameResult {
		t.Fatalf("got %s", f.Type)
	}
	first.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
	stop()
	if e.unfinished() != 0 || e.breakEnds != nil {
		t.Errorf("%d unfinished after the stop", e.unfinished())
	}
}

func TestTimeWarning(t *testing.T) {
	for _, c := range []struct {
		name       string
		says, took []float64
		warn       bool
	}{
		{"nothing said", nil, nil, false},
		{"right", []float64{30, 60, 90}, []float64{31, 55, 97}, false},
		{"the first loads the model", []float64{30, 30, 30}, []float64{140, 33, 29}, false},
		{"twice as long", []float64{30, 60, 90}, []float64{62, 118, 190}, true},
		{"far shorter", []float64{300, 300}, []float64{41, 40}, true},
		{"a few seconds on a short one", []float64{1, 1}, []float64{4, 5}, false},
		{"says 0", []float64{0, 0}, []float64{40, 41}, true},
	} {
		if got := timeWarning(c.says, c.took); (got != "") != c.warn {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}
