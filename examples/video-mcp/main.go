// Command videomcp is a reference Batiyao supplier MCP server for the
// video.animate and video.generate capabilities.
//
// It is a TEST TOOL. It runs no AI model: it shells out to ffmpeg to make
// simple, honest videos (a slow zoom on the picture, a crossfade between two
// pictures, a title card from the prompt, a slideshow of reference pictures)
// so a supplier can see the whole path working on any CPU machine. Its tools
// say batiyao/model "reference-ffmpeg" so nobody mistakes it for a model.
//
// It speaks MCP (2025-06-18) over stdio, one JSON-RPC message per line, so the
// engine starts it:
//
//	batiyao-engine add -- /path/to/videomcp
//
// Flags (they win over the environment):
//
//	-ffmpeg PATH    path to ffmpeg
//	-font PATH      a .ttf/.otf/.ttc font for title cards
//
// Env:
//
//	FFMPEG          path to ffmpeg (default: ffmpeg on PATH)
//	VIDEOMCP_FONT   a .ttf/.otf/.ttc font for title cards (default: a common system font)
//	VIDEOMCP_DEBUG  1 to print ffmpeg's own error lines on stderr (never people's words)
//	TMPDIR          where the per-call temporary folders go (default: the system's)
//
// Standard library only.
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
	"hash/fnv"
	"image"
	_ "image/png" // reads the size of the normalized pictures
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	serverName      = "videomcp"
	serverVersion   = "0.1.0"
	modelName       = "reference-ffmpeg"
	protocolVersion = "2025-06-18"

	fps          = 24
	animateLong  = 720              // video.animate: the output's long side, in pixels
	maxFileBytes = 100 << 20        // the standard: at most 100 MB per file
	maxSide      = 16384            // our own limit on a picture's side (TOO_LARGE above it)
	callTimeout  = 14 * time.Minute // Batiyao stops a call at 15 minutes: this tool states no batiyao/time
)

// The capability input schemas, copied from docs/capabilities/video.animate.md
// and docs/capabilities/video.generate.md. The only change is the one the
// standard allows: video.generate's reference_images maxItems is lowered from
// 4 to 2 (this tool takes at most 2 references).
const animateSchema = `{
  "additionalProperties": false,
  "if": {
    "required": [
      "end_image"
    ]
  },
  "properties": {
    "duration_s": {
      "enum": [
        5,
        10,
        15
      ],
      "type": "integer"
    },
    "end_image": {
      "additionalProperties": false,
      "description": "Since 1.4. The video's literal last frame: it opens on image and closes on this picture itself. With end_image, frame is first or left out. Optional for tools: a tool lists it in its inputSchema only if it takes it.",
      "properties": {
        "data": {
          "contentEncoding": "base64",
          "type": "string"
        },
        "mime_type": {
          "enum": [
            "image/png",
            "image/jpeg",
            "image/webp"
          ],
          "type": "string"
        },
        "name": {
          "maxLength": 120,
          "type": "string"
        }
      },
      "required": [
        "data",
        "mime_type"
      ],
      "type": "object",
      "x-batiyao-optional": true
    },
    "frame": {
      "default": "first",
      "description": "Which frame image is: first (the video opens on it) or last (it closes on it). With end_image, only first.",
      "enum": [
        "first",
        "last"
      ],
      "type": "string"
    },
    "image": {
      "additionalProperties": false,
      "description": "The video's literal first frame (its last, with frame last): the video opens (or closes) on this picture itself, not on a new shot of who or what is in it.",
      "properties": {
        "data": {
          "contentEncoding": "base64",
          "type": "string"
        },
        "mime_type": {
          "enum": [
            "image/png",
            "image/jpeg",
            "image/webp"
          ],
          "type": "string"
        },
        "name": {
          "maxLength": 120,
          "type": "string"
        }
      },
      "required": [
        "data",
        "mime_type"
      ],
      "type": "object"
    },
    "prompt": {
      "description": "What the person asked for, in their own words.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    }
  },
  "required": [
    "image",
    "prompt",
    "duration_s"
  ],
  "then": {
    "properties": {
      "frame": {
        "const": "first"
      }
    }
  },
  "type": "object"
}`

const generateSchema = `{
  "additionalProperties": false,
  "properties": {
    "aspect_ratio": {
      "enum": [
        "1:1",
        "4:5",
        "9:16",
        "16:9"
      ],
      "type": "string"
    },
    "duration_s": {
      "enum": [
        5,
        10,
        15
      ],
      "type": "integer"
    },
    "prompt": {
      "description": "What the person asked for, in their own words.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
    },
    "reference_images": {
      "description": "Since 1.5. The pictures show who or what should appear. The video makes its own opening shot; none of them is a frame. Optional for tools: a tool lists it only if it takes it, and may give it a lower maxItems (at least 1).",
      "items": {
        "additionalProperties": false,
        "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
        "properties": {
          "data": {
            "contentEncoding": "base64",
            "type": "string"
          },
          "mime_type": {
            "enum": [
              "image/png",
              "image/jpeg",
              "image/webp"
            ],
            "type": "string"
          },
          "name": {
            "maxLength": 120,
            "type": "string"
          }
        },
        "required": [
          "data",
          "mime_type"
        ],
        "type": "object"
      },
      "maxItems": 2,
      "minItems": 1,
      "type": "array",
      "x-batiyao-optional": true
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    }
  },
  "required": [
    "prompt",
    "duration_s",
    "aspect_ratio"
  ],
  "type": "object"
}`

const maxRefs = 2 // must match generateSchema's reference_images maxItems

// video.generate output sizes: exact ratios, 720 on the short side.
var generateSizes = map[string][2]int{
	"1:1":  {720, 720},
	"4:5":  {720, 900},
	"9:16": {720, 1280},
	"16:9": {1280, 720},
}

// ---- server -----------------------------------------------------------------

type server struct {
	ffmpeg  string
	ffver   string
	encoder string // libx264, or another H.264 encoder this ffmpeg has
	text    bool   // drawtext is available
	align   bool   // drawtext has text_align
	font    string // font file for drawtext ("" = let fontconfig choose)
	fontSet bool   // the supplier chose the font (-font / VIDEOMCP_FONT): always use it
	fontcfg bool   // drawtext can ask fontconfig for a font by pattern
	debug   bool
	tools   []map[string]any

	outMu sync.Mutex
	out   *json.Encoder

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
	wg       sync.WaitGroup
	work     chan struct{} // one render at a time
}

func main() {
	ffmpegFlag := flag.String("ffmpeg", "", "path to ffmpeg (default: $FFMPEG, then ffmpeg on PATH)")
	fontFlag := flag.String("font", "", "font file for title cards (default: $VIDEOMCP_FONT, then a system font)")
	flag.Parse()
	if *ffmpegFlag != "" {
		os.Setenv("FFMPEG", *ffmpegFlag)
	}
	if *fontFlag != "" {
		os.Setenv("VIDEOMCP_FONT", *fontFlag)
	}
	sweepStale()
	s, err := newServer()
	if err != nil {
		fmt.Fprintln(os.Stderr, "videomcp:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() { s.read(ctx, os.Stdin); close(done) }()
	select {
	case <-done: // stdin closed: let running calls finish and answer
	case <-ctx.Done(): // stopped: running calls are cancelled and clean up
	}
	s.wg.Wait()
}

func newServer() (*server, error) {
	s := &server{inflight: map[string]context.CancelFunc{}, work: make(chan struct{}, 1), debug: os.Getenv("VIDEOMCP_DEBUG") == "1"}
	s.ffmpeg = os.Getenv("FFMPEG")
	if s.ffmpeg == "" {
		p, err := exec.LookPath("ffmpeg")
		if err != nil {
			return nil, errors.New("ffmpeg not found on PATH (install it, or set FFMPEG to its path)")
		}
		s.ffmpeg = p
	}
	ver, err := exec.Command(s.ffmpeg, "-hide_banner", "-version").Output()
	if err != nil {
		return nil, fmt.Errorf("can't run %s: %v", s.ffmpeg, err)
	}
	if f := strings.Fields(string(ver)); len(f) >= 3 && f[0] == "ffmpeg" && f[1] == "version" {
		s.ffver = f[2]
	}
	filters, _ := exec.Command(s.ffmpeg, "-hide_banner", "-filters").Output()
	for _, need := range []string{"zoompan", "xfade", "premultiply", "pad", "concat", "fade", "trim"} {
		if !hasWord(filters, need) {
			return nil, fmt.Errorf("this ffmpeg lacks the %s filter (ffmpeg 4.3 or later is needed)", need)
		}
	}
	encoders, _ := exec.Command(s.ffmpeg, "-hide_banner", "-encoders").Output()
	for _, e := range []string{"libx264", "libopenh264", "h264_videotoolbox", "h264_mf"} {
		if hasWord(encoders, e) {
			s.encoder = e
			break
		}
	}
	if s.encoder == "" {
		return nil, errors.New("this ffmpeg has no H.264 encoder (libx264 is the usual one)")
	}
	if hasWord(filters, "drawtext") {
		s.text = true
		help, _ := exec.Command(s.ffmpeg, "-hide_banner", "-h", "filter=drawtext").Output()
		s.align = bytes.Contains(help, []byte("text_align"))
		s.fontcfg = hasOption(help, "font")
		s.fontSet = os.Getenv("VIDEOMCP_FONT") != ""
		s.font = findFont()
	}
	for _, sc := range []string{animateSchema, generateSchema} {
		if !json.Valid([]byte(sc)) {
			return nil, errors.New("an embedded inputSchema is not valid JSON")
		}
	}
	meta := func(kind string) map[string]any {
		return map[string]any{"batiyao/kind": kind, "batiyao/model": modelName, "batiyao/host": "local"}
	}
	s.tools = []map[string]any{
		{
			"name": "animate",
			"description": "TEST TOOL, NO AI MODEL (reference-ffmpeg). video.animate made with ffmpeg alone: " +
				"a slow zoom in that opens on your picture itself (or a zoom out that closes on it, with frame last), " +
				"or, with end_image, a crossfade that opens on image and closes on end_image. The prompt and seed are not used.",
			"inputSchema": json.RawMessage(animateSchema),
			"_meta":       meta("video.animate"),
		},
		{
			"name": "generate",
			"description": "TEST TOOL, NO AI MODEL (reference-ffmpeg). video.generate made with ffmpeg alone: " +
				"a title card showing the prompt (a plain colour card if this ffmpeg can't draw text), then, with reference_images " +
				"(at most 2), a slideshow of them fitted into the frame. The seed picks the card's colour.",
			"inputSchema": json.RawMessage(generateSchema),
			"_meta":       meta("video.generate"),
		},
	}
	s.out = json.NewEncoder(os.Stdout)
	s.out.SetEscapeHTML(false)
	return s, nil
}

// sweepStale removes temporary folders a killed earlier run left behind. No
// call lives longer than callTimeout, so an older folder is nobody's.
func sweepStale() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "videomcp-*"))
	for _, d := range dirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() && time.Since(st.ModTime()) > callTimeout+5*time.Minute {
			os.RemoveAll(d)
		}
	}
}

// hasOption reports whether ffmpeg's filter help lists an option of that name.
func hasOption(help []byte, name string) bool {
	for _, line := range strings.Split(string(help), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == name && strings.HasPrefix(f[1], "<") {
			return true
		}
	}
	return false
}

func hasWord(out []byte, word string) bool {
	for _, line := range strings.Split(string(out), "\n") {
		for _, f := range strings.Fields(line) {
			if f == word {
				return true
			}
		}
	}
	return false
}

func findFont() string {
	if f := os.Getenv("VIDEOMCP_FONT"); f != "" {
		return f
	}
	for _, f := range []string{
		"/System/Library/Fonts/Supplemental/Arial Unicode.ttf", // macOS: wide script coverage
		"/Library/Fonts/Arial Unicode.ttf",
		"/System/Library/Fonts/Helvetica.ttc",
		"/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf",
		"/usr/share/fonts/noto/NotoSans-Regular.ttf",
		"/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/TTF/DejaVuSans.ttf",
		"/usr/share/fonts/dejavu/DejaVuSans.ttf",
		"/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf",
		`C:\Windows\Fonts\arial.ttf`,
		`C:\Windows\Fonts\segoeui.ttf`,
	} {
		if st, err := os.Stat(f); err == nil && !st.IsDir() {
			return f
		}
	}
	return ""
}

// ---- JSON-RPC over stdio ----------------------------------------------------

type rpcMsg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (s *server) read(ctx context.Context, r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n') // no line limit: the engine's max_call_bytes bounds a call
		if t := bytes.TrimSpace(line); len(t) > 0 {
			s.handle(ctx, t)
		}
		if err != nil {
			if err != io.EOF {
				fmt.Fprintln(os.Stderr, "videomcp: reading stdin:", err)
			}
			return
		}
	}
}

func (s *server) handle(ctx context.Context, line []byte) {
	var m rpcMsg
	if err := json.Unmarshal(line, &m); err != nil {
		s.send(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
		return
	}
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	switch m.Method {
	case "initialize":
		s.reply(m.ID, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
		})
	case "ping":
		s.reply(m.ID, map[string]any{})
	case "tools/list":
		s.reply(m.ID, map[string]any{"tools": s.tools})
	case "tools/call":
		if !isRequest {
			return
		}
		s.wg.Add(1)
		go s.call(ctx, m.ID, m.Params)
	case "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &p) == nil {
			s.mu.Lock()
			if cancel := s.inflight[idKey(p.RequestID)]; cancel != nil {
				cancel()
			}
			s.mu.Unlock()
		}
	default:
		if isRequest {
			s.send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
		// notifications (notifications/initialized...) need no answer
	}
}

func idKey(id json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, id) != nil {
		return string(id)
	}
	return b.String()
}

func (s *server) reply(id json.RawMessage, result any) {
	s.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) send(v any) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if err := s.out.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, "videomcp: writing a reply:", err)
	}
}

// ---- tools/call ---------------------------------------------------------------

type toolErr struct{ code, msg string }

func (e *toolErr) Error() string { return e.code + ": " + e.msg }

func invalid(format string, a ...any) error {
	return &toolErr{"INVALID_INPUT", fmt.Sprintf(format, a...)}
}
func unsupported(format string, a ...any) error {
	return &toolErr{"UNSUPPORTED", fmt.Sprintf(format, a...)}
}
func internal(format string, a ...any) error {
	return &toolErr{"INTERNAL", fmt.Sprintf(format, a...)}
}

func failure(code, message string) map[string]any {
	return map[string]any{
		"isError":           true,
		"content":           []any{map[string]any{"type": "text", "text": message}},
		"structuredContent": map[string]any{"code": code, "message": message},
	}
}

func (s *server) call(parent context.Context, id, params json.RawMessage) {
	defer s.wg.Done()
	ctx, cancel := context.WithTimeout(parent, callTimeout)
	key := idKey(id)
	s.mu.Lock()
	s.inflight[key] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflight, key)
		s.mu.Unlock()
		cancel()
	}()
	result := s.run(ctx, params)
	if errors.Is(ctx.Err(), context.Canceled) {
		return // cancelled by the engine, or we are stopping: no answer, nothing kept
	}
	s.reply(id, result)
}

func (s *server) run(ctx context.Context, params json.RawMessage) map[string]any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return failure("INVALID_INPUT", "The call's params are not a JSON object.")
	}
	if p.Name != "animate" && p.Name != "generate" {
		name := p.Name
		if utf8.RuneCountInString(name) > 60 {
			name = string([]rune(name)[:60]) + "…"
		}
		return failure("UNSUPPORTED", fmt.Sprintf("This server has no tool named %q (it has animate and generate).", name))
	}
	select {
	case s.work <- struct{}{}:
	case <-ctx.Done():
		return ctxFailure(ctx)
	}
	defer func() { <-s.work }()

	dir, err := os.MkdirTemp("", "videomcp-")
	if err != nil {
		return failure("INTERNAL", "Could not make a temporary folder.")
	}
	defer os.RemoveAll(dir) // keep nothing: inputs, text and result all go

	var mp4 []byte
	if p.Name == "animate" {
		mp4, err = s.animate(ctx, dir, p.Arguments)
	} else {
		mp4, err = s.generate(ctx, dir, p.Arguments)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctxFailure(ctx)
		}
		var te *toolErr
		if errors.As(err, &te) {
			return failure(te.code, te.msg)
		}
		return failure("INTERNAL", "Something went wrong making the video.")
	}
	version := serverVersion
	if s.ffver != "" {
		version += " (ffmpeg " + s.ffver + ")"
	}
	return map[string]any{
		"content": []any{map[string]any{
			"type": "resource",
			"resource": map[string]any{
				"uri":      "batiyao:result/1",
				"mimeType": "video/mp4",
				"blob":     base64.StdEncoding.EncodeToString(mp4),
			},
		}},
		"_meta": map[string]any{"batiyao/model": map[string]any{"name": modelName, "version": version}},
	}
}

func ctxFailure(ctx context.Context) map[string]any {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return failure("TIMEOUT", "Making the video took too long.")
	}
	return failure("INTERNAL", "The call was stopped.")
}

// ---- arguments ----------------------------------------------------------------

type args map[string]json.RawMessage

func parseArgs(raw json.RawMessage, allowed ...string) (args, error) {
	if len(raw) == 0 || isNull(raw) {
		return nil, invalid("The call has no arguments.")
	}
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, invalid("The arguments must be a JSON object.")
	}
	for k := range a {
		ok := false
		for _, w := range allowed {
			ok = ok || k == w
		}
		if !ok {
			return nil, invalid("Unknown input %q.", trimName(k))
		}
	}
	return a, nil
}

func trimName(s string) string {
	if utf8.RuneCountInString(s) > 40 {
		return string([]rune(s)[:40]) + "…"
	}
	return s
}

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func (a args) has(k string) bool { _, ok := a[k]; return ok }

func (a args) str(k string, required bool, minLen, maxLen int) (string, error) {
	raw, ok := a[k]
	if !ok {
		if required {
			return "", invalid("%s is required.", k)
		}
		return "", nil
	}
	var v string
	if isNull(raw) || json.Unmarshal(raw, &v) != nil {
		return "", invalid("%s must be a string.", k)
	}
	if n := utf8.RuneCountInString(v); n < minLen || (maxLen > 0 && n > maxLen) {
		return "", invalid("%s must be %d to %d characters long.", k, minLen, maxLen)
	}
	return v, nil
}

func (a args) integer(k string, required bool, min, max float64) (int64, bool, error) {
	raw, ok := a[k]
	if !ok {
		if required {
			return 0, false, invalid("%s is required.", k)
		}
		return 0, false, nil
	}
	var f float64
	if isNull(raw) || json.Unmarshal(raw, &f) != nil || f != math.Trunc(f) {
		return 0, false, invalid("%s must be a whole number.", k)
	}
	if f < min || f > max {
		return 0, false, invalid("%s must be from %s to %s.", k,
			strconv.FormatFloat(min, 'f', -1, 64), strconv.FormatFloat(max, 'f', -1, 64))
	}
	return int64(f), true, nil
}

func (a args) enum(k string, required bool, def string, values ...string) (string, error) {
	raw, ok := a[k]
	if !ok {
		if required {
			return "", invalid("%s is required.", k)
		}
		return def, nil
	}
	var v string
	if !isNull(raw) && json.Unmarshal(raw, &v) == nil {
		for _, w := range values {
			if v == w {
				return v, nil
			}
		}
	}
	return "", invalid("%s must be one of %s.", k, strings.Join(values, ", "))
}

func (a args) duration() (int, error) {
	d, _, err := a.integer("duration_s", true, 5, 15)
	if err == nil && d != 5 && d != 10 && d != 15 {
		err = invalid("duration_s must be 5, 10 or 15.")
	}
	return int(d), err
}

type picture struct {
	data []byte
	ext  string // from the bytes themselves
}

// pictureArg reads one inline file {data, mime_type, name}.
func pictureArg(raw json.RawMessage, what string) (picture, error) {
	var f map[string]json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &f) != nil {
		return picture{}, invalid("%s must be a file object {data, mime_type, name}.", what)
	}
	a := args(f)
	for k := range a {
		if k != "data" && k != "mime_type" && k != "name" {
			return picture{}, invalid("%s has an unknown field %q.", what, trimName(k))
		}
	}
	data, err := a.str("data", true, 0, 0)
	if err != nil {
		return picture{}, invalid("%s.data is required and must be a base64 string.", what)
	}
	if _, err := a.enum("mime_type", true, "", "image/png", "image/jpeg", "image/webp"); err != nil {
		return picture{}, invalid("%s.mime_type must be image/png, image/jpeg or image/webp.", what)
	}
	if _, err := a.str("name", false, 0, 120); err != nil {
		return picture{}, invalid("%s.name must be a string of at most 120 characters.", what)
	}
	if base64.StdEncoding.DecodedLen(len(data)) > maxFileBytes+3 {
		return picture{}, invalid("%s is over 100 MB.", what)
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		if b, err = base64.RawStdEncoding.DecodeString(data); err != nil {
			return picture{}, invalid("%s.data is not valid base64.", what)
		}
	}
	if len(b) > maxFileBytes {
		return picture{}, invalid("%s is over 100 MB.", what)
	}
	var ext string
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		ext = ".png"
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		ext = ".jpg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		ext = ".webp"
	default:
		return picture{}, invalid("%s is not a PNG, JPEG or WebP picture.", what)
	}
	// A mime_type that disagrees with the bytes is accepted: the bytes decide.
	return picture{data: b, ext: ext}, nil
}

// ---- ffmpeg -------------------------------------------------------------------

type ffError struct {
	err    error
	stderr string
}

func (e *ffError) Error() string { return "ffmpeg: " + e.err.Error() }

// ff runs ffmpeg in dir. Its stderr is kept in memory only (and printed with
// VIDEOMCP_DEBUG=1); people's words are never on its command line.
func (s *server) ff(ctx context.Context, dir string, a ...string) error {
	full := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}, a...)
	cmd := exec.CommandContext(ctx, s.ffmpeg, full...)
	cmd.Dir = dir
	cmd.Stdout = io.Discard
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		tail := stderr.String()
		if len(tail) > 2000 {
			tail = tail[len(tail)-2000:]
		}
		if s.debug {
			fmt.Fprintf(os.Stderr, "videomcp: ffmpeg failed (%v): %s\n", err, strings.TrimSpace(tail))
		}
		return &ffError{err, tail}
	}
	return nil
}

func (s *server) encodeArgs(frames int, out string) []string {
	a := []string{"-frames:v", strconv.Itoa(frames), "-r", strconv.Itoa(fps), "-c:v", s.encoder}
	if s.encoder == "libx264" {
		a = append(a, "-preset", "medium", "-crf", "18", "-profile:v", "high")
	} else {
		a = append(a, "-b:v", "6M")
	}
	return append(a, "-pix_fmt", "yuv420p",
		"-colorspace", "bt709", "-color_primaries", "bt709", "-color_trc", "bt709", "-color_range", "tv",
		"-an", "-movflags", "+faststart", "-f", "mp4", out)
}

// toYUV ends every graph: one RGB to BT.709 YUV 4:2:0 conversion, matching the tags.
const toYUV = "scale=out_color_matrix=bt709:out_range=tv,format=yuv420p"

// normalize decodes a picture to an upright, opaque RGB PNG (transparent areas
// become black) and returns its path and size.
func (s *server) normalize(ctx context.Context, dir string, p picture, name, what string) (string, int, int, error) {
	in := filepath.Join(dir, name+"-in"+p.ext)
	if err := os.WriteFile(in, p.data, 0o600); err != nil {
		return "", 0, 0, internal("Could not write a temporary file.")
	}
	out := name + ".png"
	if err := s.ff(ctx, dir, "-i", filepath.Base(in), "-frames:v", "1",
		"-vf", "format=rgba,premultiply=inplace=1,format=rgb24", out); err != nil {
		if ctx.Err() != nil {
			return "", 0, 0, ctx.Err()
		}
		return "", 0, 0, invalid("%s could not be read as a picture.", what)
	}
	os.Remove(in)
	f, err := os.Open(filepath.Join(dir, out))
	if err != nil {
		return "", 0, 0, internal("Could not read a temporary file.")
	}
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil {
		return "", 0, 0, invalid("%s could not be read as a picture.", what)
	}
	if cfg.Width > maxSide || cfg.Height > maxSide {
		return "", 0, 0, &toolErr{"TOO_LARGE", fmt.Sprintf("%s is over %d pixels on a side.", what, maxSide)}
	}
	return out, cfg.Width, cfg.Height, nil
}

func even(f float64) int {
	n := int(math.Round(f/2)) * 2
	if n < 2 {
		n = 2
	}
	return n
}

// fitLong keeps the picture's aspect ratio with the long side at long pixels,
// both sides even (H.264 4:2:0 needs that).
func fitLong(w, h, long int) (int, int) {
	if w >= h {
		return long, even(float64(long) * float64(h) / float64(w))
	}
	return even(float64(long) * float64(w) / float64(h)), long
}

func (s *server) render(ctx context.Context, dir string, a []string) ([]byte, error) {
	if err := s.ff(ctx, dir, a...); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "out.mp4"))
	if err != nil || len(b) < 12 || string(b[4:8]) != "ftyp" {
		return nil, internal("ffmpeg made no MP4.")
	}
	return b, nil
}

// ---- video.animate ------------------------------------------------------------

func (s *server) animate(ctx context.Context, dir string, raw json.RawMessage) ([]byte, error) {
	a, err := parseArgs(raw, "image", "end_image", "frame", "prompt", "duration_s", "seed")
	if err != nil {
		return nil, err
	}
	if !a.has("image") {
		return nil, invalid("image is required.")
	}
	img, err := pictureArg(a["image"], "image")
	if err != nil {
		return nil, err
	}
	if _, err := a.str("prompt", true, 1, 2000); err != nil {
		return nil, err // required by the schema; this tool doesn't use it
	}
	dur, err := a.duration()
	if err != nil {
		return nil, err
	}
	frame, err := a.enum("frame", false, "first", "first", "last")
	if err != nil {
		return nil, err
	}
	if _, _, err := a.integer("seed", false, 0, 4294967295); err != nil {
		return nil, err // nothing here is random, so the seed changes nothing
	}
	var end *picture
	if a.has("end_image") {
		if frame == "last" {
			return nil, invalid("With end_image, frame must be first or left out.")
		}
		e, err := pictureArg(a["end_image"], "end_image")
		if err != nil {
			return nil, err
		}
		end = &e
	}

	src, iw, ih, err := s.normalize(ctx, dir, img, "image", "image")
	if err != nil {
		return nil, err
	}
	W, H := fitLong(iw, ih, animateLong)
	if W < 16 || H < 16 {
		return nil, unsupported("The picture is too long and thin for this tool (more than 45:1).")
	}
	n := dur * fps

	if end != nil {
		src2, _, _, err := s.normalize(ctx, dir, *end, "end", "end_image")
		if err != nil {
			return nil, err
		}
		// Hold image, crossfade, hold end_image: a fifth of the length each end.
		hold := float64(dur) / 5
		fade := float64(dur) - 2*hold
		graph := fmt.Sprintf(
			"[0:v]scale=%[1]d:%[2]d:flags=lanczos,setsar=1,format=rgb24[a];"+
				"[1:v]scale=%[1]d:%[2]d:force_original_aspect_ratio=decrease:flags=lanczos,"+
				"pad=%[1]d:%[2]d:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,format=rgb24[b];"+
				"[a][b]xfade=transition=fade:duration=%[3]g:offset=%[4]g,%[5]s[v]",
			W, H, fade, hold, toYUV)
		d := strconv.Itoa(dur)
		r := strconv.Itoa(fps)
		return s.render(ctx, dir, append([]string{
			"-loop", "1", "-framerate", r, "-t", d, "-i", src,
			"-loop", "1", "-framerate", r, "-t", d, "-i", src2,
			"-filter_complex", graph, "-map", "[v]"}, s.encodeArgs(n, "out.mp4")...))
	}

	// A slow zoom, 1.0 to 1.2, centred. zoompan works on a 4x copy so the
	// motion is smooth; at zoom 1.0 the frame is the whole picture.
	const S, zoomBy = 4, 0.2
	z := fmt.Sprintf("1+%g*on/%d", zoomBy, n-1) // opens at exactly 1.0
	if frame == "last" {
		z = fmt.Sprintf("1+%g*(%d-on)/%d", zoomBy, n-1, n-1) // closes at exactly 1.0
	}
	graph := fmt.Sprintf(
		"[0:v]scale=%d:%d:flags=lanczos,setsar=1,format=rgb24,"+
			"zoompan=z='%s':x='(iw-iw/zoom)/2':y='(ih-ih/zoom)/2':d=%d:s=%dx%d:fps=%d,setsar=1,%s[v]",
		W*S, H*S, z, n, W, H, fps, toYUV)
	return s.render(ctx, dir, append([]string{"-i", src, "-filter_complex", graph, "-map", "[v]"},
		s.encodeArgs(n, "out.mp4")...))
}

// ---- video.generate -----------------------------------------------------------

func (s *server) generate(ctx context.Context, dir string, raw json.RawMessage) ([]byte, error) {
	a, err := parseArgs(raw, "prompt", "duration_s", "aspect_ratio", "reference_images", "seed")
	if err != nil {
		return nil, err
	}
	prompt, err := a.str("prompt", true, 1, 2000)
	if err != nil {
		return nil, err
	}
	dur, err := a.duration()
	if err != nil {
		return nil, err
	}
	aspect, err := a.enum("aspect_ratio", true, "", "1:1", "4:5", "9:16", "16:9")
	if err != nil {
		return nil, err
	}
	seed, hasSeed, err := a.integer("seed", false, 0, 4294967295)
	if err != nil {
		return nil, err
	}
	var refs []picture
	if raw, ok := a["reference_images"]; ok {
		var list []json.RawMessage
		if isNull(raw) || json.Unmarshal(raw, &list) != nil {
			return nil, invalid("reference_images must be a list of files.")
		}
		switch {
		case len(list) < 1 || len(list) > 4:
			return nil, invalid("reference_images must have 1 to 4 pictures.")
		case len(list) > maxRefs:
			return nil, unsupported("This tool takes at most %d reference pictures.", maxRefs)
		}
		for i, r := range list {
			p, err := pictureArg(r, fmt.Sprintf("reference_images[%d]", i))
			if err != nil {
				return nil, err
			}
			refs = append(refs, p)
		}
	}

	size := generateSizes[aspect]
	W, H := size[0], size[1]
	bg := cardColour(prompt, seed, hasSeed)
	n := dur * fps
	var srcs []string
	for i, p := range refs {
		src, _, _, err := s.normalize(ctx, dir, p, fmt.Sprintf("ref%d", i), fmt.Sprintf("reference_images[%d]", i))
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, src)
	}

	// The opening shot is always the title card; with references it takes a
	// fifth of the length and the pictures share the rest.
	titleFrames := n
	if len(srcs) > 0 {
		titleFrames = n / 5
	}
	// Title fonts to try, best first; after them, a plain colour card.
	var fonts []string
	if s.text {
		text, err := s.writeTitle(dir, prompt, W, H)
		if err != nil {
			return nil, err
		}
		fonts = s.fontAttempts(text)
	}
	build := func(withText bool, titleFont string) []string {
		var g strings.Builder
		fmt.Fprintf(&g, "color=c=0x%06x:s=%dx%d:r=%d,trim=end_frame=%d,setpts=PTS-STARTPTS", bg, W, H, fps, titleFrames)
		if withText {
			g.WriteString("," + s.drawtext(titleFont, "title.txt", titleSize(W, H), "white", "(h-text_h)/2"))
			g.WriteString("," + s.drawtext(s.defaultFont(), "footer.txt", min(W, H)/36, "white@0.6", fmt.Sprintf("h-text_h-%d", H/24)))
		}
		g.WriteString(",setsar=1,format=rgb24,settb=1/" + strconv.Itoa(fps) + "[t]")
		left := n - titleFrames
		for i := range srcs {
			frames := left / len(srcs)
			if i == len(srcs)-1 {
				frames = left - frames*(len(srcs)-1)
			}
			// Fit into the frame on the card colour, then a gentle zoom from
			// 1.05, fading in from the card colour and out to it: no
			// reference picture is ever shown as a frame unchanged, and the
			// video never opens or closes on one.
			f := min(12, frames/2) // the fade out ends a frame early: the last is the card colour
			fmt.Fprintf(&g, ";[%d:v]scale=%d:%d:force_original_aspect_ratio=decrease:flags=lanczos,"+
				"pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=0x%06x,setsar=1,format=rgb24,"+
				"zoompan=z='1.05+0.1*on/%d':x='(iw-iw/zoom)/2':y='(ih-ih/zoom)/2':d=%d:s=%dx%d:fps=%d,"+
				"fade=t=in:s=0:n=%d:color=0x%06x,fade=t=out:s=%d:n=%d:color=0x%06x,setsar=1,format=rgb24,settb=1/%d[r%d]",
				i, 2*W, 2*H, 2*W, 2*H, bg, max(frames-1, 1), frames, W, H, fps, max(f, 1), bg, max(frames-max(f, 1)-1, 0), max(f, 1), bg, fps, i)
		}
		g.WriteString(";[t]")
		for i := range srcs {
			fmt.Fprintf(&g, "[r%d]", i)
		}
		fmt.Fprintf(&g, "concat=n=%d:v=1:a=0,setpts=N/(%d*TB),%s[v]", len(srcs)+1, fps, toYUV)
		in := []string{}
		for _, src := range srcs {
			in = append(in, "-i", src)
		}
		return append(append(in, "-filter_complex", g.String(), "-map", "[v]"), s.encodeArgs(n, "out.mp4")...)
	}
	var out []byte
	for _, f := range fonts {
		if out, err = s.render(ctx, dir, build(true, f)); !isFFError(err) {
			break // done, or a failure that isn't about drawing text
		}
	}
	if len(fonts) == 0 || isFFError(err) { // no text, or text couldn't be drawn: a plain colour card
		out, err = s.render(ctx, dir, build(false, ""))
	}
	if isFFError(err) {
		return nil, internal("ffmpeg could not make the video.")
	}
	return out, err
}

func isFFError(err error) bool {
	var fe *ffError
	return errors.As(err, &fe)
}

func (s *server) defaultFont() string {
	if s.font == "" {
		return "" // drawtext's own default (fontconfig)
	}
	return "fontfile=" + filterEscape(s.font)
}

// fontAttempts lists drawtext font options for the title, best first. A
// Latin system font may lack the prompt's script (Burmese, Ethiopic...), so
// for text beyond Latin, Greek and Cyrillic it first asks fontconfig for a
// font that has those very characters, unless the supplier chose a font.
// (drawtext reads a fontconfig pattern from fontfile when that isn't a file;
// its font option is only a family name.)
func (s *server) fontAttempts(text string) []string {
	if !s.fontSet && s.fontcfg {
		if cs := charset(text); cs != "" {
			return []string{"fontfile=" + filterEscape("sans-serif:charset="+cs), s.defaultFont()}
		}
	}
	return []string{s.defaultFont()}
}

// charset lists the text's distinct characters outside Latin, Greek, Cyrillic
// and the shared punctuation, as fontconfig's hex charset (at most 64).
func charset(text string) string {
	seen := map[rune]bool{}
	var hex []string
	for _, r := range text {
		if seen[r] || len(hex) == 64 || unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Common, unicode.Inherited) {
			continue
		}
		seen[r] = true
		hex = append(hex, strconv.FormatInt(int64(r), 16))
	}
	return strings.Join(hex, " ")
}

func (s *server) drawtext(font, file string, size int, colour, y string) string {
	d := "drawtext="
	if font != "" {
		d += font + ":"
	}
	d += fmt.Sprintf("textfile=%s:expansion=none:fontsize=%d:fontcolor=%s:line_spacing=%d:x=(w-text_w)/2:y=%s",
		file, size, colour, size/4, y)
	if s.align {
		d += ":text_align=center"
	}
	return d
}

// filterEscape escapes a value for an ffmpeg filter option inside a filtergraph
// (both levels, as ffmpeg's "Notes on filtergraph escaping" describe).
func filterEscape(v string) string {
	opt := strings.NewReplacer(`\`, `\\`, `'`, `\'`, `:`, `\:`).Replace(v)
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`, `[`, `\[`, `]`, `\]`, `,`, `\,`, `;`, `\;`).Replace(opt)
}

// cardColour picks a dark colour for white text: from the seed when there is
// one, otherwise from the prompt, so the same request gives the same video.
func cardColour(prompt string, seed int64, hasSeed bool) uint32 {
	h := uint32(seed)
	if !hasSeed {
		f := fnv.New32a()
		f.Write([]byte(prompt))
		h = f.Sum32()
	}
	hue := float64(h%360) / 60
	const sat, val = 0.55, 0.38
	c := val * sat
	x := c * (1 - math.Abs(math.Mod(hue, 2)-1))
	var r, g, b float64
	switch int(hue) {
	case 0:
		r, g = c, x
	case 1:
		r, g = x, c
	case 2:
		g, b = c, x
	case 3:
		g, b = x, c
	case 4:
		r, b = x, c
	default:
		r, b = c, x
	}
	m := val - c
	to := func(v float64) uint32 { return uint32(math.Round((v + m) * 255)) }
	return to(r)<<16 | to(g)<<8 | to(b)
}

// ---- title text ---------------------------------------------------------------

func titleSize(W, H int) int { return min(W, H) / 13 } // long prompts are cut to fit, not shrunk

// writeTitle lays the prompt out in lines that fit the frame and writes it,
// and the footer, into the call's temporary folder (deleted with it), for
// drawtext's textfile: no escaping of people's words on a command line. It
// returns the text as laid out.
func (s *server) writeTitle(dir, prompt string, W, H int) (string, error) {
	text := strings.Join(layout(cleanText(prompt), W, H), "\n")
	if err := os.WriteFile(filepath.Join(dir, "title.txt"), []byte(text), 0o600); err != nil {
		return "", internal("Could not write a temporary file.")
	}
	footer := "reference-ffmpeg · test video, no AI model"
	if err := os.WriteFile(filepath.Join(dir, "footer.txt"), []byte(footer), 0o600); err != nil {
		return "", internal("Could not write a temporary file.")
	}
	return text, nil
}

func cleanText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(s)
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	var paras []string
	for _, p := range strings.Split(b.String(), "\n") {
		if p = strings.Join(strings.Fields(p), " "); p != "" {
			paras = append(paras, p)
		}
	}
	return strings.Join(paras, "\n")
}

// runeWidth: a rough, cautious width in half "average Latin letters": Latin,
// Greek, Cyrillic and punctuation 2, wide CJK 4, combining marks 0, any other
// script 3 (better to wrap early than to run off the frame).
func runeWidth(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me):
		return 0
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
		return 4
	case unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Common, unicode.Inherited):
		return 2
	}
	return 3
}

func strWidth(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// layout wraps text for the title size; the title is drawn at titleSize, so it
// is cut to fit (ending in "…") rather than shrunk.
func layout(text string, W, H int) []string {
	size := titleSize(W, H)
	perLine := max(int(2*float64(W)*0.86/(float64(size)*0.56)), 16) // in half letters
	maxLines := max(int(float64(H)*0.72/(float64(size)*1.25)), 1)
	lines := wrap(text, perLine)
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		last := []rune(lines[maxLines-1])
		for strWidth(string(last))+2 > perLine && len(last) > 0 {
			last = last[:len(last)-1]
		}
		lines[maxLines-1] = strings.TrimRight(string(last), " ") + "…"
	}
	return lines
}

func wrap(text string, perLine int) []string {
	var lines []string
	for _, para := range strings.Split(text, "\n") {
		cur := ""
		for _, word := range strings.Fields(para) {
			for strWidth(word) > perLine { // a word longer than a line: break it
				if cur != "" {
					lines = append(lines, cur)
					cur = ""
				}
				w, cut := 0, 0
				for i, r := range word {
					if w+runeWidth(r) > perLine {
						cut = i
						break
					}
					w += runeWidth(r)
				}
				lines = append(lines, word[:cut])
				word = word[cut:]
			}
			switch {
			case cur == "":
				cur = word
			case strWidth(cur)+2+strWidth(word) <= perLine:
				cur += " " + word
			default:
				lines = append(lines, cur)
				cur = word
			}
		}
		if cur != "" {
			lines = append(lines, cur)
		}
	}
	return lines
}
