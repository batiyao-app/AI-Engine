// Package engine is the Batiyao AI Engine: a small local tool that gives a
// supplier's machine its Batiyao identity (post-quantum keys, approved by
// its owner), enrols the supplier's own MCP tools after checking them
// against Batiyao's published spec, and keeps one outbound connection over
// which Batiyao's calls reach those tools unchanged. Batiyao's server does
// the rest: choosing, checking, delivering and deleting.
package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
	"github.com/gorilla/websocket"
)

// Version is set at build time.
var Version = "0.1.0-dev"

// Config is the host's engine config (config.json in the engine's home).
type Config struct {
	Server string `json:"server"` // https://api.batiyao.com
	// Servers are the supplier's MCP servers; Tools the tools enrolled from
	// them (by `batiyao-engine add`).
	Servers []MCPServer    `json:"servers,omitempty"`
	Tools   []EnrolledTool `json:"tools,omitempty"`
	// MaxConcurrent is how many requests this instance runs at once. It is
	// never above protocol.MaxConcurrent of this machine: consumer hardware
	// takes 1.
	MaxConcurrent int `json:"max_concurrent,omitempty"`
	// MaxCallBytes is the largest call this engine takes, set by its owner
	// (run --max-call). 0: an eighth of the machine's memory (MaxCall).
	MaxCallBytes int64 `json:"max_call_bytes,omitempty"`
	// NoAutoUpdate: the owner pinned this engine (update --auto off), so
	// it doesn't install new releases by itself (AutoUpdate).
	NoAutoUpdate bool `json:"no_auto_update,omitempty"`
}

// EnrolledTool is one of the supplier's MCP tools that passed the checks.
type EnrolledTool struct {
	Server      string          `json:"server"` // MCPServer.Name
	Name        string          `json:"name"`   // the MCP tool's name
	Kind        string          `json:"kind"`
	Model       string          `json:"model"`
	InputSchema json.RawMessage `json:"input_schema"`
	Languages   []string        `json:"languages,omitempty"`
	// Host is where the work runs (_meta batiyao/host): "" for this machine,
	// "remote" or "external:<provider>". See protocol.ParseHost.
	Host string `json:"host,omitempty"`
	// Template is a template tool's card (_meta batiyao/template).
	Template json.RawMessage `json:"template,omitempty"`
	// Time and LongestS are its _meta batiyao/time and batiyao/longest_s, as
	// written (Tool Spec 1.19): Batiyao says when one can't be read.
	Time     json.RawMessage `json:"time,omitempty"`
	LongestS json.RawMessage `json:"longest_s,omitempty"`
	// Context is its _meta batiyao/context, as written (Tool Spec 1.23); none
	// when add found that the model reads less than it says.
	Context json.RawMessage `json:"context,omitempty"`
}

// ID is how Batiyao names the tool in a task.
func (t EnrolledTool) ID() string { return t.Server + "/" + t.Name }

// Engine is one instance.
type Engine struct {
	home     string
	cfg      Config
	spec     *spec.Spec
	signer   protocol.Signer
	tools    []protocol.Tool
	byID     map[string]EnrolledTool
	clients  map[string]*mcpClient   // local-only stdio servers, by name, started on first use
	starting map[string]*clientStart // a server being started, so it is started once
	closed   bool                    // closeClients ran: no server starts any more
	// A server's start runs on startCtx, not on the ctx of whoever asked
	// first: one request giving up doesn't fail the others waiting, nor
	// throw away a server nearly loaded. closeClients ends it.
	startCtx  context.Context
	startStop context.CancelFunc
	dropConn  func()                     // ends the current connection to Batiyao
	sendFrame func(protocol.Frame) error // sends on the current connection; nil between connections
	notesMu   sync.Mutex                 // the kept list of Batiyao's notes (notes.json)
	// drainConn drains and ends the current connection for a hold (Hold;
	// the holds themselves are the process's, machineHolds).
	holdMu    sync.Mutex
	drainConn func(context.Context)
	http      *http.Client
	mu        sync.Mutex
	inflight  map[string]context.CancelFunc
	sentAt    map[string]time.Time      // when each task's result went out, until its ack
	answers   map[string]protocol.Frame // each finished task's result (until its ack) or failure (until it is sent)
	breakEnds *time.Timer               // since the connection broke with tasks unfinished: forgets them
	workEnds  time.Time                 // when the last of the calls so far reaches its limit
	slots     chan struct{}             // one per request it may run at once
	state     atomic.Value              // State: what the running engine is doing now
	welcomed  atomic.Uint64             // the offer generation of the last hello Batiyao welcomed
	// OnLock, if set, runs once Run holds the machine's run lock: this is
	// the engine that serves (the control API starts here).
	OnLock func(*Engine)
}

// State is what a running engine is doing, for the control API's status.
type State string

const (
	StateStopped         State = "stopped"
	StateWaitingIdentity State = "waiting_for_identity"
	StateWaitingTools    State = "waiting_for_tools"
	StateConnecting      State = "connecting"
	StateConnected       State = "connected"
)

// State is what this engine is doing now.
func (e *Engine) State() State {
	if s, ok := e.state.Load().(State); ok {
		return s
	}
	return StateStopped
}

// InFlight is how many of Batiyao's calls it is running now.
func (e *Engine) InFlight() int {
	if e.slots == nil {
		return 0
	}
	return len(e.slots)
}

// Home is where the engine keeps its config, keys and certificate.
func Home() string {
	if h := os.Getenv("BATIYAO_ENGINE_HOME"); h != "" {
		return h
	}
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "batiyao-engine")
}

// Open loads the config (an empty one on first use) and the keys.
func Open(home string) (*Engine, error) {
	loadEnv(filepath.Join(home, "env"))
	var cfg Config
	raw, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err == nil {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, fmt.Errorf("config.json: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if cfg.Server == "" {
		cfg.Server = "https://api.batiyao.com"
	}
	if !strings.HasPrefix(cfg.Server, "https://") {
		return nil, errors.New("server must be an https address")
	}
	sp, err := spec.Load()
	if err != nil {
		return nil, err
	}
	e := &Engine{home: home, cfg: cfg, spec: sp, byID: map[string]EnrolledTool{}, clients: map[string]*mcpClient{}, starting: map[string]*clientStart{}, inflight: map[string]context.CancelFunc{}, sentAt: map[string]time.Time{}, answers: map[string]protocol.Frame{}}
	e.startCtx, e.startStop = context.WithCancel(context.Background())
	if e.signer, err = loadSigner(home); err != nil {
		return nil, err
	}
	for _, t := range cfg.Tools {
		e.byID[t.ID()] = t
		e.tools = append(e.tools, protocol.Tool{Kind: t.Kind, Model: t.Model, Name: t.ID(), InputSchema: t.InputSchema, Languages: t.Languages, Host: t.Host, Template: t.Template, Time: t.Time, LongestS: t.LongestS, Context: t.Context})
	}
	e.slots = make(chan struct{}, e.Capacity())
	host := strings.TrimPrefix(strings.Split(strings.TrimPrefix(cfg.Server, "https://"), "/")[0], "")
	e.http = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: protocol.ClientTLS(strings.Split(host, ":")[0])}}
	return e, nil
}

// loadSigner keeps the instance's keys in its home. This first release keeps
// them in software (marked "software": never Secure, and enrolment says so);
// the TPM and Secure Enclave key stores replace this per platform.
func loadSigner(home string) (protocol.Signer, error) {
	ecPath, mlPath := filepath.Join(home, "key-ecdsa.der"), filepath.Join(home, "key-mldsa65.bin")
	ec, err1 := os.ReadFile(ecPath)
	ml, err2 := os.ReadFile(mlPath)
	if err1 == nil && err2 == nil {
		return protocol.LoadSoftwareSigner(ec, ml)
	}
	s, err := protocol.NewSoftwareSigner()
	if err != nil {
		return nil, err
	}
	ec, ml, err = s.Marshal()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(ecPath, ec, 0o600); err != nil {
		return nil, err
	}
	return s, os.WriteFile(mlPath, ml, 0o600)
}

// ReleaseHash is the sha256 of the running executable.
func ReleaseHash() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	_, _ = io.Copy(h, f)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// DetectHardware reads what it can about the machine. NVIDIA GPUs through
// nvidia-smi; the rest by platform.
func DetectHardware() protocol.Hardware {
	hw := protocol.Hardware{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if out, err := exec.Command("nvidia-smi", "--query-gpu=name,memory.total,uuid", "--format=csv,noheader,nounits").Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			f := strings.Split(line, ", ")
			if len(f) == 3 {
				mb, _ := strconv.ParseInt(strings.TrimSpace(f[1]), 10, 64)
				hw.GPUs = append(hw.GPUs, protocol.GPU{Vendor: "nvidia", Model: f[0], MemoryMB: mb, UUID: f[2]})
			}
		}
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		if out, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output(); err == nil {
			hw.GPUs = append(hw.GPUs, protocol.GPU{Vendor: "apple", Model: strings.TrimSpace(string(out))})
		}
	}
	return hw
}

func (e *Engine) post(path string, in, out any) error {
	body, _ := json.Marshal(in)
	resp, err := e.http.Post(strings.TrimSuffix(e.cfg.Server, "/")+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s answered %d: %s", path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, out)
}

// Enrol asks Batiyao for a name, shows where the host approves it, and waits.
func (e *Engine) Enrol(ctx context.Context, show func(protocol.EnrolStartReply)) (*protocol.SignedCertificate, error) {
	var start protocol.EnrolStartReply
	if err := e.post("/api/v1/engine/enrol", protocol.EnrolStart{
		EngineVersion: Version, ReleaseHash: ReleaseHash(), KeyStore: e.signer.KeyStore(),
		PublicKey: e.signer.PublicKey(), Hardware: DetectHardware(), Tools: e.tools,
	}, &start); err != nil {
		return nil, err
	}
	show(start)
	interval := time.Duration(start.Interval) * time.Second
	if interval < 2*time.Second {
		interval = 5 * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		ts := time.Now().Unix()
		sig, err := e.signer.Sign(protocol.PurposeEnrol, protocol.PollMessage(start.EnrolID, ts))
		if err != nil {
			return nil, err
		}
		var r protocol.EnrolPollReply
		if err := e.post("/api/v1/engine/enrol/poll", protocol.EnrolPoll{EnrolID: start.EnrolID, Timestamp: ts, Signature: sig}, &r); err != nil {
			return nil, err
		}
		switch r.Status {
		case "pending":
			continue
		case "approved":
			if r.Certificate == nil || r.CA == nil {
				return nil, errors.New("approved without a certificate")
			}
			if err := protocol.VerifyCertificate(*r.CA, *r.Certificate); err != nil {
				return nil, fmt.Errorf("Batiyao's certificate does not verify: %w", err)
			}
			if !bytes.Equal(r.Certificate.Certificate.PublicKey.MLDSA, e.signer.PublicKey().MLDSA) {
				return nil, errors.New("the certificate is for other keys")
			}
			b, _ := json.MarshalIndent(r, "", "  ")
			if err := os.WriteFile(filepath.Join(e.home, "certificate.json"), b, 0o600); err != nil {
				return nil, err
			}
			return r.Certificate, nil
		default:
			return nil, fmt.Errorf("enrolment %s", r.Status)
		}
	}
}

// loadEnv sets NAME=value lines from the env file beside config.json (API
// keys for the AI servers), leaving anything already set alone.
func loadEnv(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, strings.Trim(strings.TrimSpace(v), `"'`))
		}
	}
}

// Enrolled is this instance's name, if it has one already.
func (e *Engine) Enrolled() (string, bool) {
	r, err := e.certificate()
	if err != nil {
		return "", false
	}
	return r.Certificate.Certificate.Name, true
}

func (e *Engine) certificate() (*protocol.EnrolPollReply, error) {
	raw, err := os.ReadFile(filepath.Join(e.home, "certificate.json"))
	if err != nil {
		return nil, errors.New("not enrolled yet: run `batiyao-engine enrol`")
	}
	var r protocol.EnrolPollReply
	if err := json.Unmarshal(raw, &r); err != nil || r.Certificate == nil {
		return nil, errors.New("certificate.json is damaged: enrol again")
	}
	return &r, nil
}

// Run keeps the instance connected, reconnecting after a drop, until ctx
// ends. When its tools or program change it finishes what it has and
// returns a *Reload.
func (e *Engine) Run(parent context.Context) error {
	release, err := e.lockRun()
	if err != nil {
		return err
	}
	defer release()
	if e.OnLock != nil {
		e.OnLock(e) // this is the machine's one running engine
	}
	// The servers this engine started end with it: the next engine (after
	// a reopen) starts its own, and a program that replaces itself
	// (restartProgram) can't reap what the old one started.
	e.mu.Lock()
	if e.closed || e.startCtx == nil {
		e.closed = false
		e.startCtx, e.startStop = context.WithCancel(context.Background())
	}
	e.mu.Unlock()
	defer e.closeClients()
	ctx, stop := context.WithCancel(parent)
	defer stop()
	why := make(chan *Reload, 1)
	held, _ := offerChange()
	go e.watch(ctx, stop, why, held)
	err = e.run(ctx)
	if parent.Err() == nil {
		select {
		case r := <-why:
			log.Printf("updating: %s", r.Error())
			return r
		default:
		}
	}
	return err
}

func (e *Engine) run(ctx context.Context) error {
	// Before an identity or any tools there is nothing to serve: wait. The
	// watch restarts the engine once enrol or add writes them.
	defer e.state.Store(StateStopped)
	cert, err := e.certificate()
	if err != nil {
		e.state.Store(StateWaitingIdentity)
		log.Printf("waiting: %v", err)
		<-ctx.Done()
		return nil
	}
	if len(e.tools) == 0 {
		e.state.Store(StateWaitingTools)
		log.Printf("waiting: no tools enrolled yet: add one with `batiyao-engine add chatgpt --account codex --device-code`, `batiyao-engine add <url>` or `batiyao-engine add -- <command>`")
		<-ctx.Done()
		return nil
	}
	defer keepAwake()()
	// Tasks run on work, not on one connection: they go on through a short
	// break (Tool Spec 1.19). It ends with this run.
	work, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	defer e.forgetTasks()
	backoff := time.Second
	for ctx.Err() == nil {
		e.waitUnheld(ctx)
		if ctx.Err() != nil {
			return nil
		}
		start := time.Now()
		e.state.Store(StateConnecting)
		err := e.session(ctx, work, cert)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errPaused) || held() != nil {
			backoff = time.Second
			continue // waits for the hold to end, then reconnects at once
		}
		log.Printf("connection ended: %v", err)
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		wait := backoff
		var rf *Refused
		if errors.As(err, &rf) && rf.Code == CodeUnsignedBuild {
			wait = UnsignedRetry // until `update` replaces the program (the watch restarts it at once)
		} else if e.unfinished() > 0 {
			wait = soonAgain(wait, time.Since(start))
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		if backoff < time.Minute {
			backoff *= 2
		}
	}
	return nil
}

// session is one connection to Batiyao, until it ends. ctx ends it with a
// drain; the tasks it brings run on work.
func (e *Engine) session(ctx, work context.Context, cert *protocol.EnrolPollReply) error {
	u, _ := url.Parse(e.cfg.Server)
	u.Scheme = "wss"
	u.Path = "/api/v1/engine/connect"
	tlsCfg := protocol.ClientTLS(u.Hostname())
	tlsCfg.RootCAs = batiyaoRoots
	d := websocket.Dialer{TLSClientConfig: tlsCfg, HandshakeTimeout: 20 * time.Second}
	conn, _, err := d.DialContext(ctx, u.String(), nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	e.mu.Lock()
	e.dropConn = func() { _ = conn.Close() }
	e.mu.Unlock()
	paused := make(chan struct{})
	maxCall, _ := e.MaxCall()
	conn.SetReadLimit(maxCall) // a task carries the person's files inline; Batiyao sends nothing larger
	var wmu sync.Mutex
	send := func(f protocol.Frame) error {
		wmu.Lock()
		defer wmu.Unlock()
		return writeFrame(conn, f)
	}
	var ch protocol.Frame
	if err := readFrame(conn, &ch); err != nil || ch.Type != protocol.FrameChallenge || ch.Nonce == "" {
		return fmt.Errorf("no challenge: %v", err)
	}
	sig, err := e.signer.Sign(protocol.PurposeHello, []byte(ch.Nonce))
	if err != nil {
		return err
	}
	gen := OfferGen() // before the tools are read: a later change reconnects
	if err := send(protocol.Frame{Type: protocol.FrameHello, Certificate: cert.Certificate, Signature: &sig, Tools: e.offered(), Time: time.Now().Unix(), Spec: spec.Version, Capacity: cap(e.slots), Protocol: "mcp", ReleaseHash: ReleaseHash(), MaxCallBytes: maxCall, Notes: json.RawMessage("1"), Running: e.running(), KeepsS: int(BreakWait.Seconds())}); err != nil {
		return err
	}
	var welcome protocol.Frame
	if err := readFrame(conn, &welcome); err != nil {
		return fmt.Errorf("not welcomed: %v", err)
	}
	if welcome.Type != protocol.FrameWelcome {
		return refusal(welcome)
	}
	log.Printf("connected to Batiyao as %s", welcome.Name)
	drained := false // a stop or a hold ended this connection, not a break
	resend := e.connected(send)
	defer func() { e.disconnected(drained) }()
	go func() { // a large result takes a while, and pings need their answers
		for _, f := range resend {
			log.Printf("task %s: sending its answer again after a break in the connection", f.TaskID)
			e.sendAnswer(f, send)
		}
	}()
	e.welcomed.Store(gen)
	e.state.Store(StateConnected)
	defer e.state.Store(StateConnecting)
	// A hold drains like a stop, but only this connection: Batiyao sends
	// nothing new, the running requests finish, then it closes.
	var pauseOnce sync.Once
	pause := func(hctx context.Context) {
		pauseOnce.Do(func() {
			_ = send(protocol.Frame{Type: protocol.FrameDrain, Time: time.Now().Unix()})
			e.drainWait(hctx)
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "paused for a self-test"), time.Now().Add(5*time.Second))
			close(paused)
			_ = conn.Close()
		})
	}
	e.holdMu.Lock()
	e.drainConn = pause
	e.holdMu.Unlock()
	alreadyHeld := held() != nil
	defer func() {
		e.holdMu.Lock()
		e.drainConn = nil
		e.holdMu.Unlock()
	}()
	if alreadyHeld {
		go pause(ctx) // held while this connection was being made
	}
	// Tasks don't stop with the process's stop signal: on it the instance
	// tells Batiyao it is draining, finishes what it has (up to drainLimit),
	// and only then closes. Batiyao sends a draining instance nothing new
	// and doesn't count the close as a failure.
	sctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-sctx.Done():
		case <-ctx.Done():
			_ = send(protocol.Frame{Type: protocol.FrameDrain, Time: time.Now().Unix()})
			if n := e.unfinished(); n > 0 {
				log.Printf("stopping: finishing %d request(s) first (up to %s)", n, time.Until(e.drainLimit()).Round(time.Minute))
			}
			if !e.finishWork(sctx.Done()) {
				return
			}
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "stopping"), time.Now().Add(5*time.Second))
			cancel()
		}
		_ = conn.Close()
	}()
	// What this loop answers itself goes out beside it: a long answer being
	// sent (minutes, on a slow line) mustn't keep the engine from receiving.
	var pings atomic.Int64 // read and not answered yet
	for {
		var f protocol.Frame
		if err := readFrame(conn, &f); err != nil {
			select {
			case <-paused:
				drained = true
				return errPaused
			default:
			}
			drained = ctx.Err() != nil
			return err
		}
		switch f.Type {
		case protocol.FramePing:
			// Each gets its own pong, however late: by counting them Batiyao
			// knows which requests have been read.
			if pings.Add(1) == 1 {
				go func() {
					for send(protocol.Frame{Type: protocol.FramePong, Time: time.Now().Unix()}) == nil && pings.Add(-1) > 0 {
					}
				}()
			}
			e.unfinished() // forgets a result whose ack was lost, its content too
		case protocol.FrameTask:
			if tctx, done, isNew := e.take(work, f.TaskID); isNew {
				go e.task(tctx, done, f)
			} else {
				log.Printf("task %s came again: it is here already, and runs once", f.TaskID)
			}
		case protocol.FrameFile:
			go e.file(sctx, f, send)
		case protocol.FrameAck:
			e.mu.Lock()
			at, sent := e.sentAt[f.TaskID]
			e.mu.Unlock()
			switch {
			case f.Rejected != "":
				log.Printf("task %s: Batiyao rejected its result (%s); see batiyao-engine notes", f.TaskID, f.Rejected)
			case sent:
				log.Printf("task %s: delivered (Batiyao acknowledged it %.1f s after it was sent)", f.TaskID, time.Since(at).Seconds())
			}
			e.purge(f.TaskID, func(p protocol.Frame) error { go send(p); return nil })
		case protocol.FrameNotes:
			e.receiveNotes(f.Notes)
		case protocol.FrameCancel:
			// The person cancelled it, or Batiyao didn't take it back after
			// a break: stop the call, or drop the answer it already has
			// (Batiyao has ended the task and ignores one that still comes).
			e.mu.Lock()
			_, done := e.answers[f.TaskID]
			if cancel, ok := e.inflight[f.TaskID]; ok && !done {
				cancel()
			}
			e.mu.Unlock()
			if done {
				e.purge(f.TaskID, nil)
			}
		}
	}
}

// Capacity is how many requests this instance runs at once: its config,
// at least 1, never above what its hardware allows.
func (e *Engine) Capacity() int {
	n := e.cfg.MaxConcurrent
	if n < 1 {
		n = 1
	}
	if most := protocol.MaxConcurrent(DetectHardware()); n > most {
		n = most
	}
	// Batiyao can't see a remote server's or a provider's hardware: a
	// machine with any such tool takes one request at a time.
	for _, t := range e.cfg.Tools {
		if t.Host != "" && t.Host != "local" {
			return 1
		}
	}
	return n
}

// offered is what this instance offers Batiyao now: its enrolled tools,
// less those of a built-in adapter whose sign-in expired, of a server
// paused by hand, and of a while_held server no app holds open (whose
// tools go with their cards as read when the app opened them).
func (e *Engine) offered() []protocol.Tool {
	var out []protocol.Tool
	for _, t := range e.tools {
		et, ok := e.byID[t.Name]
		if ok && e.withdrawn(et.Server) {
			continue
		}
		if srv, found := e.server(et.Server); ok && found {
			if srv.Paused {
				continue
			}
			if srv.WhileHeld {
				cards, held := offeredNow(srv.Name)
				card, has := cards[et.Name]
				if !held || !has {
					continue
				}
				if len(card) > 0 {
					t.Template = card
				}
			}
		}
		out = append(out, t)
	}
	return out
}

// reconnect ends the connection so the engine says hello again.
func (e *Engine) reconnect() {
	e.mu.Lock()
	drop := e.dropConn
	e.mu.Unlock()
	if drop != nil {
		log.Printf("a ChatGPT sign-in expired: its tools leave rotation until you run batiyao-engine add chatgpt again")
		drop()
	}
}

// batiyaoRoots are the CAs trusted for Batiyao's address: nil, the
// system's (tests trust a local fake of Batiyao).
var batiyaoRoots *x509.CertPool

// DrainFor is how long a stopping instance keeps working on what it has.
// A video can take several minutes; the service managers' stop timeouts in
// the installers are set just above it. A job with a later limit (Tool Spec
// 1.19) is waited for until then (drainLimit): an update or a change of
// tools restarts the engine itself, so nothing cuts that short.
const DrainFor = 20 * time.Minute

// drainLimit is until when a stop or a hold beginning now waits for the
// running calls.
func (e *Engine) drainLimit() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	end := time.Now().Add(DrainFor)
	if len(e.slots) > 0 && e.workEnds.After(end) {
		end = e.workEnds
	}
	return end
}

// inFlight is how many calls are running now, their answers not yet sent.
func (e *Engine) inFlight() int { return len(e.slots) }

// unfinished is how many tasks this connection still has: running, or
// their result sent and not yet acknowledged by Batiyao. A result that was
// never acknowledged is forgotten here after its ackWait: its ack was lost,
// and waiting for it would hold up every later stop or update.
func (e *Engine) unfinished() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, at := range e.sentAt {
		if time.Since(at) > ackWait(e.answers[id]) {
			log.Printf("task %s: Batiyao never acknowledged its result; forgotten", id)
			if cancel, ok := e.inflight[id]; ok {
				cancel()
				delete(e.inflight, id)
			}
			delete(e.sentAt, id)
			delete(e.answers, id)
		}
	}
	return len(e.inflight)
}

// AckWait is how long a result that has gone out waits for its ack before
// it is forgotten (ackWait adds the time a long one may need to go out). A
// stopping engine waits for it too.
var AckWait = time.Minute

// finishWork waits for the running calls to end, their answers to go out,
// and Batiyao to acknowledge them (up to drainLimit; unfinished forgets one
// whose ack never comes): closing the connection while a result is still
// arriving loses it, and Batiyao fails the task (DH0K23YKPM, 2026-12-24: a
// finished 10 s video was lost to a self-update's restart). It returns
// false if done closed first.
func (e *Engine) finishWork(done <-chan struct{}) bool {
	for deadline := e.drainLimit(); time.Now().Before(deadline); {
		if e.inFlight() == 0 && e.unfinished() == 0 {
			return true
		}
		select {
		case <-done:
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return true
}

// BreakWait is how long tasks go on, and their answers are kept, after the
// connection breaks (Tool Spec 1.19; §151.35). The hello says it (keeps_s).
// Batiyao may wait for a task less long: then it cancels it on the engine's
// return. It was 2 minutes until a line that was dead for longer cost a
// video that had taken 8 (DH0K23YKPM, 2027-01-01).
var BreakWait = 15 * time.Minute

// breakRetry is how often a broken connection is tried again while tasks
// from before the break are kept.
const breakRetry = 10 * time.Second

// soonAgain is the wait before the next try when tasks are kept: wait, but no
// longer than makes breakRetry from the beginning of the last one. On a dead
// line a try alone takes up to 20 s before it gives up.
func soonAgain(wait, took time.Duration) time.Duration {
	return min(wait, max(time.Second, breakRetry-took))
}

// forgetTasks stops every task and drops what is left of them (Batiyao
// fails and refunds those it still has).
func (e *Engine) forgetTasks() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.forgetLocked()
}

func (e *Engine) forgetLocked() {
	if e.breakEnds != nil {
		e.breakEnds.Stop()
		e.breakEnds = nil
	}
	for id, cancel := range e.inflight {
		cancel()
		delete(e.inflight, id)
	}
	clear(e.sentAt)
	clear(e.answers)
}

// running names, for a hello, the tasks kept from a connection that broke:
// still being made, or finished and not acknowledged.
func (e *Engine) running() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]string, 0, len(e.inflight))
	for id := range e.inflight {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// connected starts sending on a welcomed connection, and gives the answers
// that wait for one: made during a break, or sent before it and never
// acknowledged (Batiyao acknowledges a second copy and counts it once).
func (e *Engine) connected(send func(protocol.Frame) error) []protocol.Frame {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.breakEnds != nil {
		e.breakEnds.Stop()
		e.breakEnds = nil
	}
	e.sendFrame = send
	out := make([]protocol.Frame, 0, len(e.answers))
	for _, f := range e.answers {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}

// disconnected ends sending. After a stop or a hold (drained) nothing of
// the connection is left. After a break its tasks go on for BreakWait: the
// engine reconnects and names them in its hello.
func (e *Engine) disconnected(drained bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sendFrame = nil
	if drained {
		e.forgetLocked()
		return
	}
	if len(e.inflight) == 0 {
		return
	}
	clear(e.sentAt) // to be sent again, so not waiting for an ack
	log.Printf("the connection broke with %d request(s) unfinished: going on with them for up to %s", len(e.inflight), BreakWait)
	var t *time.Timer
	t = time.AfterFunc(BreakWait, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.breakEnds != t {
			return // reconnected
		}
		log.Printf("no connection for %s: %d unfinished request(s) dropped", BreakWait, len(e.inflight))
		e.forgetLocked()
	})
	e.breakEnds = t
}

// answer keeps a task's result or failure and sends it: now, or once the
// engine is connected again. Nothing is kept or sent of a task forgotten
// meanwhile (cancelled, or a break that lasted too long).
func (e *Engine) answer(f protocol.Frame) {
	e.mu.Lock()
	if _, ok := e.inflight[f.TaskID]; !ok {
		e.mu.Unlock()
		return
	}
	e.answers[f.TaskID] = f
	send := e.sendFrame
	e.mu.Unlock()
	if send != nil {
		e.sendAnswer(f, send)
	}
}

// sendAnswer sends a kept answer. A result then waits for its ack; a
// failure gets none, so it is forgotten once it went out.
func (e *Engine) sendAnswer(f protocol.Frame, send func(protocol.Frame) error) {
	if send(f) != nil {
		return // the connection broke: it goes out on the next one
	}
	if f.Type == protocol.FrameFailed {
		e.purge(f.TaskID, nil)
		return
	}
	e.mu.Lock()
	if _, ok := e.inflight[f.TaskID]; ok && e.sendFrame != nil {
		e.sentAt[f.TaskID] = time.Now()
	}
	e.mu.Unlock()
}

// closeClients ends every server session this engine opened and waits for
// their programs to end. A server still being started stops itself.
func (e *Engine) closeClients() {
	e.mu.Lock()
	e.closed = true
	if e.startStop != nil {
		e.startStop()
	}
	cs := e.clients
	e.clients = map[string]*mcpClient{}
	var starts []*clientStart
	for _, s := range e.starting {
		starts = append(starts, s)
	}
	e.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range cs {
		wg.Add(1)
		go func(c *mcpClient) { defer wg.Done(); c.stop() }(c)
	}
	for _, s := range starts {
		wg.Add(1)
		go func(s *clientStart) {
			defer wg.Done()
			select {
			case <-s.done:
			case <-time.After(30 * time.Second):
				log.Printf("a server was still starting 30 s after the engine closed")
			}
		}(s)
	}
	wg.Wait()
}

// clientStart is a server being started: those who ask meanwhile wait for
// it instead of starting another.
type clientStart struct {
	done chan struct{}
	c    *mcpClient
	err  error
}

// errEngineClosed: the engine is closing, so no server starts.
var errEngineClosed = errors.New("this engine is closing")

// client is the connected MCP session for a server, dialled on first use
// and again after it fails.
func (e *Engine) client(ctx context.Context, server string) (*mcpClient, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, errEngineClosed
	}
	if c := e.clients[server]; c != nil {
		e.mu.Unlock()
		return c, nil
	}
	if e.startCtx == nil {
		e.startCtx, e.startStop = context.WithCancel(context.Background())
	}
	if e.starting == nil {
		e.starting = map[string]*clientStart{}
	}
	if e.clients == nil {
		e.clients = map[string]*mcpClient{}
	}
	s := e.starting[server]
	if s == nil {
		s = &clientStart{done: make(chan struct{})}
		e.starting[server] = s
		go e.start(e.startCtx, server, s)
	}
	e.mu.Unlock()
	select {
	case <-s.done:
		return s.c, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// serverStartLimit is how long a server may take to start and initialize
// (loading its model, say).
var serverStartLimit = 10 * time.Minute

// start starts a server for everyone asking for it (client): a server that
// fails, or that starts as the engine closes, has ended before they hear.
func (e *Engine) start(base context.Context, server string, s *clientStart) {
	ctx, cancel := context.WithTimeout(base, serverStartLimit)
	defer cancel()
	var c *mcpClient
	srv, ok := e.server(server)
	err := fmt.Errorf("no MCP server %q", server)
	if ok {
		c, err = dialStarted(ctx, srv)
	}
	e.mu.Lock()
	closed := e.closed
	if err == nil && !closed {
		e.clients[server] = c
	}
	e.mu.Unlock()
	if (err != nil || closed) && c != nil {
		c.stop()
		c = nil
	}
	if closed {
		err = errEngineClosed
	}
	e.mu.Lock()
	delete(e.starting, server)
	s.c, s.err = c, err
	close(s.done)
	e.mu.Unlock()
}

func (e *Engine) server(name string) (MCPServer, bool) {
	for _, s := range e.cfg.Servers {
		if s.Name == name {
			if s.WhileHeld {
				if u, _, ok := heldNow(name); ok && u != "" {
					s.URL = u // the address the app named for this run
				}
			}
			return s, true
		}
	}
	return MCPServer{}, false
}

// sessionPerCall says whether every call to this server gets its own MCP
// session, opened for the call and closed after (the standard: "Every call
// is its own session"). That is every Streamable HTTP server, and a stdio
// server with any remote or external tool, which is started fresh for each
// call. Only a stdio server on this machine with only local tools keeps
// running between calls (its models stay loaded); stdio has no session id.
func sessionPerCall(srv MCPServer, hosts []string) bool {
	if srv.URL != "" {
		return true
	}
	if _, _, ok := pluginVersion(srv); ok {
		return true // someone else's code: nothing of one request reaches the next
	}
	for _, h := range hosts {
		if h != "" && h != "local" {
			return true
		}
	}
	return false
}

func (e *Engine) hostsOf(server string) []string {
	var hosts []string
	for _, t := range e.cfg.Tools {
		if t.Server == server {
			hosts = append(hosts, t.Host)
		}
	}
	return hosts
}

// callOnce makes one tools/call in a new MCP session (initialize, the call,
// then close: HTTP DELETE of the session, or the stdio process stopped).
// Nothing of that session is used again.
func callOnce(ctx context.Context, srv MCPServer, name string, args json.RawMessage) (json.RawMessage, error) {
	c, err := dialMCP(ctx, srv)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return c.callTool(ctx, name, args)
}

func (e *Engine) dropClient(server string) {
	e.mu.Lock()
	c := e.clients[server]
	delete(e.clients, server)
	e.mu.Unlock()
	if c != nil {
		c.Close()
	}
}

// FileTimeout is how long reading a file a card names may take.
const FileTimeout = time.Minute

// file answers Batiyao's request for a file a tool's card names (Tool
// Spec 1.10): it reads the MCP resource from the tool's server, checks it
// against the card, and sends it signed. Only files the card names are
// served, and a file takes no request slot.
func (e *Engine) file(ctx context.Context, f protocol.Frame, send func(protocol.Frame) error) {
	fail := func(code, msg string) {
		b, _ := json.Marshal(map[string]string{"code": code, "message": msg})
		_ = send(protocol.Frame{Type: protocol.FrameFile, ID: f.ID, Tool: f.Tool, Name: f.Name, Error: b})
	}
	t, ok := e.byID[f.Tool]
	if !ok {
		fail("UNSUPPORTED", "This instance has no tool "+f.Tool+".")
		return
	}
	nf, ok := e.namedFile(t, f.Name)
	if !ok {
		fail("INVALID_INPUT", "The tool's card names no file "+f.Name+".")
		return
	}
	srv, ok := e.server(t.Server)
	if !ok {
		fail("UNSUPPORTED", "This tool serves no files.")
		return
	}
	if e.closedApp(t.Server, 0) {
		fail("UNSUPPORTED", OfflineMessage)
		return
	}
	// A server whose every call is its own session (any Streamable HTTP
	// server, the desktop app's among them) is read in a session of its
	// own too, opened for this file and closed after; only a local stdio
	// server that keeps running is read through its running client.
	perCall := sessionPerCall(srv, e.hostsOf(t.Server))
	fctx, cancel := context.WithTimeout(ctx, FileTimeout)
	defer cancel()
	var data []byte
	var err error
	for attempt := 0; ; attempt++ {
		var c *mcpClient
		err = nil // the first try's error mustn't stop the second
		if !perCall {
			c, err = e.client(fctx, t.Server)
		}
		if err == nil {
			if data, err = readNamedFile(fctx, c, srv, t.Name, nf); err == nil {
				break
			}
		}
		if attempt > 0 || fctx.Err() != nil {
			break
		}
		if !perCall {
			e.dropClient(t.Server)
		}
	}
	if err != nil {
		if e.closedApp(t.Server, 2*time.Second) {
			// The app serving it closed meanwhile: not the machine's fault.
			log.Printf("file %s of %s: the app serving %s closed: %v", f.Name, f.Tool, t.Server, err)
			fail("UNSUPPORTED", OfflineMessage)
			return
		}
		log.Printf("file %s of %s: %v", f.Name, f.Tool, err)
		fail("INTERNAL", "The tool could not serve that file.")
		return
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	sig, err := e.signer.Sign(protocol.PurposeFile, protocol.FileMessage(f.ID, f.Tool, f.Name, hash))
	if err != nil {
		fail("INTERNAL", "This instance could not sign the file.")
		return
	}
	_ = send(protocol.Frame{Type: protocol.FrameFile, ID: f.ID, Tool: f.Tool, Name: f.Name, Data: data, MimeType: nf.MimeType, SHA256: hash, Signature: &sig})
}

// namedFile is the file a tool's card names name, if it names it.
func (e *Engine) namedFile(t EnrolledTool, name string) (spec.NamedFile, bool) {
	if t.Template == nil {
		return spec.NamedFile{}, false
	}
	files, _ := e.spec.CardFiles(t.Template)
	for _, f := range files {
		if f.Name == name {
			return f, true
		}
	}
	return spec.NamedFile{}, false
}

// readNamedFile reads a file a card names from the tool's MCP server
// (resources/read at its batiyao-file URI): on c, or when c is nil in a
// session of its own on srv. It checks the bytes against the card.
func readNamedFile(ctx context.Context, c *mcpClient, srv MCPServer, tool string, f spec.NamedFile) ([]byte, error) {
	if c == nil {
		var err error
		if c, err = dialMCP(ctx, srv); err != nil {
			return nil, err
		}
		defer c.Close()
	}
	uri := spec.FileURI(tool, f.Name)
	data, err := c.readResource(ctx, uri)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the %s at %s: %v; serve each file the card names as an MCP resource (MCP-INTERFACE.md, Templates)", f.Role, uri, err)
	}
	return data, spec.CheckNamedFile(f, data)
}

// taskLimit is when a task is stopped: what Batiyao says (Tool Spec 1.19:
// 5 minutes after the job's expected time), or 15 minutes when it says
// nothing.
func taskLimit(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = spec.NoTimeLimit
	}
	return time.Duration(seconds) * time.Second
}

// take counts a task as this engine's own from the moment it was read: a
// hello names it from then on (running). One it already has isn't new.
func (e *Engine) take(ctx context.Context, id string) (_ context.Context, done context.CancelFunc, isNew bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, have := e.inflight[id]; have {
		return nil, nil, false
	}
	ctx, done = context.WithCancel(ctx)
	e.inflight[id] = done
	return ctx, done, true
}

// task passes one call, taken before, to the supplier's MCP tool and signs
// its answer. The content lives only in memory here, and is dropped on the
// ack. The call goes on when the connection breaks (answer).
func (e *Engine) task(ctx context.Context, done context.CancelFunc, f protocol.Frame) {
	defer done()
	fail := func(code, msg string) {
		b, _ := json.Marshal(map[string]string{"code": code, "message": msg})
		e.answer(protocol.Frame{Type: protocol.FrameFailed, TaskID: f.TaskID, Error: b})
	}
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(f.Request, &call); err != nil {
		fail("INVALID_INPUT", "The call could not be read.")
		return
	}
	t, ok := e.byID[call.Name]
	if !ok {
		fail("UNSUPPORTED", "This instance has no tool "+call.Name+".")
		return
	}
	if e.closedApp(t.Server, 0) {
		fail("UNSUPPORTED", OfflineMessage)
		return
	}
	if f.Proof {
		log.Printf("task %s: test run by Batiyao (%s, %s): not a person's request, never charged", f.TaskID, t.ID(), t.Kind)
	}
	limit := taskLimit(f.LimitS)
	// Batiyao sends no more than the capacity; if one arrives anyway it waits.
	waited := time.NewTimer(limit)
	defer waited.Stop()
	select {
	case e.slots <- struct{}{}:
	case <-waited.C:
		fail("TIMEOUT", "The request waited too long on this instance.")
		return
	case <-ctx.Done():
		fail("INTERNAL", "The request was cancelled.")
		return
	}
	// The limit counts from handing the call to the tool, and goes on
	// through a break.
	start := time.Now()
	tctx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	e.mu.Lock()
	if end := start.Add(limit); end.After(e.workEnds) {
		e.workEnds = end
	}
	e.mu.Unlock()
	// The slot is held until the answer has gone out: a stop or a hold
	// waits for the result to be sent, not only made (a 12 MB video takes
	// seconds to send, and closing under it loses it).
	defer func() { <-e.slots }()
	res, err := e.runTool(tctx, t, spec.ListedLanguage(call.Arguments, t.Languages))
	if err == nil {
		e.noteBuiltinFailure(t.Server, res)
	}
	if e.withdrawn(t.Server) {
		// A built-in adapter's sign-in expired: its tools leave rotation.
		// The answer goes first; then the engine reconnects and offers
		// Batiyao only what still works.
		defer e.reconnect()
	}
	if err != nil {
		if ctx.Err() != nil {
			log.Printf("task %s: cancelled after %.1f s", f.TaskID, time.Since(start).Seconds())
			fail("INTERNAL", "The request was cancelled.")
		} else if errors.Is(err, context.DeadlineExceeded) {
			log.Printf("task %s: %s on %s stopped at its limit, %s", f.TaskID, t.Kind, t.ID(), limit)
			fail("TIMEOUT", "The request took too long on this instance.")
		} else if e.closedApp(t.Server, 2*time.Second) {
			// The app serving it closed during the call: not the machine's
			// fault, and nothing is charged (CONTRACT §5.8).
			log.Printf("task %s: the app serving %s closed: %v", f.TaskID, t.Server, err)
			fail("UNSUPPORTED", OfflineMessage)
		} else {
			log.Printf("task %s: %v", f.TaskID, err)
			fail("INTERNAL", "The supplier's MCP server could not be reached.")
		}
		return
	}
	sig, err := e.signer.Sign(protocol.PurposeResult, protocol.ResultMessage(f.TaskID, res, nil))
	if err != nil {
		fail("INTERNAL", "This instance could not sign its result.")
		return
	}
	took := time.Since(start).Seconds()
	e.answer(protocol.Frame{Type: protocol.FrameResult, TaskID: f.TaskID, Result: res, Signature: &sig})
	how := "result sent"
	e.mu.Lock()
	if _, sent := e.sentAt[f.TaskID]; !sent && e.sendFrame == nil {
		how = "its result waits for the connection to come back"
	}
	e.mu.Unlock()
	log.Printf("task %s: %s on %s answered after %.1f s; %s", f.TaskID, t.Kind, t.ID(), took, how)
	// After it went: a picture with see-through parts is only noted here.
	notePicture(f.TaskID, t, call.Arguments, res)
}

// runTool calls the tool: in a session of its own when the standard asks
// for one, else on the local stdio server kept running, reconnecting once
// if it went away.
func (e *Engine) runTool(ctx context.Context, t EnrolledTool, args json.RawMessage) (json.RawMessage, error) {
	srv, ok := e.server(t.Server)
	if !ok {
		return nil, fmt.Errorf("no MCP server %q", t.Server)
	}
	if sessionPerCall(srv, e.hostsOf(t.Server)) {
		res, err := callOnce(ctx, srv, t.Name, args)
		if _, _, is := pluginVersion(srv); is && err != nil && ctx.Err() == nil {
			// Not in the plugin's words, which end up in the log: they could
			// hold what the person asked.
			err = fmt.Errorf("the plugin stopped or didn't start (batiyao-engine selftest %s shows more)", srv.Name)
		}
		return res, err
	}
	for attempt := 0; ; attempt++ {
		c, err := e.client(ctx, t.Server)
		if err == nil {
			var res json.RawMessage
			if res, err = c.callTool(ctx, t.Name, args); err == nil {
				return res, nil
			}
		}
		if attempt > 0 || ctx.Err() != nil {
			return nil, err
		}
		e.dropClient(t.Server)
	}
}

// purge forgets a task. Nothing of its content was written to disk; the
// in-flight entry goes, and Batiyao is told.
func (e *Engine) purge(taskID string, send func(protocol.Frame) error) {
	e.mu.Lock()
	if cancel, ok := e.inflight[taskID]; ok {
		cancel()
		delete(e.inflight, taskID)
	}
	delete(e.sentAt, taskID)
	delete(e.answers, taskID)
	e.mu.Unlock()
	if send != nil {
		_ = send(protocol.Frame{Type: protocol.FramePurged, TaskID: taskID, Time: time.Now().Unix()})
	}
}
