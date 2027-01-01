package main

// The local control API (standard §8, engine 0.19.0): apps on this machine
// (the Batiyao desktop app, or a script of the owner's) see and manage the
// engine. Loopback only, a token on every request, nothing from a browser
// or another host. Routes and JSON: docs/CONTROL-API.md.

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
	"github.com/batiyao-app/AI-Engine/adapters/comfyui"
	"github.com/batiyao-app/AI-Engine/engine"
	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

const (
	tokenFile = "control.token"
	portFile  = "control.port"
)

type control struct {
	home    string
	port    int
	token   string
	cur     atomic.Pointer[engine.Engine] // the engine that's running now
	testing sync.Mutex                    // one self-test at a time
	ops     sync.Mutex                    // one change at a time, like one command at a time
	logs    *logRing
	flows   sync.Map // sign-ins going on, by a name only the app has
}

// controlToken reads the token, or makes one: 32 random bytes, readable
// only by this user. A token file others can read is replaced.
func controlToken(home string) (string, error) {
	p := filepath.Join(home, tokenFile)
	if fi, err := os.Stat(p); err == nil && (runtime.GOOS == "windows" || fi.Mode().Perm()&0o077 == 0) {
		if b, err := os.ReadFile(p); err == nil {
			if t := strings.TrimSpace(string(b)); len(t) == 64 {
				if _, err := hex.DecodeString(t); err == nil {
					return t, nil
				}
			}
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b)
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	_ = os.Remove(p)
	if err := os.WriteFile(p, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, os.Chmod(p, 0o600)
}

// startControl listens on 127.0.0.1 and ::1 (the same port as last time
// when it's free) and serves until ctx ends.
func startControl(ctx context.Context, home string, logs *logRing) (*control, error) {
	token, err := controlToken(home)
	if err != nil {
		return nil, err
	}
	want := 0
	if b, err := os.ReadFile(filepath.Join(home, portFile)); err == nil {
		want, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(want)))
	if err != nil && want != 0 {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, err
	}
	c := &control{home: home, port: ln.Addr().(*net.TCPAddr).Port, token: token, logs: logs}
	srv := &http.Server{Handler: c.guard(c.routes()), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	if ln6, err := net.Listen("tcp", net.JoinHostPort("::1", strconv.Itoa(c.port))); err == nil {
		go func() { _ = srv.Serve(ln6) }()
	}
	if err := os.WriteFile(filepath.Join(home, portFile), []byte(strconv.Itoa(c.port)+"\n"), 0o600); err != nil {
		_ = srv.Close()
		return nil, err
	}
	go func() {
		<-ctx.Done()
		_ = os.Remove(filepath.Join(home, portFile))
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("control API on 127.0.0.1:%d and [::1]:%d (this machine only)", c.port, c.port)
	return c, nil
}

// guard refuses anything not from this machine's own apps: a Host other
// than loopback (DNS rebinding), an Origin other than loopback (a web
// page), or a wrong token. It never sends CORS headers.
func (c *control) guard(next http.Handler) http.Handler {
	p := strconv.Itoa(c.port)
	hosts := map[string]bool{"127.0.0.1:" + p: true, "[::1]:" + p: true, "localhost:" + p: true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := net.ParseIP(hostOnly(r.RemoteAddr)); ip == nil || !ip.IsLoopback() {
			http.Error(w, "this machine only", http.StatusForbidden)
			return
		}
		if !hosts[strings.ToLower(r.Host)] {
			http.Error(w, "this machine only", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if u := strings.TrimPrefix(strings.ToLower(o), "http://"); u == strings.ToLower(o) || !hosts[u] {
				http.Error(w, "not from a web page", http.StatusForbidden)
				return
			}
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(c.token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="batiyao-engine"`)
			http.Error(w, "a token from "+tokenFile+" is needed", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func hostOnly(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return h
}

func (c *control) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /v1/status", c.status)
	m.HandleFunc("POST /v1/enrol", c.enrol)
	m.HandleFunc("GET /v1/tools", c.listTools)
	m.HandleFunc("POST /v1/tools", c.addTools)
	m.HandleFunc("POST /v1/tools/check", c.checkTools)
	m.HandleFunc("DELETE /v1/tools/{server}", c.removeTools)
	m.HandleFunc("PATCH /v1/tools/{server}", c.pauseTools)
	m.HandleFunc("POST /v1/tools/{server}/offer", c.offer)
	m.HandleFunc("POST /v1/adapters/chatgpt", c.signInChatGPT)
	m.HandleFunc("POST /v1/adapters/comfyui", c.addComfyUI)
	m.HandleFunc("GET /v1/adapters/comfyui/{server}", c.getComfyUI)
	m.HandleFunc("GET /v1/plugins", c.plugins)
	m.HandleFunc("POST /v1/plugins", c.addPlugin)
	m.HandleFunc("POST /v1/plugins/look", c.lookAtPlugin)
	m.HandleFunc("PATCH /v1/plugins/{name}", c.setPlugin)
	m.HandleFunc("GET /v1/plugins/{name}/update", c.pluginUpdate)
	m.HandleFunc("POST /v1/plugins/{name}/update", c.updatePlugin)
	m.HandleFunc("GET /v1/plugins/{name}/activity", c.pluginActivity)
	m.HandleFunc("POST /v1/plugins/{name}/sign-ins/{id}", c.signInPlugin)
	m.HandleFunc("DELETE /v1/plugins/{name}/sign-ins/{id}", c.signOutPlugin)
	m.HandleFunc("POST /v1/sign-ins/{flow}", c.finishSignIn)
	m.HandleFunc("DELETE /v1/sign-ins/{flow}", c.skipSignIn)
	m.HandleFunc("GET /v1/settings", c.getSettings)
	m.HandleFunc("PATCH /v1/settings", c.setSettings)
	m.HandleFunc("GET /v1/update", c.checkUpdate)
	m.HandleFunc("POST /v1/update", c.installUpdate)
	m.HandleFunc("GET /v1/log", c.streamLog)
	m.HandleFunc("POST /v1/hold", c.hold)
	m.HandleFunc("POST /v1/selftest", c.selftest)
	m.HandleFunc("GET /v1/notes", c.notes)
	m.HandleFunc("PUT /v1/notes/{id}", c.setNote)
	return m
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// notes is the last list of notes Batiyao sent about this machine's tools
// (PLATFORM_REQUIREMENTS §161.5), as Batiyao sent each one, with when it
// came; "notes" is empty and "received_at" absent before the first.
func (c *control) notes(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	n, err := e.Notes()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	out := map[string]any{"notes": []json.RawMessage{}}
	if n != nil {
		out["notes"], out["received_at"] = n.Notes, n.ReceivedAt
	}
	writeJSON(w, 200, out)
}

// setNote dismisses an open note: {"state": "dismissed"}, the only state
// the engine may set. The running engine tells Batiyao (note_state).
func (c *control) setNote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State string `json:"state"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.State != "dismissed" {
		fail(w, 400, `send {"state": "dismissed"}: a note is opened again on Batiyao`)
		return
	}
	e := c.cur.Load()
	if e == nil {
		fail(w, http.StatusServiceUnavailable, "starting")
		return
	}
	switch err := e.DismissNote(r.PathValue("id")); {
	case errors.Is(err, engine.ErrUnknownNote):
		fail(w, 404, err.Error())
	case errors.Is(err, engine.ErrNotConnected):
		fail(w, 409, err.Error())
	case err != nil:
		fail(w, 500, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// fresh opens the engine anew for a change, the way a separate command
// would; the running engine picks the change up from its files.
func (c *control) fresh() (*engine.Engine, error) { return engine.Open(c.home) }

func (c *control) status(w http.ResponseWriter, r *http.Request) {
	e := c.cur.Load()
	if e == nil {
		fail(w, http.StatusServiceUnavailable, "starting")
		return
	}
	name, enrolled := e.Enrolled()
	n, set := e.MaxCall()
	writeJSON(w, 200, map[string]any{
		"name": name, "enrolled": enrolled,
		"version": engine.Version, "release_hash": engine.ReleaseHash(),
		"state":         e.State(),
		"calls_running": e.InFlight(), "calls_at_once": e.Capacity(),
		"max_call_bytes": n, "max_call_set": set,
		"log_path": logPath(),
	})
}

type serverJSON struct {
	Name    string   `json:"name"`
	URL     string   `json:"url,omitempty"`
	Command []string `json:"command,omitempty"`
	Headers []string `json:"headers,omitempty"` // names only, never values
	Adapter string   `json:"adapter,omitempty"`
	// Since 0.24.0: added to be held open by an app, paused by hand, and
	// whether its tools are offered now.
	WhileHeld bool `json:"while_held"`
	Paused    bool `json:"paused"`
	Offered   bool `json:"offered"`
}

type toolJSON struct {
	Server    string   `json:"server"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Model     string   `json:"model"`
	Host      string   `json:"host"`
	Languages []string `json:"languages,omitempty"`
}

// enrol approves this computer with a Batiyao account, like
// `batiyao-engine enrol`: the approval link and code come as a `code` event
// for the app to show, then `done` with the machine's name. With an
// identity already here it answers that name, unless asked to enrol again
// as a new instance. The running engine picks the new certificate up.
func (c *control) enrol(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Again bool `json:"again"`
	}
	if r.ContentLength != 0 {
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, 400, "the body must be {} or {\"again\": true}")
			return
		}
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	if name, ok := e.Enrolled(); ok && !in.Again {
		s.event("done", map[string]any{"name": name, "enrolled_now": false})
		return
	}
	cert, err := e.Enrol(r.Context(), func(st protocol.EnrolStartReply) {
		s.event("code", map[string]any{"link": st.ApproveURL, "code": st.UserCode, "expires_at": st.ExpiresAt})
	})
	if err != nil {
		s.done(nil, err)
		return
	}
	s.event("done", map[string]any{"name": cert.Certificate.Name, "enrolled_now": true})
}

func (c *control) listTools(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	cfg := e.Config()
	out := struct {
		Servers []serverJSON `json:"servers"`
		Tools   []toolJSON   `json:"tools"`
	}{Servers: []serverJSON{}, Tools: []toolJSON{}}
	for _, s := range cfg.Servers {
		j := serverJSON{Name: s.Name, URL: s.URL, WhileHeld: s.WhileHeld, Paused: s.Paused, Offered: e.Offered(s.Name)}
		if chatgpt.IsAccountName(s.Name) {
			j.Adapter = "chatgpt" // its command carries the engine's own paths
		} else if comfyui.IsServerName(s.Name) {
			j.Adapter = "comfyui"
		} else if e.IsPlugin(s.Name) {
			j.Adapter = "plugin" // more: GET /v1/plugins
		} else {
			j.Command = s.Command
		}
		for k := range s.Headers {
			j.Headers = append(j.Headers, k)
		}
		out.Servers = append(out.Servers, j)
	}
	for _, t := range cfg.Tools {
		out.Tools = append(out.Tools, toolJSON{Server: t.Server, Name: t.Name, Kind: t.Kind, Model: t.Model, Host: hostName(t.Host), Languages: t.Languages})
	}
	writeJSON(w, 200, out)
}

// pauseTools pauses or resumes a server by hand: {"paused": true} takes
// its tools out of what this machine offers, keeping its setup (0.24.0).
func (c *control) pauseTools(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil || in.Paused == nil {
		fail(w, 400, `give {"paused": true} or {"paused": false}`)
		return
	}
	name := r.PathValue("server")
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if err := e.Pause(name, *in.Paused); errors.Is(err, engine.ErrNoServer) {
		fail(w, 404, err.Error())
		return
	} else if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"server": name, "paused": *in.Paused})
}

// offer keeps a while_held server's tools offered for as long as the
// request stays open (0.24.0, desktop CONTRACT §5.8): the app that runs
// the server holds it while it is there to answer. The server's tools are
// read again first (at the body's "url" when given: this run's address,
// http://127.0.0.1 only). Once Batiyao has them, "offered" says which
// ({"tools": [...], "paused": false}); then a keep-alive comment every 30
// seconds. When the request ends, for any reason, the tools leave what
// this machine offers within a few seconds, after what is running
// finishes; after an engine restart they stay hidden until it is opened
// again.
func (c *control) offer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil && err != io.EOF {
		fail(w, 400, "not JSON: "+err.Error())
		return
	}
	if in.URL != "" {
		if err := engine.CheckHeldURL(in.URL); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	name := r.PathValue("server")
	res, release, err := e.Offer(r.Context(), name, in.URL)
	switch {
	case errors.Is(err, engine.ErrNoServer):
		fail(w, 404, "no server named "+name)
		return
	case errors.Is(err, engine.ErrNotWhileHeld):
		writeJSON(w, 409, map[string]string{"error": err.Error() + `: add it with "while_held": true`, "code": "NOT_WHILE_HELD"})
		return
	case err != nil:
		fail(w, 502, "couldn't read the server's tools: "+err.Error())
		return
	}
	defer release()
	s, ok := newSSE(w)
	if !ok {
		return
	}
	// "offered" once Batiyao has the tools, and again when the person
	// pauses or resumes the server by hand while it is held.
	target, told := engine.OfferGen(), false
	tell := func() {
		out := res
		if out.Paused {
			out.Tools = []string{}
		}
		s.event("offered", out)
		told = true
	}
	if res.Paused {
		tell()
	}
	seen := c.cur.Load()
	keep := time.NewTicker(30 * time.Second)
	defer keep.Stop()
	look := time.NewTicker(200 * time.Millisecond)
	defer look.Stop()
	for {
		cur := c.cur.Load()
		if cur != nil && cur != seen {
			seen = cur // the engine reopened: a pause or resume shows here
			if p := cur.Paused(name); p != res.Paused {
				res.Paused, told, target = p, false, engine.OfferGen()
				if p {
					tell()
				}
			}
		}
		if !told && cur != nil && cur.State() == engine.StateConnected && cur.WelcomedGen() >= target {
			tell()
		}
		select {
		case <-r.Context().Done():
			return
		case <-look.C:
		case <-keep.C:
			s.mu.Lock()
			fmt.Fprint(s.w, ": keep-alive\n\n")
			s.f.Flush()
			s.mu.Unlock()
		}
	}
}

// hostName is where a tool runs: "local", "remote" or "external:<provider>".
func hostName(h string) string {
	if h == "" {
		return "local"
	}
	return h
}

// sse is one Server-Sent Events stream. Its Write sends each line the
// person would read as a "line" event; ShowCode sends a device code.
type sse struct {
	w   http.ResponseWriter
	f   http.Flusher
	mu  sync.Mutex
	buf strings.Builder
}

func newSSE(w http.ResponseWriter) (*sse, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	f.Flush()
	return &sse{w: w, f: f}, true
}

func (s *sse) event(name string, v any) {
	b, _ := json.Marshal(v)
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, b)
	s.f.Flush()
}

func (s *sse) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.buf.Write(p)
	text := s.buf.String()
	i := strings.LastIndexByte(text, '\n')
	var lines []string
	if i >= 0 {
		lines = strings.Split(text[:i], "\n")
		s.buf.Reset()
		s.buf.WriteString(text[i+1:])
	}
	s.mu.Unlock()
	for _, l := range lines {
		s.event("line", map[string]string{"text": l})
	}
	return len(p), nil
}

func (s *sse) say(line string) { s.event("line", map[string]string{"text": line}) }

func (s *sse) ShowCode(link, code string) {
	s.event("code", map[string]string{"link": link, "code": code})
}

func (s *sse) done(reports []engine.ToolReport, err error) {
	if rest := s.buf.String(); rest != "" {
		s.buf.Reset()
		s.say(rest)
	}
	if err != nil {
		s.event("error", map[string]string{"message": err.Error()})
		return
	}
	out := []map[string]any{}
	passed := 0
	for _, r := range reports {
		if r.OK {
			passed++
		}
		out = append(out, map[string]any{"tool": r.Tool, "kind": r.Kind, "model": r.Model, "host": hostName(r.Host), "ok": r.OK, "problem": r.Problem, "seconds": r.Seconds, "language": r.Language, "warning": r.Warning})
	}
	s.event("done", map[string]any{"reports": out, "passed": passed, "total": len(reports)})
}

func (c *control) addTools(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string            `json:"name"`
		URL       string            `json:"url"`
		Command   []string          `json:"command"`
		Headers   map[string]string `json:"headers"`
		Path      string            `json:"path"`
		Try       *bool             `json:"try"`
		WhileHeld bool              `json:"while_held"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		fail(w, 400, "not JSON: "+err.Error())
		return
	}
	if (in.URL == "") == (len(in.Command) == 0) {
		fail(w, 400, "give url or command, not both")
		return
	}
	if chatgpt.IsAccountName(in.Name) {
		fail(w, 400, "chatgpt names are for the built-in adapter: POST /v1/adapters/chatgpt")
		return
	}
	if comfyui.IsServerName(in.Name) {
		fail(w, 400, "comfyui names are for the built-in adapter: POST /v1/adapters/comfyui")
		return
	}
	srv := engine.MCPServer{Name: in.Name, URL: in.URL, Command: in.Command, Headers: in.Headers, Path: in.Path, WhileHeld: in.WhileHeld}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	reports, err := e.Add(r.Context(), srv, in.Try == nil || *in.Try, s.say)
	s.done(reports, err)
}

func (c *control) checkTools(w http.ResponseWriter, r *http.Request) {
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	reports, err := e.Check(r.Context(), s.say)
	s.done(reports, err)
}

func (c *control) removeTools(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("server")
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if chatgpt.IsAccountName(name) {
		revoked, err := e.RemoveChatGPT(r.Context(), name)
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"removed": name, "sign_in_deleted": true, "revoked": revoked})
		return
	}
	if comfyui.IsServerName(name) {
		if err := e.RemoveComfyUI(name); err != nil {
			fail(w, 404, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"removed": name, "mapping_deleted": true})
		return
	}
	if e.IsPlugin(name) {
		if err := e.RemovePlugin(name); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"removed": name, "files_deleted": true})
		return
	}
	if err := e.Remove(name); err != nil {
		fail(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"removed": name})
}

// addComfyUI offers one of the owner's ComfyUI workflows as a tool: the
// body is the mapping (as GET gives it back), with "label" for a second
// workflow and "try" false to skip the real run.
func (c *control) addComfyUI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		comfyui.Mapping
		Label string `json:"label"`
		Try   *bool  `json:"try"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 32<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, 400, "not a ComfyUI mapping: "+err.Error())
		return
	}
	m := in.Mapping
	m.Name = comfyui.DefaultName
	if in.Label != "" {
		m.Name += "-" + in.Label
	}
	if m.URL == "" {
		m.URL = "http://127.0.0.1:8188"
	}
	if err := m.Check(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	reports, err := e.AddComfyUI(r.Context(), &m, in.Try == nil || *in.Try, s.say)
	s.done(reports, err)
}

// getComfyUI gives a ComfyUI server's mapping, to change and add again.
func (c *control) getComfyUI(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	m, err := e.ComfyUIMapping(r.PathValue("server"))
	if err != nil {
		fail(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, m)
}

// signInChatGPT connects a ChatGPT account: method "device-code" (the code
// and link come as a "code" event), "browser" (Sign in with ChatGPT, opened
// on this machine) or "refresh" (enrol again from the saved sign-in).
func (c *control) signInChatGPT(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account string `json:"account"`
		Method  string `json:"method"`
		Try     *bool  `json:"try"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		fail(w, 400, "not JSON: "+err.Error())
		return
	}
	var args []string
	if in.Account != "" {
		args = append(args, "--account", in.Account)
	}
	switch in.Method {
	case "device-code":
		args = append(args, "--device-code")
	case "refresh":
		args = append(args, "--refresh")
	case "browser":
	default:
		fail(w, 400, `method is "device-code", "browser" or "refresh"`)
		return
	}
	if in.Try != nil && !*in.Try {
		args = append(args, "--no-try")
	}
	if _, err := chatgpt.AccountName(in.Account); err != nil {
		fail(w, 400, err.Error())
		return
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	reports, err := addChatGPT(r.Context(), e, args, s.say, s, nil)
	s.done(reports, err)
}

func (c *control) getSettings(w http.ResponseWriter, r *http.Request) {
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	n, set := e.MaxCall()
	_, auto := engine.UpdateSettings(engine.Home())
	writeJSON(w, 200, map[string]any{"max_call_bytes": n, "max_call_set": set, "max_call_default": engine.DefaultMaxCall(engine.MachineMemory()),
		"auto_update": auto, "auto_update_never": engine.NoAutoUpdate()})
}

// setSettings changes settings: max_call_bytes (a number, or null for the
// default) and auto_update (true or false). The running engine picks them
// up within a few seconds.
func (c *control) setSettings(w http.ResponseWriter, r *http.Request) {
	var in map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		fail(w, 400, "not JSON: "+err.Error())
		return
	}
	for k := range in {
		if k != "max_call_bytes" && k != "auto_update" {
			fail(w, 400, "unknown setting "+k)
			return
		}
	}
	c.ops.Lock()
	defer c.ops.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	if raw, ok := in["max_call_bytes"]; ok {
		if string(raw) == "null" {
			err = e.ResetMaxCall()
		} else {
			var n int64
			if err = json.Unmarshal(raw, &n); err == nil {
				err = e.SetMaxCall(n)
			}
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	if raw, ok := in["auto_update"]; ok {
		var on bool
		if err := json.Unmarshal(raw, &on); err != nil {
			fail(w, 400, "auto_update is true or false")
			return
		}
		if err := e.SetAutoUpdate(on); err != nil {
			fail(w, 500, err.Error())
			return
		}
	}
	c.getSettings(w, r)
}

func (c *control) checkUpdate(w http.ResponseWriter, r *http.Request) {
	server, _ := engine.UpdateSettings(c.home)
	l, err := engine.CheckSigned(r.Context(), server)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"current": engine.Version, "latest": l.Version, "newer": l.Newer})
}

// installUpdate installs the newest release Batiyao accepts, with the same
// checks as `batiyao-engine update`; the running engine restarts into it.
func (c *control) installUpdate(w http.ResponseWriter, r *http.Request) {
	c.ops.Lock()
	defer c.ops.Unlock()
	s, ok := newSSE(w)
	if !ok {
		return
	}
	server, _ := engine.UpdateSettings(c.home)
	l, err := engine.CheckSigned(r.Context(), server)
	if err != nil {
		s.done(nil, err)
		return
	}
	if !l.Newer {
		s.event("done", map[string]any{"updated": false, "version": engine.Version, "latest": l.Version})
		return
	}
	s.say("Installing " + l.Version + " (checking Batiyao's signature and the release's SHA256SUMS)...")
	if _, err := engine.Update(r.Context(), l); err != nil {
		s.done(nil, err)
		return
	}
	s.event("done", map[string]any{"updated": true, "version": l.Version, "restarts": true})
}

func (c *control) streamLog(w http.ResponseWriter, r *http.Request) {
	s, ok := newSSE(w)
	if !ok {
		return
	}
	past, ch, stop := c.logs.follow()
	defer stop()
	for _, l := range past {
		s.event("line", map[string]string{"text": l})
	}
	keep := time.NewTicker(30 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case l := <-ch:
			s.event("line", map[string]string{"text": l})
		case <-keep.C:
			s.mu.Lock()
			fmt.Fprint(s.w, ": keep-alive\n\n")
			s.f.Flush()
			s.mu.Unlock()
		}
	}
}

// logRing keeps the engine's recent log lines and passes new ones on.
type logRing struct {
	mu    sync.Mutex
	max   int
	lines []string
	part  strings.Builder
	subs  map[chan string]struct{}
}

func newLogRing(max int) *logRing { return &logRing{max: max, subs: map[chan string]struct{}{}} }

func (l *logRing) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.part.Write(p)
	text := l.part.String()
	i := strings.LastIndexByte(text, '\n')
	if i < 0 {
		return len(p), nil
	}
	l.part.Reset()
	l.part.WriteString(text[i+1:])
	for _, line := range strings.Split(text[:i], "\n") {
		l.lines = append(l.lines, line)
		if len(l.lines) > l.max {
			l.lines = l.lines[len(l.lines)-l.max:]
		}
		for ch := range l.subs {
			select {
			case ch <- line:
			default: // a slow reader misses lines rather than stalling the engine
			}
		}
	}
	return len(p), nil
}

func (l *logRing) follow() ([]string, chan string, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan string, 256)
	l.subs[ch] = struct{}{}
	past := append([]string(nil), l.lines...)
	return past, ch, func() {
		l.mu.Lock()
		delete(l.subs, ch)
		l.mu.Unlock()
	}
}

// hold pauses Batiyao's requests to the running engine for as long as the
// request stays open: "held" once the running requests have finished,
// then a keep-alive comment every 30 seconds.
func (c *control) hold(w http.ResponseWriter, r *http.Request) {
	s, ok := newSSE(w)
	if !ok {
		return
	}
	if e := c.cur.Load(); e != nil {
		defer e.Hold(r.Context(), s.say)()
	}
	s.event("held", map[string]any{"paused": c.cur.Load() != nil})
	keep := time.NewTicker(30 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keep.C:
			s.mu.Lock()
			fmt.Fprint(s.w, ": keep-alive\n\n")
			s.f.Flush()
			s.mu.Unlock()
		}
	}
}

// selftest runs a self-test (as `batiyao-engine selftest`) of an enrolled
// server by name, or of one not added yet by url or command, with the
// running engine paused meanwhile. Events: "trying" as each call starts,
// "case" as it ends, "line", and "done" with every result.
func (c *control) selftest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Server  string            `json:"server"`
		URL     string            `json:"url"`
		Command []string          `json:"command"`
		Headers map[string]string `json:"headers"`
		Path    string            `json:"path"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil && err != io.EOF {
		fail(w, 400, "not JSON: "+err.Error())
		return
	}
	if in.URL != "" && len(in.Command) > 0 {
		fail(w, 400, "give url or command, not both")
		return
	}
	var srv *engine.MCPServer
	if in.URL != "" || len(in.Command) > 0 {
		srv = &engine.MCPServer{URL: in.URL, Command: in.Command, Headers: in.Headers, Path: in.Path}
	}
	c.testing.Lock() // one self-test at a time
	defer c.testing.Unlock()
	e, err := c.fresh()
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s, ok := newSSE(w)
	if !ok {
		return
	}
	if cur := c.cur.Load(); cur != nil {
		defer cur.Hold(r.Context(), s.say)()
	}
	reports, cases, notes, err := e.SelfTestEach(r.Context(), srv, in.Server, func(line string) {
		if !strings.HasPrefix(line, "Trying ") {
			s.say(line)
		}
	}, func(cr engine.CaseReport, done bool) {
		if done {
			s.event("case", cr)
		} else {
			s.event("trying", map[string]string{"tool": cr.Tool, "kind": cr.Kind, "model": cr.Model, "case": cr.Case})
		}
	})
	if err != nil {
		s.event("error", map[string]string{"message": err.Error()})
		return
	}
	passed, all := 0, true
	for _, t := range reports {
		all = all && t.Problem == ""
	}
	for _, cr := range cases {
		if cr.OK {
			passed++
		} else {
			all = false
		}
	}
	if reports == nil {
		reports = []engine.ToolReport{}
	}
	if cases == nil {
		cases = []engine.CaseReport{}
	}
	if notes == nil {
		notes = []spec.ListingNote{}
	}
	s.event("done", map[string]any{"ok": all, "passed": passed, "total": len(cases), "tools": reports, "cases": cases, "notes": notes})
}
