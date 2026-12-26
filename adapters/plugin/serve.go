package plugin

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
)

const (
	startLimit = 30 * time.Second
	maxMemory  = 1 << 30 // the most a plugin may use
	// MaxRequest is the largest request read at all, as JSON with its files
	// in base64: eight files as large as a plugin may be given.
	MaxRequest   = 128 << 20
	maxTimers    = 10000
	maxLogLines  = 200
	maxLogLine   = 4000
	maxSent      = 512 << 20 // what the code sends before it waits
	exitGrace    = 2 * time.Second
	maxListPages = 5
)

// Kind is one capability a plugin offers, and the tool that does it.
type Kind struct {
	Kind  string `json:"kind"`
	Model string `json:"model"`
	Host  string `json:"host"`
	Tool  string `json:"tool"`
}

// Running is one plugin about to run.
type Running struct {
	Manifest *Manifest
	Files    map[string][]byte
	Settings map[string]json.RawMessage
	Data     string // the folder of its storage and cookie marks; "" keeps none
	SignIns  string // the folder of its sign-ins' tokens; "" has none
	Activity string // the file of its list of connections; "" keeps none
	Cache    string // the folder of QuickJS's compiled form; "" keeps none
	Compiled string // that of the plugin's own WebAssembly modules
	Agreed   []Kind // the only tools it may offer
	// Own is the person's own use: the plugin's tools as they are, marked or
	// not, with nothing translated.
	Own    bool
	Log    io.Writer
	memory int64
	alone  bool // the process is only for this plugin (Command)
	slow   bool // interpreted, for tests
}

type outFile struct {
	mime, name string
	data       []byte
	done       bool
	calls      []int64
	entry      *Activity
	named      bool // an answer gave it
}

type timerSet struct {
	mu sync.Mutex
	m  map[int64]*time.Timer
}

// runner is one plugin running: its code in a vm that only loop touches,
// and what it asked for, answered by messages.
type runner struct {
	Running
	vm    *vm
	web   *web
	store storage
	keys  keyring

	qmu   sync.Mutex
	queue []message
	wake  chan struct{}

	timers  timerSet
	files   map[int64]*outFile
	lastID  int64
	calls   map[int64]bool    // tools/call running now
	alive   map[string]func() // by progress token: more time for its call
	serving chan struct{}

	amu     sync.Mutex
	answers map[int64]func(answer)
	failed  error // the code ended for good

	lmu   sync.Mutex
	lines int
}

type answer struct {
	m   json.RawMessage
	err error
}

func (r *runner) tell(m message) {
	r.qmu.Lock()
	r.queue = append(r.queue, m)
	r.qmu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// done answers something the plugin asked for.
func (r *runner) done(id int64, v any, buf []byte, err error) {
	m := map[string]any{"t": "done", "id": id}
	var we webError
	var pe plain
	switch {
	case errors.As(err, &we):
		m["error"], m["name"] = we.text, we.name
	case errors.As(err, &pe):
		m["error"] = string(pe)
	case err != nil:
		m["error"], m["name"] = err.Error(), "TypeError"
	default:
		m["v"] = v
	}
	b, _ := json.Marshal(m)
	r.tell(message{json: b, buf: buf})
}

func (r *runner) log(s string) {
	if r.web != nil {
		s = r.web.hide(s)
	}
	s = clip(s, maxLogLine)
	r.lmu.Lock()
	defer r.lmu.Unlock()
	if r.lines++; r.lines > maxLogLines || r.Log == nil {
		return
	}
	fmt.Fprintln(r.Log, strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\n", " "))
}

// start puts the plugin's code in a sandbox and runs its entry point.
func start(ctx context.Context, in Running) (*runner, error) {
	r := &runner{Running: in, wake: make(chan struct{}, 1), files: map[int64]*outFile{}, calls: map[int64]bool{},
		serving: make(chan struct{}), alive: map[string]func(){}, answers: map[int64]func(answer){}, timers: timerSet{m: map[int64]*time.Timer{}}}
	if r.memory == 0 {
		r.memory = maxMemory
	}
	list := newActivityLog(in.Activity)
	w := &web{m: in.Manifest, cookies: &cookies{}, list: list, signIns: newSignIns(in.Manifest, in.SignIns, list), log: r.log, tell: r.tell,
		fetching: map[int64]context.CancelFunc{}, sockets: map[int64]*socket{}}
	if in.Data != "" {
		w.cookies.dir, r.store.dir = in.Data+"/cookies", in.Data+"/storage"
	}
	conf := map[string]json.RawMessage{}
	for _, s := range in.Manifest.Settings {
		v := s.Default
		if x, ok := in.Settings[s.Key]; ok {
			v = x
		}
		if len(v) == 0 || string(v) == "null" {
			continue
		}
		conf[s.Key] = v
		if x, ok := newSecret(s, v); ok {
			w.secrets = append(w.secrets, x)
		}
	}
	r.web = w
	entry, ok := in.Files[in.Manifest.EntryPoint]
	if !ok {
		return nil, errors.New("the plugin's entry point is missing")
	}
	var err error
	own := map[[32]byte]bool{}
	for name, b := range in.Files {
		if strings.EqualFold(path.Ext(name), ".wasm") {
			own[sha256.Sum256(b)] = true
		}
	}
	if r.vm, err = newVM(ctx, vmOptions{Memory: r.memory, CacheDir: in.Cache, WasmDir: in.Compiled, OwnWasm: own, Slow: in.slow, Alone: in.alone}); err != nil {
		return nil, err
	}
	if in.alone {
		debug.SetGCPercent(-1) // see Command
		r.vm.tidies = true
	}
	r.vm.weigh(r.memory)
	r.vm.limit = time.Now().Add(startLimit)
	// Why the code didn't start, without the settings in it.
	stopped := func(err error) error {
		r.vm.close()
		if ctx.Err() == nil && r.vm.halted {
			return errors.New("the plugin's code didn't finish starting in " + startLimit.String())
		}
		return errors.New(hidden(w.secrets, err.Error()))
	}
	hosts := []string{}
	for _, h := range in.Manifest.Hosts {
		hosts = append(hosts, h.Origin)
	}
	begin, _ := json.Marshal(map[string]any{"t": "init", "config": conf, "storage": in.Manifest.Storage, "hosts": hosts, "spec": in.Manifest.Spec})
	out, err := r.vm.send(message{json: begin})
	if err != nil {
		return nil, stopped(err)
	}
	x, err := r.vm.eval(string(entry), in.Manifest.EntryPoint)
	if err != nil {
		return nil, stopped(fmt.Errorf("%s stopped with: %w", in.Manifest.EntryPoint, err))
	}
	_, _ = r.vm.call("JS_FreeValue", r.vm.js, x)
	more, err := r.vm.run()
	if err != nil {
		return nil, stopped(err)
	}
	r.vm.limit = time.Time{}
	for _, m := range append(out, more...) {
		r.handle(ctx, m)
	}
	return r, nil
}

// loop gives the plugin its messages, one at a time, until ctx ends.
func (r *runner) loop(ctx context.Context) {
	defer r.vm.close()
	tidy := time.NewTicker(200 * time.Millisecond)
	defer tidy.Stop()
	for {
		r.qmu.Lock()
		var next []message
		next, r.queue = r.queue, nil
		r.qmu.Unlock()
		for i, m := range next {
			next[i] = message{}
			if m.run != nil {
				m.run()
				continue
			}
			out, err := r.vm.send(m)
			if err != nil {
				r.end(err)
				return
			}
			for i, o := range out {
				out[i] = message{}
				r.handle(ctx, o)
			}
			r.vm.tidy()
		}
		if len(next) > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			r.end(errVM)
			return
		case <-r.wake:
		case <-tidy.C:
			r.vm.tidy() // answers from the network pile up meanwhile
		}
	}
}

// end is the plugin's code ending for good: every call waiting is told.
func (r *runner) end(err error) {
	r.amu.Lock()
	r.failed = err
	waiting := r.answers
	r.answers = map[int64]func(answer){}
	r.amu.Unlock()
	for _, f := range waiting {
		f(answer{err: err})
	}
	r.web.stop()
}

// ask sends the plugin one MCP message; f gets its answer, once.
func (r *runner) ask(id int64, m json.RawMessage, f func(answer)) {
	r.amu.Lock()
	err := r.failed
	if err == nil {
		r.answers[id] = f
	}
	r.amu.Unlock()
	if err != nil {
		f(answer{err: err})
		return
	}
	r.tell(message{json: rpcMessage(id, m)})
}

// rpcMessage wraps one MCP message for the plugin without reading it again:
// it can be a hundred megabytes.
func rpcMessage(id int64, m json.RawMessage) []byte {
	head := fmt.Sprintf(`{"t":"rpc","id":%d,"m":`, id)
	b := make([]byte, 0, len(head)+len(m)+1)
	b = append(append(b, head...), m...)
	return append(b, '}')
}

func (r *runner) answered(id int64, a answer) {
	r.amu.Lock()
	f := r.answers[id]
	delete(r.answers, id)
	r.amu.Unlock()
	if f != nil {
		f(a)
	}
}

// handle does what the plugin asked, in the loop's goroutine: anything that
// takes time goes to one of its own.
func (r *runner) handle(ctx context.Context, m message) {
	var h struct {
		T  string `json:"t"`
		ID int64  `json:"id"`
	}
	if json.Unmarshal(m.json, &h) != nil {
		return
	}
	if (h.T == "storage" || h.T == "crypto") && !r.vm.spare(false) {
		// Asked for faster than the code reads the answers.
		r.done(h.ID, nil, nil, plain("the plugin has too many answers waiting"))
		return
	}
	switch h.T {
	case "serving":
		select {
		case <-r.serving:
		default:
			close(r.serving)
		}
	case "answer":
		a, _ := decodeInto[struct {
			M      json.RawMessage `json:"m"`
			Failed *string         `json:"failed"`
		}](m.json)
		if a.Failed != nil {
			r.log("error: " + *a.Failed)
			r.answered(h.ID, answer{err: errors.New(*a.Failed)})
			return
		}
		r.answered(h.ID, answer{m: a.M})
	case "log":
		l, _ := decodeInto[struct{ Level, Text string }](m.json)
		if l.Level != "log" {
			l.Text = clip(l.Level, 10) + ": " + l.Text
		}
		r.log(l.Text)
	case "notify":
		n, _ := decodeInto[struct {
			M struct {
				Method string `json:"method"`
				Params struct {
					Data  any `json:"data"`
					Token any `json:"progressToken"`
				} `json:"params"`
			} `json:"m"`
		}](m.json)
		if t, ok := n.M.Params.Token.(string); ok && n.M.Method == "notifications/progress" && r.alive[t] != nil {
			r.alive[t]()
		}
		if n.M.Method == "notifications/message" {
			b, _ := json.Marshal(n.M.Params.Data)
			r.log(clip(string(b), 4000))
		}
	case "timer":
		t, _ := decodeInto[struct{ MS float64 }](m.json)
		r.timers.mu.Lock()
		if len(r.timers.m) < maxTimers {
			b, _ := json.Marshal(map[string]any{"t": "timer", "id": h.ID})
			r.timers.m[h.ID] = time.AfterFunc(time.Duration(t.MS*float64(time.Millisecond)), func() {
				r.timers.mu.Lock()
				delete(r.timers.m, h.ID)
				r.timers.mu.Unlock()
				r.tell(message{json: b})
			})
		}
		r.timers.mu.Unlock()
	case "clear":
		r.timers.mu.Lock()
		if t := r.timers.m[h.ID]; t != nil {
			t.Stop()
			delete(r.timers.m, h.ID)
		}
		r.timers.mu.Unlock()
	case "fetch":
		q, err := decodeInto[fetchRequest](m.json)
		if err != nil {
			r.done(h.ID, nil, nil, errors.New("fetch: the request isn't valid"))
			return
		}
		r.web.fetch(ctx, q, m.buf, func(a *fetchAnswer, data []byte, err error) {
			if err != nil {
				err = errors.New(said(err))
			}
			r.done(h.ID, a, data, err)
		})
	case "own":
		// One of its own files, by its path in the repository.
		q, _ := decodeInto[struct{ Path string }](m.json)
		if !slices.Contains(r.Manifest.Files, q.Path) {
			r.done(h.ID, nil, nil, nil)
			return
		}
		b := r.Files[q.Path] // copied only into the sandbox: asking many times costs nothing here
		if b == nil {
			b = []byte{}
		}
		kind := ownTypes[strings.ToLower(path.Ext(q.Path))]
		if kind == "" {
			kind = "application/octet-stream"
		}
		r.done(h.ID, kind, b, nil)
	case "signin":
		q, _ := decodeInto[struct{ Op, Which string }](m.json)
		v, err := r.web.signIns.do(q.Op, q.Which)
		r.done(h.ID, v, nil, err)
	case "wstried":
		q, _ := decodeInto[struct{ URL, Why string }](m.json)
		_ = r.web.refuse(r.web.list.add("websocket", r.web.site(q.URL)), refused(clip(q.Why, 300)))
	case "abort":
		r.web.abort(h.ID)
	case "ws":
		if q, err := decodeInto[socketRequest](m.json); err == nil {
			r.web.connect(ctx, q)
		}
	case "wssend":
		q, _ := decodeInto[struct{ Text bool }](m.json)
		r.web.send(h.ID, q.Text, m.buf)
	case "wsclose":
		q, _ := decodeInto[struct {
			Code   int
			Reason string
		}](m.json)
		r.web.close(h.ID, q.Code, clipBytes(q.Reason, 123))
	case "storage":
		q, _ := decodeInto[struct{ Op, Key, Value string }](m.json)
		if !r.Manifest.Storage {
			r.done(h.ID, nil, nil, plain("storage isn't declared"))
			return
		}
		v, err := r.store.do(q.Op, q.Key, q.Value)
		r.done(h.ID, v, nil, err)
	case "crypto":
		q, err := decodeInto[cryptoRequest](m.json)
		if err != nil {
			r.done(h.ID, nil, nil, errOp)
			return
		}
		v, buf, err := r.keys.do(q, m.buf)
		r.done(h.ID, v, buf, err)
	case "fopen", "fwrite", "fclose", "fabort":
		v, err := r.file(h.T, m)
		r.done(h.ID, v, nil, err)
	}
}

var ownTypes = map[string]string{".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".wasm": "application/wasm",
	".json": "application/json; charset=utf-8", ".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8", ".png": "image/png"}

const fileScheme = "batiyao-file:"

// outKinds are the kinds of file a plugin can hand over.
var outKinds = []string{"image/jpeg", "image/png", "image/webp", "image/gif", "video/mp4", "video/quicktime", "video/webm",
	"audio/mpeg", "audio/mp4", "audio/aac", "audio/wav", "audio/ogg", "application/pdf", "text/plain"}

// sniff is what a file is by its first bytes: what it doesn't know is
// text/plain. The same rules as on phones.
func sniff(b []byte) string {
	switch {
	case at(b, 0, "\xff\xd8"):
		return "image/jpeg"
	case at(b, 0, "\x89PNG"):
		return "image/png"
	case at(b, 0, "GIF8"):
		return "image/gif"
	case at(b, 0, "RIFF") && at(b, 8, "WEBP"):
		return "image/webp"
	case at(b, 0, "RIFF") && at(b, 8, "WAVE"):
		return "audio/wav"
	case at(b, 4, "ftypM4A"):
		return "audio/mp4"
	case at(b, 4, "ftypqt"):
		return "video/quicktime"
	case at(b, 4, "ftyp"):
		return "video/mp4"
	case at(b, 0, "\x1a\x45\xdf\xa3"):
		return "video/webm"
	case at(b, 0, "ID3"), len(b) > 1 && b[0] == 0xff && b[1]&0xe0 == 0xe0:
		if b[1]&6 == 0 {
			return "audio/aac"
		}
		return "audio/mpeg"
	case at(b, 0, "OggS"):
		return "audio/ogg"
	case at(b, 0, "%PDF"):
		return "application/pdf"
	}
	return "text/plain"
}

// sameFamily takes any video for a video and any sound for a sound; the
// rest must match.
func sameFamily(a, b string) bool {
	x, _, _ := strings.Cut(a, "/")
	y, _, _ := strings.Cut(b, "/")
	return a == b || x == y && (x == "video" || x == "audio")
}

func at(b []byte, i int, s string) bool { return len(b) >= i+len(s) && string(b[i:i+len(s)]) == s }

// file is batiyao.plugin.files: what a tool makes, handed over in pieces
// and named in its answer.
func (r *runner) file(op string, m message) (any, error) {
	q, _ := decodeInto[struct {
		F        int64
		MimeType string
		Name     *string
	}](m.json)
	if op == "fopen" {
		switch {
		case !slices.Contains(outKinds, q.MimeType):
			return nil, fmt.Errorf("files: \"%s\" isn't a kind the app takes", clip(q.MimeType, 60))
		case len(r.calls) == 0:
			return nil, errors.New("files: only while answering a tools/call")
		case len(r.files) >= limits().OutCount:
			return nil, errors.New("files: too many in one call")
		}
		f := &outFile{mime: q.MimeType, name: "(no name)"}
		if q.Name != nil {
			f.name = clip(*q.Name, 200)
		}
		for c := range r.calls {
			f.calls = append(f.calls, c)
		}
		r.lastID++
		r.files[r.lastID] = f
		return r.lastID, nil
	}
	f := r.files[q.F]
	if f == nil || f.done {
		return nil, errors.New("files: already closed")
	}
	// refuse is for a file already begun, which goes.
	refuse := func(why string) error {
		delete(r.files, q.F)
		_ = r.web.refuse(r.web.list.add("file", r.web.hide(f.name)), refused(why))
		return errors.New("files: " + why)
	}
	switch op {
	case "fwrite":
		all := 0
		for _, o := range r.files {
			all += len(o.data)
		}
		if l := limits(); len(f.data)+len(m.buf) > l.OutFile || all+len(m.buf) > l.OutFiles {
			return nil, refuse("over the size limit")
		}
		f.data = append(f.data, m.buf...)
	case "fclose":
		if real := sniff(f.data); !sameFamily(real, f.mime) {
			return nil, refuse(fmt.Sprintf("the bytes are %s, not %s", real, f.mime))
		}
		f.done = true
		f.entry = r.web.list.add("file", r.web.hide(f.name))
		r.web.list.note(f.entry, f.mime)
		r.web.list.moved(f.entry, 0, len(f.data))
		return fmt.Sprintf("%s%d", fileScheme, q.F), nil
	case "fabort":
		delete(r.files, q.F)
	}
	return nil, nil
}

// --- MCP ---------------------------------------------------------------------

func fail(code, text string) map[string]any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": text}},
		"structuredContent": map[string]any{"code": code, "message": text}}
}

type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Serve runs the plugin as a stdio MCP server until in ends.
func Serve(ctx context.Context, p Running, in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	// Read from the start, so the plugin ends when the engine goes, even
	// while its code is still starting.
	lines := readLines(ctx, in, stop)
	r, err := start(ctx, p)
	if err != nil {
		// Said in the answer to initialize, so the person adding it reads it.
		return serveFailure(err, lines, out)
	}
	ended := make(chan struct{})
	go func() { r.loop(ctx); close(ended) }()

	var mu sync.Mutex
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	write := func(id json.RawMessage, result any, err error) {
		mu.Lock()
		defer mu.Unlock()
		m := map[string]any{"jsonrpc": "2.0", "id": id}
		if err != nil {
			m["error"] = map[string]any{"code": -32603, "message": r.web.hide(err.Error())}
		} else {
			m["result"] = result
		}
		_ = enc.Encode(m)
	}

	served := make(chan error, 1)
	go func() {
		select {
		case <-r.serving:
			served <- nil
		case <-ended:
			served <- errVM
		case <-time.After(startLimit):
			served <- errors.New("the plugin never called batiyao.plugin.serve")
		}
	}()
	if err := <-served; err != nil {
		return serveFailure(err, lines, out)
	}

	next := int64(0)
	for raw := range lines {
		var q rpc
		if json.Unmarshal(raw, &q) != nil {
			continue
		}
		if q.ID == nil {
			r.tell(message{json: rpcMessage(0, raw)})
			continue
		}
		next++
		id, mine := q.ID, next
		switch q.Method {
		case "ping":
			write(id, map[string]any{}, nil)
		case "initialize":
			// It meets Batiyao, as on a phone.
			hello, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": mine, "method": "initialize", "params": map[string]any{
				"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "Batiyao", "version": "2"}}})
			r.ask(mine, hello, func(a answer) {
				res, err := resultOf(a)
				write(id, res, err)
			})
		case "tools/list":
			r.list(&next, func(tools []json.RawMessage, err error) {
				write(id, map[string]any{"tools": tools}, err)
			})
		case "tools/call":
			r.call(mine, raw, q.Params, func(v any) { write(id, v, nil) })
		default:
			mu.Lock()
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "no such method"}})
			mu.Unlock()
		}
	}
	// The engine has gone: whatever the plugin is doing ends with this
	// process.
	r.web.stop()
	stop()
	select {
	case <-ended:
	case <-time.After(time.Second):
	}
	r.web.list.save()
	return nil
}

// readLines gives in's lines, and calls gone at its end.
func readLines(ctx context.Context, in io.Reader, gone func()) <-chan json.RawMessage {
	lines := make(chan json.RawMessage, 64)
	go func() {
		defer close(lines)
		defer gone()
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 1<<20), protocol.MaxTask)
		for sc.Scan() {
			select {
			case lines <- bytes.Clone(sc.Bytes()):
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

// serveFailure answers every request with why the plugin didn't start.
func serveFailure(why error, lines <-chan json.RawMessage, out io.Writer) error {
	enc := json.NewEncoder(out)
	for raw := range lines {
		var q rpc
		if json.Unmarshal(raw, &q) == nil && q.ID != nil {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "error": map[string]any{"code": -32603, "message": why.Error()}})
		}
	}
	return why
}

// resultOf is the result in the plugin's answer to one request.
func resultOf(a answer) (json.RawMessage, error) {
	if a.err != nil {
		return nil, a.err
	}
	m, err := decodeInto[struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}](a.m)
	switch {
	case err != nil || m.Error == nil && len(m.Result) == 0:
		return nil, errors.New("the plugin gave no answer")
	case m.Error != nil:
		return nil, errors.New(clip(m.Error.Message, 2000))
	}
	return m.Result, nil
}

// list asks the plugin for its tools and gives those of the manifest that it
// has: what it says of them itself isn't used. The engine gets the marked
// ones the person agreed to, with their capability's inputs.
func (r *runner) list(next *int64, f func([]json.RawMessage, error)) {
	has := map[string]bool{}
	*next += maxListPages
	base := *next
	var page func(n int64, params map[string]any)
	page = func(n int64, params map[string]any) {
		m, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": base - n, "method": "tools/list", "params": params})
		r.ask(base-n, m, func(a answer) {
			raw, err := resultOf(a)
			if err != nil {
				f(nil, err)
				return
			}
			l, err := decodeInto[struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
				NextCursor string `json:"nextCursor"`
			}](raw)
			if err != nil {
				f(nil, errors.New("the plugin's list of tools isn't valid"))
				return
			}
			for _, t := range l.Tools {
				has[t.Name] = true
			}
			if l.NextCursor != "" && n+1 < maxListPages {
				page(n+1, map[string]any{"cursor": l.NextCursor})
				return
			}
			tools := []json.RawMessage{}
			for i := range r.Manifest.Tools {
				t := &r.Manifest.Tools[i]
				switch {
				case !r.Own && t.kind == nil:
				case !has[t.Name]:
					r.log(t.Name + " isn't offered: the plugin's tools/list doesn't have it now")
				case r.Own:
					tools = append(tools, t.raw)
				case !slices.Contains(r.Agreed, t.Kind):
					r.log(fmt.Sprintf("%s (%s) isn't offered: you haven't agreed to it: update the plugin or add it again to see it", t.Name, t.Kind.Kind))
				default:
					tools = append(tools, t.offer())
				}
			}
			f(tools, nil)
		})
	}
	page(0, map[string]any{})
}

// call runs one tool and gives its MCP result.
func (r *runner) call(id int64, raw, params json.RawMessage, f func(any)) {
	if len(raw) > MaxRequest {
		f(fail("TOO_LARGE", fmt.Sprintf("A plugin takes at most %d MB in one request.", MaxRequest>>20)))
		return
	}
	p, _ := decodeInto[struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}](params)
	t := r.Manifest.Tool(p.Name)
	if t == nil || !r.Own && (t.kind == nil || !slices.Contains(r.Agreed, t.Kind)) {
		f(fail("UNSUPPORTED", "no tool "+clip(p.Name, 128)))
		return
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage("{}")
	}
	to := map[string]any{"name": p.Name, "arguments": p.Arguments}
	if !r.Own {
		args, err := t.arguments(p.Arguments, limits().File)
		var no *refusal
		if errors.As(err, &no) {
			f(fail(no.code, no.text))
			return
		}
		to["arguments"] = args
	}
	token := ""
	if r.Manifest.v("1.1") {
		token = fmt.Sprintf("batiyao-%d", id)
		to["_meta"] = map[string]any{"progressToken": token}
	}
	m, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": to})

	var once sync.Once
	give := func(v any) { once.Do(func() { f(v) }) }
	l, began := limits(), time.Now()
	each, most := time.Duration(l.CallSeconds)*time.Second, time.Duration(l.CallMaxSeconds)*time.Second
	limit := time.AfterFunc(each, func() { give(fail("TIMEOUT", "It took too long.")) })
	r.web.mu.Lock()
	r.web.received = 0
	r.web.mu.Unlock()
	r.tell(message{run: func() {
		r.calls[id] = true
		if token != "" {
			// Progress gives it as long again, up to the most a call may take.
			r.alive[token] = func() { limit.Reset(max(0, min(each, most-time.Since(began)))) }
		}
	}})
	r.ask(id, m, func(a answer) {
		// In the loop's goroutine, like everything that touches files.
		limit.Stop()
		delete(r.alive, token)
		res := r.finish(id, a)
		if out, ok := res.(map[string]any); ok && !r.Own {
			res = t.result(out)
		}
		r.web.list.save() // the engine may end this process once it has the answer
		give(res)
	})
}

// finish turns the plugin's answer to a tools/call into a result, with the
// files it names put in.
func (r *runner) finish(id int64, a answer) any {
	defer func() {
		delete(r.calls, id)
		for n, f := range r.files {
			if !slices.ContainsFunc(f.calls, func(c int64) bool { return r.calls[c] }) {
				if f.done && !f.named {
					r.web.list.note(f.entry, "deleted: not in the answer")
				}
				delete(r.files, n)
			}
		}
	}()
	switch {
	case errors.Is(a.err, errNoMemory):
		return fail("TOO_LARGE", "It needs more memory than a plugin may use.")
	case errors.Is(a.err, errVM):
		return fail("INTERNAL", "The plugin's code stopped.")
	}
	raw, err := resultOf(a)
	if err != nil {
		return fail("INTERNAL", err.Error())
	}
	if most := limits().Answer; len(raw) > most {
		return fail("INTERNAL", fmt.Sprintf("The plugin's answer is over %d MB: it hands over files with batiyao.plugin.files.", most>>20))
	}
	// It goes to whoever asked, who need not be the one whose settings
	// these are. (A short one could be in any file's data by chance.)
	for _, s := range r.web.hidden() {
		if length(s.value) < shortToken {
			continue
		}
		held := s.in(raw)
		for _, f := range r.files {
			held = held || slices.Contains(f.calls, id) && (s.plainly(f.data) || f.mime == "text/plain" && s.in(f.data))
		}
		if held {
			r.log("refused: an answer held " + s.words())
			return fail("INTERNAL", "The plugin's answer held one of its owner's settings, so it wasn't sent.")
		}
	}
	res, err := decodeInto[map[string]json.RawMessage](raw)
	if err != nil {
		return fail("INTERNAL", "the plugin's answer isn't an MCP result")
	}
	all := map[string]any{}
	for k, v := range res {
		all[k] = v
	}
	items, err := decodeInto[[]json.RawMessage](res["content"])
	if err != nil || !bytes.Contains(res["content"], []byte(fileScheme)) {
		return all
	}
	var failed bool
	_ = json.Unmarshal(res["isError"], &failed)
	out := []any{}
	for _, it := range items {
		l, _ := decodeInto[struct {
			Type string          `json:"type"`
			URI  string          `json:"uri"`
			Meta json.RawMessage `json:"_meta"`
		}](it)
		if l.Type != "resource_link" || !strings.HasPrefix(l.URI, fileScheme) {
			out = append(out, it)
			continue
		}
		var n int64
		_, _ = fmt.Sscan(strings.TrimPrefix(l.URI, fileScheme), &n)
		f := r.files[n]
		if failed {
			continue // an error comes without files
		}
		if f == nil || !f.done || !slices.Contains(f.calls, id) {
			r.log("It named " + clip(l.URI, 60) + ", which this call didn't hand over.")
			continue
		}
		f.named = true
		data := base64.StdEncoding.EncodeToString(f.data)
		item := map[string]any{"type": "resource", "resource": map[string]any{"uri": l.URI, "mimeType": f.mime, "blob": data}}
		if kind, _, _ := strings.Cut(f.mime, "/"); kind == "image" || kind == "audio" {
			item = map[string]any{"type": kind, "mimeType": f.mime, "data": data}
		} else if f.mime == "text/plain" {
			item = map[string]any{"type": "text", "text": strings.ToValidUTF8(string(f.data), "\uFFFD")}
		}
		if len(l.Meta) > 0 {
			item["_meta"] = l.Meta
		}
		out = append(out, item)
	}
	all["content"] = out
	return all
}

// Command runs a kept plugin as the engine starts it: `adapter plugin
// <home> <name> <version>`, with `own` after that for the person's own use
// of its tools.
func Command(ctx context.Context, args []string, in io.Reader, out, logs io.Writer) error {
	if len(args) != 3 && !(len(args) == 4 && args[3] == "own") {
		return errors.New("adapter plugin takes a home, a name and a version")
	}
	// The plugin's code can keep its thread for good (a loop inside QuickJS
	// asks nobody whether to go on), and Go can't collect garbage while it
	// does: every goroutine would wait for it. So this process collects only
	// between steps of the code (vm.tidy), and the one that notices that the
	// engine has gone can always end it.
	ctx, gone := context.WithCancel(ctx)
	defer gone()
	defer context.AfterFunc(ctx, func() {
		time.Sleep(exitGrace)
		os.Exit(1)
	})()
	UseLimits(args[0])
	p, err := Ready(args[0], args[1], args[2])
	if err != nil {
		return serveFailure(err, readLines(ctx, in, func() {}), out)
	}
	p.Log, p.Cache, p.alone, p.Own = logs, CacheFolder(args[0]), true, len(args) == 4
	p.Compiled = filepath.Join(Folder(args[0], args[1]), args[2], "compiled")
	return Serve(ctx, p, &untilEnd{in, gone}, out)
}

// untilEnd calls gone once there is nothing more to read.
type untilEnd struct {
	io.Reader
	gone func()
}

func (u *untilEnd) Read(b []byte) (int, error) {
	n, err := u.Reader.Read(b)
	if err != nil {
		u.gone()
	}
	return n, err
}
