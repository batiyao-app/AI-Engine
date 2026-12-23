// Command rendermcp is a Batiyao supplier MCP server for the
// `template.render` kind (Tool Spec 1.13): it draws any batiyao-layout/1
// template as Batiyao's apps do (spec/README.md, Drawing a layout), with
// ffmpeg and libass, for people who ask Batiyao to make a template for them
// ("Make it for me"). No AI model: a partner's CPU or GPU box can run it.
//
// It speaks MCP 2025-06-18 over stdio, one JSON-RPC message per line.
//
//	go build -o rendermcp .
//	batiyao-engine selftest -- /abs/path/rendermcp
//	batiyao-engine add -- /abs/path/rendermcp
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

const (
	serverName      = "batiyao-render"
	serverVersion   = "1.0.2"
	protocolVersion = "2025-06-18"
	toolName        = "template_render"
	modelName       = "ffmpeg-libass"
)

type config struct {
	ffmpeg, ffprobe, encoder string
	workRoot                 string
	timeout                  time.Duration
	parallel                 int
	maxLine                  int
	quiet                    bool
}

var logger = log.New(os.Stderr, "rendermcp: ", log.LstdFlags)

func logf(cfg *config, format string, a ...any) {
	if !cfg.quiet {
		logger.Printf(format, a...)
	}
}

type toolError struct{ Code, Msg string }

func (e *toolError) Error() string { return e.Code + ": " + e.Msg }

func terr(code, msg string) *toolError { return &toolError{Code: code, Msg: msg} }

var errCancelled = errors.New("cancelled")

// ---------------------------------------------------------------------------
// The tool: the published inputSchema, exactly.

func buildTool() (map[string]any, error) {
	s, err := spec.Load()
	if err != nil {
		return nil, err
	}
	d, err := s.MCPKind(spec.RenderKind)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"name":        toolName,
		"title":       "Draw a Batiyao template",
		"description": "Draws a batiyao-layout/1 template as Batiyao's apps do, with ffmpeg and libass: the layout, its files and fonts, the person's values and any step results in; the video or its picture version out.",
		"inputSchema": json.RawMessage(d.InputSchema),
		"_meta":       map[string]any{"batiyao/kind": spec.RenderKind, "batiyao/model": modelName},
	}, nil
}

// ---------------------------------------------------------------------------
// Arguments: every file and font onto disk, in the call's own folder.

type inlineFile struct {
	Data     string `json:"data"`
	MimeType string `json:"mime_type"`
	Name     string `json:"name"`
}

var (
	fileNameOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	keyOK      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	fontIDOK   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,63}$`)
)

var extFor = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "video/mp4": ".mp4",
	"audio/mpeg": ".mp3", "audio/mp4": ".m4a", "audio/wav": ".wav", "audio/x-wav": ".wav",
}

func decodeBase64(s string) ([]byte, error) {
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// sniff is a file's real type from its first bytes, or "".
func sniff(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE":
		return "audio/wav"
	case len(b) >= 12 && string(b[4:8]) == "ftyp":
		brand := string(b[8:12])
		if strings.HasPrefix(brand, "M4A") {
			return "audio/mp4"
		}
		return "video/mp4"
	case len(b) >= 3 && (string(b[:3]) == "ID3" || (b[0] == 0xFF && b[1]&0xE0 == 0xE0)):
		return "audio/mpeg"
	}
	return ""
}

// writeFile puts an inline file on disk with the extension of its real
// type (ffmpeg goes by what the bytes are), and says what it is.
func writeFile(dir, stem string, f inlineFile, what string) (string, string, *toolError) {
	data, err := decodeBase64(f.Data)
	if err != nil || len(data) == 0 {
		return "", "", terr("INVALID_INPUT", what+" isn't base64.")
	}
	mt := sniff(data)
	if mt == "" {
		return "", "", terr("INVALID_INPUT", what+" isn't a picture, video or sound this tool reads.")
	}
	p := filepath.Join(dir, stem+extFor[mt])
	if err := os.WriteFile(p, data, 0o600); err != nil {
		return "", "", terr("INTERNAL", "Couldn't keep a file for drawing.")
	}
	return p, mt, nil
}

func parseArgs(cfg *config, dir string, raw json.RawMessage) (*job, *toolError) {
	var in struct {
		Layout json.RawMessage            `json:"layout"`
		Files  map[string]inlineFile      `json:"files"`
		Fonts  map[string]inlineFile      `json:"fonts"`
		Slots  map[string]json.RawMessage `json:"slots"`
		Steps  map[string]json.RawMessage `json:"steps"`
		Output string                     `json:"output"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, terr("INVALID_INPUT", "The arguments aren't the template.render inputs.")
	}
	j := &job{cfg: cfg, dir: dir, files: map[string]string{}, media: map[string]string{}, fonts: map[string]*fontInfo{},
		vals: values{words: map[string]string{}}, output: in.Output}
	if in.Output != "video" && in.Output != "picture" {
		return nil, terr("INVALID_INPUT", "output is video or picture.")
	}
	if err := json.Unmarshal(in.Layout, &j.lay); err != nil || j.lay.Format != "batiyao-layout/1" {
		return nil, terr("INVALID_INPUT", "layout isn't a batiyao-layout/1 layout.")
	}
	c := j.lay.Canvas
	if c.Width < 64 || c.Height < 64 || c.Width > 2048 || c.Height > 2048 {
		return nil, terr("INVALID_INPUT", "The layout's canvas is out of range.")
	}
	if in.Output == "video" && c.DurationMS == nil {
		return nil, terr("INVALID_INPUT", "A picture canvas has no video: ask for its picture.")
	}
	if c.DurationMS != nil && (*c.DurationMS < 1000 || *c.DurationMS > 90000) {
		return nil, terr("INVALID_INPUT", "The layout's duration_ms is out of range.")
	}
	if len(j.lay.Layers) > 24 {
		return nil, terr("INVALID_INPUT", "The layout has more than 24 layers.")
	}
	files := filepath.Join(dir, "files")
	j.fontsDir = filepath.Join(dir, "fonts")
	_ = os.MkdirAll(files, 0o700)
	_ = os.MkdirAll(j.fontsDir, 0o700)
	n := 0
	for _, name := range sortedKeys(in.Files) {
		if !fileNameOK.MatchString(name) {
			return nil, terr("INVALID_INPUT", "A file's name isn't a layout file name.")
		}
		n++
		p, _, te := writeFile(files, fmt.Sprintf("f%d", n), in.Files[name], "The file "+name)
		if te != nil {
			return nil, te
		}
		j.files[name] = p
	}
	for _, id := range sortedKeys(in.Fonts) {
		if !fontIDOK.MatchString(id) {
			return nil, terr("INVALID_INPUT", "A font's id isn't a shared font id.")
		}
		data, err := decodeBase64(in.Fonts[id].Data)
		if err != nil || spec.FontType(data) == "" {
			return nil, terr("INVALID_INPUT", "The font "+id+" isn't a TrueType or OpenType font.")
		}
		f, err := readFont(data)
		if err != nil {
			return nil, terr("INVALID_INPUT", "The font "+id+" can't be read: "+err.Error()+".")
		}
		f.id, f.mime = id, spec.FontType(data)
		f.path = filepath.Join(j.fontsDir, id+map[string]string{"font/ttf": ".ttf", "font/otf": ".otf"}[f.mime])
		if err := os.WriteFile(f.path, data, 0o600); err != nil {
			return nil, terr("INTERNAL", "Couldn't keep a font for drawing.")
		}
		j.fonts[id] = f
	}
	for _, set := range []map[string]json.RawMessage{in.Slots, in.Steps} {
		for _, k := range sortedKeys(set) {
			if !keyOK.MatchString(k) {
				return nil, terr("INVALID_INPUT", "A slot or step key isn't a key.")
			}
			var words string
			if json.Unmarshal(set[k], &words) == nil {
				j.vals.words[k] = words
				continue
			}
			var f inlineFile
			if err := json.Unmarshal(set[k], &f); err != nil {
				return nil, terr("INVALID_INPUT", "The value of "+k+" is neither words nor a file.")
			}
			n++
			p, mt, te := writeFile(files, fmt.Sprintf("v%d", n), f, "The value of "+k)
			if te != nil {
				return nil, te
			}
			if strings.HasPrefix(mt, "audio/") {
				return nil, terr("INVALID_INPUT", "The value of "+k+" is a sound; layers draw pictures, videos and words.")
			}
			j.media[k] = p
		}
	}
	// Every file and font the layout names must be here.
	need := func(name string) *toolError {
		if name != "" && j.files[name] == "" {
			return terr("INVALID_INPUT", "The layout names the file "+name+", which isn't in files.")
		}
		return nil
	}
	if j.lay.Background != nil {
		if te := need(j.lay.Background.File); te != nil {
			return nil, te
		}
	}
	if j.lay.Music != nil {
		if te := need(j.lay.Music.File); te != nil {
			return nil, te
		}
	}
	for _, l := range j.lay.Layers {
		if l.Source != nil {
			if te := need(l.Source.File); te != nil {
				return nil, te
			}
		}
		if l.Replacement != nil {
			if te := need(l.Replacement.File); te != nil {
				return nil, te
			}
		}
		if l.Type == "text" && j.fonts[l.Font] == nil {
			return nil, terr("INVALID_INPUT", "The layout uses the font "+l.Font+", which isn't in fonts.")
		}
	}
	return j, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ---------------------------------------------------------------------------
// Running ffmpeg.

type runResult struct{ stdout, stderr []byte }

func run(ctx context.Context, name string, args ...string) (runResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	return runResult{so.Bytes(), se.Bytes()}, err
}

func ctxErr(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return terr("TIMEOUT", "Drawing the template took too long.")
	case context.Canceled:
		return errCancelled
	}
	return nil
}

// tail gives the last lines of ffmpeg's messages for this machine's log,
// leaving out lines about glyphs, which name the person's letters.
func tail(b []byte) string {
	var keep []string
	for _, ln := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(ln, "glyph") || strings.Contains(ln, "fontselect") {
			continue
		}
		keep = append(keep, ln)
	}
	if len(keep) > 6 {
		keep = keep[len(keep)-6:]
	}
	return strings.Join(keep, " | ")
}

var safeGraphPath = regexp.MustCompile(`^[A-Za-z0-9/._+-]+$`)

func startupChecks(cfg *config) error {
	var err error
	if cfg.ffmpeg, err = exec.LookPath(cfg.ffmpeg); err != nil {
		return fmt.Errorf("ffmpeg not found (%v); install it or pass -ffmpeg PATH", err)
	}
	res, err := run(context.Background(), cfg.ffmpeg, "-hide_banner", "-filters")
	if err != nil {
		return fmt.Errorf("ffmpeg -filters: %v", err)
	}
	for _, f := range []string{"ass", "geq", "alphamerge", "overlay", "tpad", "bbox", "colorchannelmixer", "apad", "afade"} {
		if !regexp.MustCompile(`(?m)^\s*\S+\s+` + f + `\s`).Match(res.stdout) {
			if f == "ass" {
				return errors.New("this ffmpeg has no `ass` filter (libass); build or install ffmpeg with --enable-libass")
			}
			return fmt.Errorf("this ffmpeg has no %q filter", f)
		}
	}
	res, err = run(context.Background(), cfg.ffmpeg, "-hide_banner", "-encoders")
	if err != nil {
		return fmt.Errorf("ffmpeg -encoders: %v", err)
	}
	switch {
	case bytes.Contains(res.stdout, []byte(" libx264 ")):
		cfg.encoder = "libx264"
	case bytes.Contains(res.stdout, []byte(" h264_videotoolbox ")):
		cfg.encoder = "h264_videotoolbox"
	default:
		return errors.New("this ffmpeg has no H.264 encoder (libx264 or h264_videotoolbox)")
	}
	if cfg.workRoot == "" {
		cfg.workRoot = os.TempDir()
	}
	if a, err := filepath.Abs(cfg.workRoot); err == nil {
		cfg.workRoot = a
	}
	if !safeGraphPath.MatchString(cfg.workRoot) {
		return fmt.Errorf("work folder %q has characters a filter graph would need escaped; pass -workdir with letters, digits and / . _ + - only", cfg.workRoot)
	}
	return nil
}

// render draws one call in a folder of its own, removed afterwards.
func render(ctx context.Context, cfg *config, raw json.RawMessage) ([]byte, string, error) {
	dir, err := os.MkdirTemp(cfg.workRoot, "batiyao-render-")
	if err != nil {
		return nil, "", err
	}
	if os.Getenv("RENDERMCP_KEEP") == "" {
		defer os.RemoveAll(dir)
	} else {
		logf(cfg, "keeping the work folder %s (RENDERMCP_KEEP)", dir)
	}
	j, te := parseArgs(cfg, dir, raw)
	if te != nil {
		return nil, "", te
	}
	return j.draw(ctx)
}

// ---------------------------------------------------------------------------
// MCP over stdio.

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type server struct {
	cfg   *config
	tool  map[string]any
	out   io.Writer
	outMu sync.Mutex
	sem   chan struct{}
	ctx   context.Context

	mu      sync.Mutex
	cancels map[string]context.CancelFunc
	wg      sync.WaitGroup
}

func (s *server) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		logf(s.cfg, "marshal reply: %v", err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.out.Write(append(b, '\n'))
}

func (s *server) reply(id json.RawMessage, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) replyErr(id json.RawMessage, code int, msg string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func idKey(id json.RawMessage) string { return string(bytes.TrimSpace(id)) }

func readLine(r *bufio.Reader, max int) ([]byte, bool, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > max {
				tooLong, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF && (len(buf) > 0 || tooLong) {
			return buf, tooLong, nil
		}
		return buf, tooLong, err
	}
}

func (s *server) serve(in io.Reader) error {
	r := bufio.NewReaderSize(in, 1<<20)
	for {
		line, tooLong, err := readLine(r, s.cfg.maxLine)
		if tooLong {
			logf(s.cfg, "dropped a message over %d bytes", s.cfg.maxLine)
			s.replyErr(nil, -32600, "message too large for this server")
			continue
		}
		if len(bytes.TrimSpace(line)) > 0 {
			s.handle(line)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (s *server) handle(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) > 0 && line[0] == '[' {
		s.replyErr(nil, -32600, "batches are not part of MCP 2025-06-18")
		return
	}
	var m rpcMsg
	if err := json.Unmarshal(line, &m); err != nil {
		s.replyErr(nil, -32700, "parse error")
		return
	}
	if m.Method == "" {
		return
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		if m.Method == "notifications/cancelled" {
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			if json.Unmarshal(m.Params, &p) == nil && len(p.RequestID) > 0 {
				s.mu.Lock()
				if c := s.cancels[idKey(p.RequestID)]; c != nil {
					c()
				}
				s.mu.Unlock()
			}
		}
		return
	}
	switch m.Method {
	case "initialize":
		s.reply(m.ID, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
			"instructions":    "Batiyao template renderer: draws batiyao-layout/1 templates for Make it for me.",
		})
	case "ping":
		s.reply(m.ID, map[string]any{})
	case "tools/list":
		s.reply(m.ID, map[string]any{"tools": []any{s.tool}})
	case "tools/call":
		s.call(m)
	default:
		s.replyErr(m.ID, -32601, "method not found: "+m.Method)
	}
}

func (s *server) call(m rpcMsg) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		s.replyErr(m.ID, -32602, "invalid params")
		return
	}
	if p.Name != toolName {
		s.replyErr(m.ID, -32602, "unknown tool: "+p.Name)
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, s.cfg.timeout)
	key := idKey(m.ID)
	s.mu.Lock()
	s.cancels[key] = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.cancels, key)
			s.mu.Unlock()
			cancel()
		}()
		start := time.Now()
		result, summary := s.runCall(ctx, p.Arguments)
		if result == nil {
			logf(s.cfg, "call %s: cancelled after %s", key, time.Since(start).Round(time.Millisecond))
			return
		}
		logf(s.cfg, "call %s: %s in %s", key, summary, time.Since(start).Round(time.Millisecond))
		s.reply(m.ID, result)
	}()
}

func errorResult(e *toolError) map[string]any {
	return map[string]any{
		"isError":           true,
		"content":           []any{map[string]any{"type": "text", "text": e.Msg}},
		"structuredContent": map[string]any{"code": e.Code, "message": e.Msg},
	}
}

// runCall returns the tools/call result and a log line with none of the
// person's words; a nil result means the call was cancelled.
func (s *server) runCall(ctx context.Context, args json.RawMessage) (map[string]any, string) {
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		if errors.Is(ctxErr(ctx), errCancelled) {
			return nil, ""
		}
		e := terr("TIMEOUT", "Drawing the template took too long.")
		return errorResult(e), e.Code
	}
	data, mt, err := render(ctx, s.cfg, args)
	if err != nil {
		if errors.Is(err, errCancelled) {
			return nil, ""
		}
		var e *toolError
		if !errors.As(err, &e) {
			logf(s.cfg, "internal error: %v", err)
			e = terr("INTERNAL", "Something went wrong drawing the template.")
		}
		return errorResult(e), e.Code
	}
	content := map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(data), "mimeType": mt}
	if mt == "video/mp4" {
		content = map[string]any{"type": "resource", "resource": map[string]any{"uri": "batiyao:result/1", "mimeType": mt, "blob": base64.StdEncoding.EncodeToString(data)}}
	}
	return map[string]any{
		"content": []any{content},
		"_meta":   map[string]any{"batiyao/model": map[string]any{"name": modelName, "version": serverVersion}},
	}, fmt.Sprintf("%s ok %d KB", mt, len(data)/1024)
}

func main() {
	cfg := &config{}
	flag.StringVar(&cfg.ffmpeg, "ffmpeg", "ffmpeg", "ffmpeg program")
	flag.StringVar(&cfg.workRoot, "workdir", "", "where each call's temporary folder goes (default: the system temp folder)")
	flag.DurationVar(&cfg.timeout, "timeout", 10*time.Minute, "longest a call may take before it answers TIMEOUT")
	flag.IntVar(&cfg.parallel, "parallel", 1, "calls drawn at once")
	flag.IntVar(&cfg.maxLine, "max-message", 1300<<20, "largest JSON-RPC message read, in bytes")
	flag.BoolVar(&cfg.quiet, "quiet", false, "log nothing to stderr")
	printTools := flag.Bool("print-tools", false, "print the tools/list result and exit")
	renderArgs := flag.String("render", "", "draw one call from a JSON file of tools/call arguments and exit (needs -o)")
	renderOut := flag.String("o", "", "output file for -render")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *version {
		fmt.Println(serverName, serverVersion)
		return
	}
	tool, err := buildTool()
	if err != nil {
		logger.Printf("can't start: %v", err)
		os.Exit(2)
	}
	if *printTools {
		b, _ := json.MarshalIndent(map[string]any{"tools": []any{tool}}, "", "  ")
		fmt.Println(string(b))
		return
	}
	if cfg.parallel < 1 {
		cfg.parallel = 1
	}
	if err := startupChecks(cfg); err != nil {
		logger.Printf("can't start: %v", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *renderArgs != "" {
		if *renderOut == "" {
			logger.Printf("-render needs -o OUT")
			os.Exit(2)
		}
		raw, err := os.ReadFile(*renderArgs)
		if err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
		defer cancel()
		data, _, err := render(ctx, cfg, raw)
		if err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*renderOut, data, 0o644); err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		return
	}
	s := &server{cfg: cfg, tool: tool, out: os.Stdout, sem: make(chan struct{}, cfg.parallel), ctx: ctx, cancels: map[string]context.CancelFunc{}}
	err = s.serve(os.Stdin)
	s.wg.Wait()
	if err != nil {
		logger.Printf("stdin: %v", err)
		os.Exit(1)
	}
}
