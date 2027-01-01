package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/gorilla/websocket"
)

// standStill sets how long a connection may stand still, for one test.
func standStill(t *testing.T, read, write time.Duration) {
	r, w := readWait, writeWait
	readWait, writeWait = read, write
	t.Cleanup(func() { readWait, writeWait = r, w })
}

// slowLine is a listener whose connections take at most rate bytes a second
// from the engine while slow is on, and hold little in between.
type slowLine struct {
	net.Listener
	rate int
	slow *atomic.Bool
}

func (l slowLine) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	_ = c.(*net.TCPConn).SetReadBuffer(32 << 10)
	return slowConn{c, l}, nil
}

type slowConn struct {
	net.Conn
	l slowLine
}

func (c slowConn) Read(b []byte) (int, error) {
	if c.l.slow.Load() && len(b) > c.l.rate/50 {
		b = b[:c.l.rate/50]
	}
	n, err := c.Conn.Read(b)
	if c.l.slow.Load() {
		time.Sleep(time.Duration(n) * time.Second / time.Duration(c.l.rate))
	}
	return n, err
}

// sender is how the engine sends on the connection it has now.
func sender(t *testing.T, e *Engine) (send func(protocol.Frame) error) {
	t.Helper()
	eventually(t, "welcomed", func() bool {
		e.mu.Lock()
		defer e.mu.Unlock()
		send = e.sendFrame
		return send != nil
	})
	return send
}

// A task carries the person's files: on a slow line it arrives for longer
// than the connection may stand still, and is run all the same.
func TestTaskArrivesSlowly(t *testing.T) {
	tool := newSlowTool(t)
	standStill(t, 600*time.Millisecond, time.Minute)
	_, conns, _ := startEngine(t, tool)
	b := nextConn(t, conns, "the first")

	words := strings.Repeat("a lamp by the window ", 5000)
	req, _ := json.Marshal(map[string]any{"name": "s/slow", "arguments": map[string]any{"prompt": words}})
	task, _ := json.Marshal(protocol.Frame{Type: protocol.FrameTask, TaskID: "t1", Request: req})
	b.mu.Lock()
	w, err := b.c.NextWriter(websocket.TextMessage)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for n := len(task) / 12; len(task) > 0; time.Sleep(150 * time.Millisecond) {
		n = min(n, len(task))
		if _, err := w.Write(task[:n]); err != nil {
			t.Fatalf("the engine hung up after %v: %v", time.Since(start), err)
		}
		task = task[n:]
	}
	_ = w.Close()
	b.mu.Unlock()
	if took := time.Since(start); took < 2*readWait {
		t.Fatalf("sent in %v: too fast to show anything", took)
	}
	select {
	case asked := <-tool.asked:
		if !strings.Contains(asked, words) {
			t.Errorf("the tool got %d bytes, not all that was sent", len(asked))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the task never reached the tool")
	}
}

// The longest text Batiyao sends (text.generate's prompt), in a script whose
// letters are three bytes each, is 1.2 MB: no limit on a call may cut it.
func TestLongestTextArrivesWhole(t *testing.T) {
	tool := newSlowTool(t)
	_, conns, _ := startEngine(t, tool)
	b := nextConn(t, conns, "the first")
	const most = 400000
	words := strings.Repeat("မြန်မာစာ", most/8)
	if n := utf8.RuneCountInString(words); n != most || len(words) != 3*n {
		t.Fatalf("%d characters in %d bytes", n, len(words))
	}
	req, _ := json.Marshal(map[string]any{"name": "s/slow", "arguments": map[string]any{"prompt": words}})
	b.send(protocol.Frame{Type: protocol.FrameTask, TaskID: "t1", Request: req})
	select {
	case asked := <-tool.asked:
		if !strings.Contains(asked, words) {
			t.Errorf("the tool got %d bytes, not all that was sent", len(asked))
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the task never reached the tool")
	}
	tool.release <- struct{}{}
	if f := b.next(t, "its result"); f.Type != protocol.FrameResult || f.TaskID != "t1" {
		t.Fatalf("got %s %s, want t1's result", f.Type, f.TaskID)
	}
	b.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
}

// A connection on which nothing comes at all is still given up, before and
// after the welcome, and a new one made.
func TestSilentConnectionEnds(t *testing.T) {
	tool := newSlowTool(t)
	standStill(t, 300*time.Millisecond, time.Minute)
	_, conns, _ := startEngine(t, tool)
	nextConn(t, conns, "the first")
	nextConn(t, conns, "the one after the silence")
}

// A long answer goes out for longer than the connection may stand still, and
// the engine goes on receiving meanwhile: here a task, and pings, each of
// which gets its own pong after it (Batiyao counts them).
func TestLongAnswerOnASlowLine(t *testing.T) {
	tool := newSlowTool(t)
	standStill(t, time.Minute, time.Second)
	slow := &atomic.Bool{}
	e, conns, _ := startEngineOn(t, tool, func(l net.Listener) net.Listener { return slowLine{l, 5 << 20, slow} })
	b := nextConn(t, conns, "the first")

	send := sender(t, e)
	slow.Store(true)
	long := make([]byte, 14<<20)
	sent := make(chan error, 1)
	start := time.Now()
	go func() {
		sent <- send(protocol.Frame{Type: protocol.FrameFile, ID: "long", Data: long})
	}()
	time.Sleep(200 * time.Millisecond)
	for range 5 {
		b.send(protocol.Frame{Type: protocol.FramePing})
	}
	b.task("t1", 60)
	got(t, tool.started, "a task that came while the long answer was going out")
	if len(b.frames) > 0 {
		t.Fatal("the long answer was through already: too fast to show anything")
	}
	if err := <-sent; err != nil {
		t.Fatalf("the long answer was cut off after %v: %v", time.Since(start), err)
	}
	if took := time.Since(start); took < 2*writeWait {
		t.Fatalf("sent in %v: too fast to show anything", took)
	}
	if f := b.next(t, "the long answer"); f.ID != "long" || len(f.Data) != len(long) {
		t.Fatalf("got %s %s with %d bytes", f.Type, f.ID, len(f.Data))
	}
	for i := range 5 {
		if f := b.next(t, "a pong for each ping"); f.Type != protocol.FramePong {
			t.Fatalf("got %s, want pong %d of 5", f.Type, i+1)
		}
	}
	b.send(protocol.Frame{Type: protocol.FramePing})
	if f := b.next(t, "the pong for a later ping"); f.Type != protocol.FramePong {
		t.Fatalf("got %s, want one more pong", f.Type)
	}
	tool.release <- struct{}{}
	if f := b.next(t, "the task's result"); f.Type != protocol.FrameResult {
		t.Fatalf("got %s, want five pongs, one more, and then the result", f.Type)
	}
	slow.Store(false)
	b.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
	if f := b.next(t, "the purge"); f.Type != protocol.FramePurged {
		t.Fatalf("got %s, want the purge", f.Type)
	}
}

// A request the engine has counts as its own once it was read, so one that
// comes again, on this connection or the next, is run once.
func TestATaskThatComesAgainRunsOnce(t *testing.T) {
	tool := newSlowTool(t)
	_, conns, _ := startEngine(t, tool)
	b := nextConn(t, conns, "the first")
	b.task("t1", 60)
	b.task("t1", 60)
	b.send(protocol.Frame{Type: protocol.FramePing})
	if f := b.next(t, "the pong"); f.Type != protocol.FramePong {
		t.Fatalf("got %s, want the pong", f.Type)
	}
	_ = b.c.Close() // the pong said that both were read
	b = nextConn(t, conns, "the one after the break")
	if len(b.hello.Running) != 1 || b.hello.Running[0] != "t1" {
		t.Errorf("the hello names %q, want t1", b.hello.Running)
	}
	b.task("t1", 60)
	got(t, tool.started, "the call")
	tool.release <- struct{}{}
	if f := b.next(t, "its result"); f.Type != protocol.FrameResult || f.TaskID != "t1" {
		t.Fatalf("got %s %s, want t1's result", f.Type, f.TaskID)
	}
	b.send(protocol.Frame{Type: protocol.FrameAck, TaskID: "t1"})
	if f := b.next(t, "the purge"); f.Type != protocol.FramePurged {
		t.Fatalf("got %s, want the purge", f.Type)
	}
	if len(tool.started) > 0 {
		t.Error("the tool was called more than once")
	}
}

// A side that takes nothing ends the sending.
func TestSendingToNobodyEnds(t *testing.T) {
	tool := newSlowTool(t)
	standStill(t, time.Minute, 300*time.Millisecond)
	slow := &atomic.Bool{}
	e, conns, _ := startEngineOn(t, tool, func(l net.Listener) net.Listener { return slowLine{l, 100, slow} })
	nextConn(t, conns, "the first")
	send := sender(t, e)
	slow.Store(true)
	start := time.Now()
	err := send(protocol.Frame{Type: protocol.FrameFile, ID: "long", Data: make([]byte, 20<<20)})
	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("after %v: %v, want it given up", time.Since(start), err)
	}
	slow.Store(false)
}

// A long answer may still be in the system's hands when it counts as sent:
// it gets longer before it is forgotten, a short one doesn't.
func TestAckWaitGrowsWithTheAnswer(t *testing.T) {
	for _, c := range []struct {
		result, file int
		want         time.Duration
	}{
		{200, 0, AckWait},
		{200, 1 << 20, AckWait + 64*time.Second},
		{2 << 20, 2<<20 - 1, AckWait + 255*time.Second},
		{0, 300 << 20, AckWait + 256*time.Second},
	} {
		f := protocol.Frame{Result: make([]byte, c.result), Files: []protocol.FileData{{Data: make([]byte, c.file)}}}
		if got := ackWait(f); got != c.want {
			t.Errorf("%d + %d bytes: %v, want %v", c.result, c.file, got, c.want)
		}
	}
}

// An update downloads for as long as it keeps coming, and is given up when
// nothing comes.
func TestSlowDownload(t *testing.T) {
	old := quietWait
	quietWait = 300 * time.Millisecond
	t.Cleanup(func() { quietWait = old })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := range 10 {
			if r.URL.Path == "/stops" && i == 3 {
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
				return
			}
			fmt.Fprint(w, "piece ")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer srv.Close()
	if b, err := get(context.Background(), srv.URL+"/slow", 1<<10); err != nil || string(b) != strings.Repeat("piece ", 10) {
		t.Errorf("a slow one: %q, %v", b, err)
	}
	start := time.Now()
	if _, err := get(context.Background(), srv.URL+"/stops", 1<<10); err == nil || !strings.Contains(err.Error(), "nothing came") || time.Since(start) > 3*time.Second {
		t.Errorf("one that stops, after %v: %v", time.Since(start), err)
	}
	if _, err := get(context.Background(), srv.URL+"/slow", 20); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("one that is too large: %v", err)
	}
}
