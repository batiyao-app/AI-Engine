package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// MCPServer is a supplier's MCP server as the engine reaches it: a command
// it starts (stdio), or a URL (Streamable HTTP) on this machine or, over
// HTTPS only, on a server of the supplier's elsewhere.
type MCPServer struct {
	Name    string   `json:"name"`
	Command []string `json:"command,omitempty"`
	URL     string   `json:"url,omitempty"`
	// Headers are sent on every request to URL: the credentials the server
	// needs (e.g. Authorization). They stay with the engine on this machine,
	// in its config (readable by its owner only), and are never shown.
	Headers map[string]string `json:"headers,omitempty"`
	// Path is the PATH of the shell that added a Command server: it runs
	// with that, not the background service's bare PATH (standard §7).
	Path string `json:"path,omitempty"`
	// WhileHeld (engine 0.24.0): the server's tools are offered only while
	// an app holds them open through the control API (POST
	// /v1/tools/{server}/offer), as the Batiyao desktop app does with the
	// templates a person shares. Only a server on http://127.0.0.1.
	WhileHeld bool `json:"while_held,omitempty"`
	// Paused (engine 0.24.0): the person took the server's tools out of
	// what this machine offers, keeping its setup (batiyao-engine pause).
	Paused bool `json:"paused,omitempty"`
	// logs gets what the server prints, while it is being added; otherwise
	// that is dropped: it could hold people's words.
	logs   func(string)
	locked bool // the caller holds this plugin (lockPlugin)
}

// searchPath is the PATH a Command server runs with: the one it was added
// with, or, for one saved before 0.17.0, this process's PATH and, on a Mac,
// Homebrew's folders.
func (s MCPServer) searchPath() string {
	if s.Path != "" {
		return s.Path
	}
	p := os.Getenv("PATH")
	if runtime.GOOS == "darwin" {
		for _, d := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			if !slices.Contains(filepath.SplitList(p), d) {
				p += string(os.PathListSeparator) + d
			}
		}
	}
	return p
}

// lookIn finds a command the way a shell with that PATH would.
func lookIn(name, path string) string {
	if strings.ContainsRune(name, os.PathSeparator) || strings.ContainsRune(name, '/') {
		return name
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = []string{"", ".exe", ".cmd", ".bat", ".com"}
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			continue
		}
		for _, x := range exts {
			f := filepath.Join(d, name+x)
			if fi, err := os.Stat(f); err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return f
			}
		}
	}
	return name
}

// withPath is env with PATH set to path.
func withPath(env []string, path string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !strings.EqualFold(k, "PATH") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+path)
}

// mcpTransport carries Streamable HTTP requests (tests swap it).
var mcpTransport http.RoundTripper = http.DefaultTransport

// OnThisMachine says whether the server runs on the engine's own machine:
// a command the engine starts, or a URL on a loopback address.
func (s MCPServer) OnThisMachine() bool {
	if s.URL == "" {
		return len(s.Command) > 0
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// CheckURL says whether the engine may reach a server at this URL: plain
// http only on this machine, https anywhere, and no credentials in the URL.
func (s MCPServer) CheckURL() error {
	if s.URL == "" {
		return nil
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not a URL", s.URL)
	}
	if u.User != nil {
		return errors.New("put credentials in a header (--header), not in the URL")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if s.OnThisMachine() {
			return nil
		}
		return fmt.Errorf("a server that isn't on this machine must use https: %s", s.URL)
	}
	return fmt.Errorf("%q is not an http or https URL", s.URL)
}

func (s MCPServer) String() string {
	if s.URL != "" {
		return s.URL
	}
	return strings.Join(s.Command, " ")
}

// MCPTool is one tool as tools/list answers it.
type MCPTool struct {
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	InputSchema json.RawMessage            `json:"inputSchema"`
	Meta        map[string]json.RawMessage `json:"_meta"`
}

func (t MCPTool) metaString(key string) string {
	var s string
	_ = json.Unmarshal(t.Meta[key], &s)
	return s
}

const mcpVersion = "2025-06-18"

// mcpClient is an MCP client session to one server.
type mcpClient struct {
	srv  MCPServer
	mu   sync.Mutex
	next int

	// stdio
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	pending map[int]chan json.RawMessage
	pmu     sync.Mutex
	dead    chan struct{}
	exited  chan struct{} // closed once the process has been reaped
	logs    *lineWriter   // where what it prints goes, if anywhere
	free    func()        // lets the plugin's next request start

	// Streamable HTTP
	http    *http.Client
	session string
}

type rpcReply struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// dialMCP connects and initializes a session.
func dialMCP(ctx context.Context, srv MCPServer) (*mcpClient, error) {
	c, err := dialStarted(ctx, srv)
	if err != nil && c != nil {
		c.Close()
		c = nil
	}
	return c, err
}

// dialStarted is dialMCP, but a server that started and then failed to
// initialize is returned too, still running, for the caller to stop.
func dialStarted(ctx context.Context, srv MCPServer) (*mcpClient, error) {
	c := &mcpClient{srv: srv, pending: map[int]chan json.RawMessage{}}
	if srv.URL != "" {
		if err := srv.CheckURL(); err != nil {
			return nil, err
		}
		// Each session has its own connections, closed with it: nothing of
		// one session's connection is reused by the next.
		tr := mcpTransport
		if t, ok := tr.(*http.Transport); ok {
			tr = t.Clone()
		}
		c.http = &http.Client{Transport: tr} // each message has its own deadline (post)
		if srv.WhileHeld {
			// Its saved token goes only to the address the app named.
			c.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		}
	} else if len(srv.Command) > 0 {
		if name, _, is := pluginVersion(srv); is && !srv.locked {
			free, err := lockPlugin(ctx, srv.Command[3], name)
			if err != nil {
				return nil, err
			}
			c.free = free
		}
		if err := c.startStdio(); err != nil {
			if c.free != nil {
				c.free()
			}
			return nil, err
		}
	} else {
		return nil, errors.New("an MCP server needs a command or a URL")
	}
	ctx, cancel := startWithin(ctx, srv)
	defer cancel()
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := c.call(ctx, "initialize", map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "batiyao-engine", "version": Version}}, &init); err != nil {
		return c, fmt.Errorf("initialize: %w", err)
	}
	_ = c.notify(ctx, "notifications/initialized")
	return c, nil
}

func (c *mcpClient) startStdio() error {
	path := c.srv.searchPath()
	cmd := exec.Command(lookIn(c.srv.Command[0], path), c.srv.Command[1:]...)
	cmd.Env = withPath(os.Environ(), path)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = io.Discard
	if c.srv.logs != nil {
		c.logs = &lineWriter{say: c.srv.logs}
		cmd.Stderr = c.logs
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", c.srv, err)
	}
	c.cmd, c.stdin, c.dead, c.exited = cmd, in, make(chan struct{}), make(chan struct{})
	liveServers.Lock()
	if liveServers.exited == nil {
		liveServers.exited = map[*mcpClient]chan struct{}{}
	}
	liveServers.exited[c] = c.exited
	liveServers.Unlock()
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 700<<20)
		for sc.Scan() {
			var r rpcReply
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == nil {
				continue // a notification or log line
			}
			c.pmu.Lock()
			ch := c.pending[*r.ID]
			delete(c.pending, *r.ID)
			c.pmu.Unlock()
			if ch != nil {
				ch <- append([]byte(nil), sc.Bytes()...)
			}
		}
		close(c.dead)
		_ = cmd.Wait()
		liveServers.Lock()
		delete(liveServers.exited, c)
		liveServers.Unlock()
		if c.free != nil {
			c.free()
		}
		close(c.exited)
	}()
	return nil
}

// lineWriter says each whole line written to it, until it is muted.
type lineWriter struct {
	mu   sync.Mutex
	say  func(string)
	rest []byte
}

func (l *lineWriter) mute() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.say = nil
}

func (l *lineWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.say == nil {
		return len(p), nil
	}
	l.rest = append(l.rest, p...)
	for {
		i := bytes.IndexByte(l.rest, '\n')
		if i < 0 {
			return len(p), nil
		}
		if s := strings.TrimSpace(string(l.rest[:i])); s != "" {
			l.say(s)
		}
		l.rest = l.rest[i+1:]
	}
}

// stop ends the session like Close and, for a stdio server, returns once
// its process has ended and been reaped (killed after stopGrace), so none
// is left behind when the engine reopens or replaces its own program.
func (c *mcpClient) stop() {
	c.Close()
	if c.cmd == nil || c.cmd.Process == nil {
		return
	}
	select {
	case <-c.exited:
	case <-time.After(stopGrace + 2*time.Second):
		// Its output is still held open, by a program it started: reap it
		// here, but not for ever (a process stuck in a driver doesn't end
		// even when killed, and the engine must still reopen).
		_ = c.cmd.Process.Kill()
		reaped := make(chan struct{})
		go func() { _, _ = c.cmd.Process.Wait(); close(reaped) }()
		select {
		case <-reaped:
		case <-time.After(2 * time.Second):
			log.Printf("%s didn't end when stopped; going on without it", c.srv)
		}
	}
}

// liveServers are the stdio server processes this program started that
// haven't been reaped yet, so a program about to replace itself can wait
// for them (WaitServers).
var liveServers struct {
	sync.Mutex
	exited map[*mcpClient]chan struct{}
}

// WaitServers waits up to limit for every stdio server this program
// started to end and be reaped: call it before replacing the program in
// place, which would leave them unreaped.
func WaitServers(limit time.Duration) {
	liveServers.Lock()
	var chans []chan struct{}
	for _, ch := range liveServers.exited {
		chans = append(chans, ch)
	}
	liveServers.Unlock()
	deadline := time.After(limit)
	for _, ch := range chans {
		select {
		case <-ch:
		case <-deadline:
			return
		}
	}
}

// Close ends the session: a stdio server's stdin is closed, and the
// process is stopped if it hasn't exited 3 seconds later; an HTTP session
// is deleted.
func (c *mcpClient) Close() {
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.stdin.Close()
		go func(p *os.Process, dead chan struct{}) {
			select {
			case <-dead:
			case <-time.After(stopGrace):
				_ = p.Kill()
			}
		}(c.cmd.Process, c.dead)
		if c.logs != nil {
			// Its last words, then no more: whoever listens may be gone.
			select {
			case <-c.exited:
			case <-time.After(stopGrace + time.Second):
			}
			c.logs.mute()
		}
	}
	if c.http != nil && c.session != "" {
		req, _ := http.NewRequest(http.MethodDelete, c.srv.URL, nil)
		c.setHeaders(req)
		req.Header.Set("Mcp-Session-Id", c.session)
		if resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: c.http.Transport}).Do(req); err == nil {
			resp.Body.Close()
		}
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
}

// write sends a stdio server one message. When ctx ends and the server still
// isn't reading after stopGrace, it is stopped: the write would never end,
// and nothing else could be sent.
func (c *mcpClient) write(ctx context.Context, msg []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	written := make(chan struct{})
	defer close(written)
	defer context.AfterFunc(ctx, func() {
		select {
		case <-written:
		case <-time.After(stopGrace):
			_ = c.cmd.Process.Kill()
			_ = c.stdin.Close()
		}
	})()
	_, err := c.stdin.Write(append(msg, '\n'))
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *mcpClient) notify(ctx context.Context, method string) error {
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	if c.http != nil {
		_, err := c.post(ctx, msg, -1)
		return err
	}
	return c.write(ctx, msg)
}

// stopGrace is how long a stdio server has to exit once its stdin closes.
const stopGrace = 3 * time.Second

// cancelled tells the server the engine no longer wants request id's
// answer (Batiyao cancelled the task, or it ran out of time), so it can
// stop the work.
func (c *mcpClient) cancelled(id int, reason string) {
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id, "reason": reason}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c.http != nil {
		_, _ = c.post(ctx, msg, -1)
		return
	}
	_ = c.write(ctx, msg)
}

// call sends one request and decodes its result.
func (c *mcpClient) call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	var raw []byte
	var err error
	if c.http != nil {
		raw, err = c.post(ctx, msg, id)
	} else {
		raw, err = c.stdioCall(ctx, msg, id)
	}
	if err != nil {
		if ctx.Err() != nil && method == "tools/call" {
			reason := "The person cancelled the request."
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				reason = "The request took too long."
			}
			c.cancelled(id, reason)
		}
		return err
	}
	var r rpcReply
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("bad reply: %v", err)
	}
	if r.Error != nil {
		return fmt.Errorf("%s: error %d: %s", method, r.Error.Code, r.Error.Message)
	}
	if out == nil {
		return nil
	}
	if p, ok := out.(*json.RawMessage); ok {
		*p = r.Result
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

func (c *mcpClient) stdioCall(ctx context.Context, msg []byte, id int) ([]byte, error) {
	ch := make(chan json.RawMessage, 1)
	c.pmu.Lock()
	c.pending[id] = ch
	c.pmu.Unlock()
	if err := c.write(ctx, msg); err != nil {
		c.pmu.Lock()
		delete(c.pending, id)
		c.pmu.Unlock()
		return nil, err
	}
	select {
	case r := <-ch:
		return r, nil
	case <-c.dead:
		return nil, errors.New("the MCP server stopped")
	case <-ctx.Done():
		c.pmu.Lock()
		delete(c.pending, id)
		c.pmu.Unlock()
		return nil, ctx.Err()
	}
}

// post sends one message over Streamable HTTP and returns the reply with
// this id, from a JSON body or an event stream.
func (c *mcpClient) post(ctx context.Context, msg []byte, id int) ([]byte, error) {
	if _, has := ctx.Deadline(); !has {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 16*time.Minute)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.srv.URL, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", mcpVersion)
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		c.session = s
	}
	if id < 0 {
		return nil, nil // a notification: 202
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("MCP server answered %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 1<<20), 700<<20)
		var data bytes.Buffer
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "data:"):
				data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			case line == "" && data.Len() > 0:
				var r rpcReply
				if json.Unmarshal(data.Bytes(), &r) == nil && r.ID != nil && *r.ID == id {
					return data.Bytes(), nil
				}
				data.Reset()
			}
		}
		if data.Len() > 0 {
			return data.Bytes(), nil
		}
		return nil, errors.New("the event stream ended without a reply")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 700<<20))
}

// setHeaders adds the supplier's own headers (credentials) for the server.
func (c *mcpClient) setHeaders(req *http.Request) {
	for k, v := range c.srv.Headers {
		req.Header.Set(k, v)
	}
}

// listTools pages through tools/list.
func (c *mcpClient) listTools(ctx context.Context) ([]MCPTool, error) {
	var all []MCPTool
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Tools      []MCPTool `json:"tools"`
			NextCursor string    `json:"nextCursor"`
		}
		if err := c.call(ctx, "tools/list", params, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Tools...)
		if page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// callTool runs one tool and returns its raw CallToolResult.
// readResource reads one resource (resources/read) as bytes: its blob, or
// its text.
func (c *mcpClient) readResource(ctx context.Context, uri string) ([]byte, error) {
	var res struct {
		Contents []struct {
			URI  string  `json:"uri"`
			Blob *string `json:"blob"`
			Text *string `json:"text"`
		} `json:"contents"`
	}
	if err := c.call(ctx, "resources/read", map[string]any{"uri": uri}, &res); err != nil {
		return nil, err
	}
	for _, ct := range res.Contents {
		switch {
		case ct.URI != uri:
		case ct.Blob != nil:
			return base64.StdEncoding.DecodeString(*ct.Blob)
		case ct.Text != nil:
			return []byte(*ct.Text), nil
		}
	}
	return nil, fmt.Errorf("resources/read of %s gave no contents for it", uri)
}

func (c *mcpClient) callTool(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	var res json.RawMessage
	err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &res)
	return res, err
}
