// Command templatemcp is a reference Batiyao supplier MCP server for the
// `template` kind (Tool Spec 1.7), written only from the published docs
// (docs/MCP-INTERFACE.md, docs/capabilities/template.md, spec/README.md and
// spec/v1/template.json).
//
// It is a TEST TOOL with no AI model: one template tool that draws a short
// greeting video (720x1280 H.264 MP4) with ffmpeg from the person's photo,
// name and words. It speaks MCP 2025-06-18 over stdio, one JSON-RPC message
// per line, and uses only the Go standard library.
//
//	go build -o templatemcp .
//	batiyao-engine selftest -- /abs/path/templatemcp
//	batiyao-engine add -- /abs/path/templatemcp
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Fixed facts about this template.

const (
	protocolVersion = "2025-06-18"
	serverName      = "batiyao-template-reference"
	serverVersion   = "1.0.0"

	templateID = "tpl_reference_greeting" // the card's id and the tool's batiyao/model
	toolName   = "reference_greeting"

	outW, outH  = 720, 1280 // a template video is 720 by 1280 (spec README, Templates)
	fps         = 25
	frames      = 125 // 5.0 s at 25 fps
	seconds     = 5.0
	maxSeconds  = 6 // the card's output.max_seconds; the video is always shorter
	maxPhotoRaw = 100 << 20

	// The template's own words (the card's `language` is hi). They are part of
	// the design, not the person's words, and are drawn in every result.
	headingText = "शुभकामनाएँ"
)

// slotsJSON is the card's `slots`, and with it the tool's inputSchema. The
// photo slot is the published inline file schema (as on every capability
// page); name and greeting are Prompts with tighter lengths. No slot is
// required: "In a template without steps, the photo and the name are never
// required".
const slotsJSON = `{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "photo": {
      "type": "object",
      "additionalProperties": false,
      "required": ["data", "mime_type"],
      "properties": {
        "data": {"type": "string", "contentEncoding": "base64"},
        "mime_type": {"type": "string", "enum": ["image/png", "image/jpeg", "image/webp"]},
        "name": {"type": "string", "maxLength": 120}
      },
      "x-batiyao-slot": {
        "type": "ImageRef",
        "label": {"en": "Your photo", "hi": "आपकी फ़ोटो"},
        "default": "profile_photo"
      }
    },
    "name": {
      "type": "string",
      "minLength": 1,
      "maxLength": 40,
      "x-batiyao-slot": {
        "type": "Prompt",
        "label": {"en": "Your name", "hi": "आपका नाम"},
        "default": "profile_name"
      }
    },
    "greeting": {
      "type": "string",
      "minLength": 1,
      "maxLength": 140,
      "x-batiyao-slot": {
        "type": "Prompt",
        "label": {"en": "Your wishes", "hi": "आपकी शुभकामनाएँ"},
        "default": {
          "en": "Wishing you joy, light and good health!",
          "hi": "आपको ढेर सारी खुशियाँ, रोशनी और अच्छी सेहत मिले!"
        }
      }
    }
  }
}`

const (
	maxNameRunes     = 40
	maxGreetingRunes = 140
	maxGreetingLines = 4
)

// ---------------------------------------------------------------------------
// The card (spec/v1/template.json), author type engine: no steps, layout, fee
// or audience (Batiyao writes audience).

type cardAuthor struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type cardOutput struct {
	MimeTypes  []string `json:"mime_types"`
	Width      int      `json:"width"`
	Height     int      `json:"height"`
	MaxSeconds int      `json:"max_seconds"`
}

// cardPlate is a cover or preview: a file this server serves as an MCP
// resource at batiyao-file://<tool>/<file> (Tool Spec 1.10). Batiyao asks
// the engine for it and checks its size, type and hash.
type cardPlate struct {
	File     string `json:"file"`
	MimeType string `json:"mime_type"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
}

// plate is one served file: its name on the card, type and bytes.
type plate struct {
	name, mime string
	data       []byte
}

func (p plate) card() cardPlate {
	sum := sha256.Sum256(p.data)
	return cardPlate{File: p.name, MimeType: p.mime, Bytes: len(p.data), SHA256: hex.EncodeToString(sum[:])}
}

func (p plate) uri() string { return "batiyao-file://" + toolName + "/" + p.name }

//go:embed testdata/plates/cover.jpg testdata/plates/preview.mp4
var builtinPlates embed.FS

type cardLayout struct {
	Format string `json:"format"`
	File   string `json:"file"`
}

// buildLayout is the same greeting as batiyao-layout/1 (Tool Spec 1.12),
// so the phone can make it itself: the clean frame as the background, then
// the photo, the name and the greeting where this tool draws them (see
// buildOverlay). The tool stays for when the phone can't.
func buildLayout() []byte {
	o := buildOverlay()
	layers := []map[string]any{}
	for i, ly := range o.Layers {
		l := map[string]any{}
		for k, v := range ly {
			l[k] = v
		}
		l["start_ms"], l["in"] = []int{350, 900, 1600}[i], []string{"pop", "fade", "fade"}[i]
		layers = append(layers, l)
	}
	b, _ := json.MarshalIndent(map[string]any{
		"format":     "batiyao-layout/1",
		"canvas":     map[string]int{"width": outW, "height": outH, "fps": fps, "duration_ms": frames * 1000 / fps, "still_at_ms": 3000},
		"background": map[string]string{"file": "background.jpg", "type": "picture"},
		"layers":     layers,
		"text_plain": map[string]string{"hi": "{greeting} {name}", "en": "{greeting} {name}"},
	}, "", "  ")
	return append(b, '\n')
}

// loadPlates reads the cover and preview: from dir (made by -plates), or
// the ones built in. The layout's package follows them: the layout, and
// the clean frame (the cover's picture) as its background.
func loadPlates(dir string) ([]plate, error) {
	var out []plate
	for _, p := range []plate{{name: "cover.jpg", mime: "image/jpeg"}, {name: "preview.mp4", mime: "video/mp4"}} {
		var err error
		if dir == "" {
			p.data, err = builtinPlates.ReadFile("testdata/plates/" + p.name)
		} else {
			p.data, err = os.ReadFile(filepath.Join(dir, p.name))
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if len(out[0].data) > 102400 || len(out[1].data) > 409600 {
		return nil, fmt.Errorf("the cover is at most 102400 bytes and the preview 409600; these are %d and %d", len(out[0].data), len(out[1].data))
	}
	out = append(out, plate{name: "layout.json", mime: "application/json", data: buildLayout()}, plate{name: "background.jpg", mime: "image/jpeg", data: out[0].data})
	return out, nil
}

// overlay (Tool Spec 1.9) tells the phone where this tool draws the
// person's photo and words, so it can place them over the cover and
// preview. The boxes are fractions of the 720x1280 frame at 3 s, the
// cover's moment, with a photo: the photo disc at 140,300 (440 across),
// then the name from y 800 and the greeting under it, between margins of
// 50 (see buildGraph, newLayout and textEvent).
type overlay struct {
	AtMS   int              `json:"at_ms"`
	Layers []map[string]any `json:"layers"`
}

func frac(px, of int) float64 { return math.Round(float64(px)/float64(of)*10000) / 10000 }

func box(x, y, w, h int) map[string]float64 {
	return map[string]float64{"x": frac(x, outW), "y": frac(y, outH), "w": frac(w, outW), "h": frac(h, outH)}
}

func buildOverlay() *overlay {
	return &overlay{AtMS: 3000, Layers: []map[string]any{
		{"type": "photo", "box": box(140, 300, 440, 440), "source": map[string]string{"slot": "photo"}, "when_missing": "hide", "cutout": "never", "frame": "circle"},
		{"type": "text", "box": box(50, 800, 620, 110), "text": "{name}", "font": "noto-sans-devanagari-bold", "min_px": 40, "max_px": 84, "max_lines": 2, "color": "#FFFFFF", "pad_top": 12, "scripts": []string{"Deva", "Latn"}, "when_missing": "hide"},
		{"type": "text", "box": box(50, 930, 620, 240), "text": "{greeting}", "font": "noto-sans-devanagari-regular", "min_px": 28, "max_px": 52, "max_lines": 4, "color": "#FFF4E6", "pad_top": 10, "scripts": []string{"Deva", "Latn"}, "when_missing": "hide"},
	}}
}

type cardMusic struct {
	Source string `json:"source"`
	Credit string `json:"credit,omitempty"`
}

type card struct {
	ID          string            `json:"id"`
	Version     int               `json:"version"`
	Author      cardAuthor        `json:"author"`
	Title       map[string]string `json:"title"`
	Description map[string]string `json:"description"`
	Language    string            `json:"language"`
	Slots       json.RawMessage   `json:"slots"`
	Output      cardOutput        `json:"output"`
	Cover       cardPlate         `json:"cover"`
	Preview     cardPlate         `json:"preview"`
	Layout      *cardLayout       `json:"layout,omitempty"`
	Package     []cardPlate       `json:"package,omitempty"`
	Overlay     *overlay          `json:"overlay,omitempty"`
	Music       cardMusic         `json:"music"`
}

func compactSlots() json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(slotsJSON)); err != nil {
		panic("slotsJSON: " + err.Error())
	}
	return json.RawMessage(b.Bytes())
}

func buildCard(cfg *config) card {
	return card{
		ID:      templateID,
		Version: cfg.cardVersion,
		Author:  cardAuthor{Type: "engine", Name: cfg.author},
		Title: map[string]string{
			"en": "Greeting with your photo",
			"hi": "आपकी फ़ोटो के साथ शुभकामना",
		},
		Description: map[string]string{
			"en": "A short greeting video with your photo, your name and your own words. Test template, no AI.",
			"hi": "आपकी फ़ोटो, आपके नाम और आपके शब्दों के साथ एक छोटा शुभकामना वीडियो। परीक्षण टेम्पलेट, AI नहीं।",
		},
		Language: "hi",
		Slots:    compactSlots(),
		Output: cardOutput{
			MimeTypes:  []string{"video/mp4"},
			Width:      outW,
			Height:     outH,
			MaxSeconds: maxSeconds,
		},
		Cover:   cfg.plates[0].card(),
		Preview: cfg.plates[1].card(),
		Layout:  &cardLayout{Format: "batiyao-layout/1", File: "layout.json"},
		Package: []cardPlate{cfg.plates[2].card(), cfg.plates[3].card()},
		Overlay: buildOverlay(),
		Music:   cardMusic{Source: "none"},
	}
}

func buildTool(cfg *config) map[string]any {
	return map[string]any{
		"name":        toolName,
		"title":       "Reference greeting (test tool, no AI)",
		"description": "TEST TOOL, no AI model: a 5-second greeting video drawn with ffmpeg from your photo, your name and your words.",
		"inputSchema": compactSlots(),
		"_meta": map[string]any{
			"batiyao/kind":     "template",
			"batiyao/model":    templateID,
			"batiyao/host":     "local",
			"batiyao/template": buildCard(cfg),
		},
	}
}

// ---------------------------------------------------------------------------
// Configuration: flags, with TPLREF_* environment variables as defaults.

type config struct {
	ffmpeg, ffprobe, fcList, fcScan string
	fontFamily, fontsDir            string
	workRoot                        string
	timeout                         time.Duration
	parallel                        int
	maxLine                         int
	quiet                           bool

	author      string
	cardVersion int
	plates      []plate // the cover and the preview, served as resources

	encoder string // chosen at startup: libx264 or h264_videotoolbox
}

func envOr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

var logger = log.New(os.Stderr, "templatemcp: ", log.LstdFlags)

func logf(cfg *config, format string, a ...any) {
	if cfg == nil || !cfg.quiet {
		logger.Printf(format, a...)
	}
}

// ---------------------------------------------------------------------------
// Errors in the documented codes (MCP-INTERFACE.md section 5).

type toolError struct {
	Code string
	Msg  string
}

func (e *toolError) Error() string { return e.Code + ": " + e.Msg }

func terr(code, msg string) *toolError { return &toolError{Code: code, Msg: msg} }

// errCancelled marks a call the engine cancelled: it gets no answer.
var errCancelled = errors.New("cancelled")

// ---------------------------------------------------------------------------
// Inputs.

type callInputs struct {
	photo     []byte
	photoMime string
	name      string // cleaned; "" when left out
	greeting  string // cleaned; "" when left out; may hold '\n'
}

var slotKeys = map[string]bool{"photo": true, "name": true, "greeting": true}
var slotKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func parseArgs(raw json.RawMessage) (*callInputs, *toolError) {
	in := &callInputs{}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return in, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, terr("INVALID_INPUT", "The arguments must be an object of this template's slots.")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !slotKeys[k] {
			if slotKeyPattern.MatchString(k) {
				return nil, terr("INVALID_INPUT", fmt.Sprintf("%q is not one of this template's slots (photo, name, greeting).", k))
			}
			return nil, terr("INVALID_INPUT", "An argument is not one of this template's slots (photo, name, greeting).")
		}
	}
	if v, ok := m["name"]; ok {
		s, e := stringSlot(v, "name", maxNameRunes)
		if e != nil {
			return nil, e
		}
		in.name = cleanText(s, false)
	}
	if v, ok := m["greeting"]; ok {
		s, e := stringSlot(v, "greeting", maxGreetingRunes)
		if e != nil {
			return nil, e
		}
		in.greeting = cleanText(s, true)
	}
	if v, ok := m["photo"]; ok {
		data, mime, e := fileSlot(v)
		if e != nil {
			return nil, e
		}
		in.photo, in.photoMime = data, mime
	}
	return in, nil
}

func stringSlot(v json.RawMessage, key string, maxRunes int) (string, *toolError) {
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", terr("INVALID_INPUT", fmt.Sprintf("The %s must be text.", key))
	}
	if n := utf8.RuneCountInString(s); n < 1 || n > maxRunes {
		return "", terr("INVALID_INPUT", fmt.Sprintf("The %s must be 1 to %d characters.", key, maxRunes))
	}
	if !utf8.ValidString(s) {
		return "", terr("INVALID_INPUT", fmt.Sprintf("The %s is not valid text.", key))
	}
	return s, nil
}

var photoMimes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true}

func fileSlot(v json.RawMessage) ([]byte, string, *toolError) {
	var f map[string]json.RawMessage
	if err := json.Unmarshal(v, &f); err != nil || f == nil {
		return nil, "", terr("INVALID_INPUT", "The photo must be a file: {data, mime_type, name}.")
	}
	for k := range f {
		if k != "data" && k != "mime_type" && k != "name" {
			return nil, "", terr("INVALID_INPUT", "The photo has a field other than data, mime_type and name.")
		}
	}
	var data, mime string
	if err := json.Unmarshal(f["data"], &data); err != nil || f["data"] == nil {
		return nil, "", terr("INVALID_INPUT", "The photo's data is missing or not text.")
	}
	if err := json.Unmarshal(f["mime_type"], &mime); err != nil || f["mime_type"] == nil {
		return nil, "", terr("INVALID_INPUT", "The photo's mime_type is missing or not text.")
	}
	if !photoMimes[mime] {
		return nil, "", terr("INVALID_INPUT", "The photo must be image/png, image/jpeg or image/webp.")
	}
	if nv, ok := f["name"]; ok {
		var name string
		if err := json.Unmarshal(nv, &name); err != nil {
			return nil, "", terr("INVALID_INPUT", "The photo's name must be text.")
		}
		if utf8.RuneCountInString(name) > 120 {
			return nil, "", terr("INVALID_INPUT", "The photo's name is longer than 120 characters.")
		}
		// The file name is never used or logged.
	}
	if len(data)/4*3 > maxPhotoRaw+3 {
		return nil, "", terr("TOO_LARGE", "The photo is larger than 100 MB.")
	}
	b, err := decodeBase64(data)
	if err != nil || len(b) == 0 {
		return nil, "", terr("INVALID_INPUT", "The photo's data is not valid base64.")
	}
	if len(b) > maxPhotoRaw {
		return nil, "", terr("TOO_LARGE", "The photo is larger than 100 MB.")
	}
	if sniff(b) != mime {
		return nil, "", terr("INVALID_INPUT", "The photo's bytes are not the "+mime+" it says it is.")
	}
	return b, mime, nil
}

func decodeBase64(s string) ([]byte, error) {
	if strings.ContainsAny(s, " \t\r\n") {
		s = strings.Map(func(r rune) rune {
			if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, s)
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func sniff(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// cleanText tidies the person's words for drawing: control characters out,
// emoji out (no font here can draw colour emoji), spaces collapsed. Words that
// end up empty count as left out.
func cleanText(s string, multiline bool) string {
	rs := []rune(strings.ReplaceAll(s, "\r\n", "\n"))
	drop := make([]bool, len(rs))
	for i, r := range rs {
		switch {
		case r == '\u2028' || r == '\u2029' || r == '\r':
			rs[i] = '\n'
		case r == '\t':
			rs[i] = ' '
		case r == '\n':
		case unicode.IsControl(r):
			drop[i] = true
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069: // bidi embeddings and isolates
			drop[i] = true
		case isEmoji(r):
			drop[i] = true
		}
	}
	// A zero-width joiner next to a dropped emoji goes too (ZWJ sequences);
	// ZWJ and ZWNJ inside Indic words stay.
	for i, r := range rs {
		if r == '\u200D' && ((i > 0 && drop[i-1] && isEmoji(rs[i-1])) || (i+1 < len(rs) && isEmoji(rs[i+1]))) {
			drop[i] = true
		}
	}
	var b strings.Builder
	for i, r := range rs {
		if !drop[i] {
			b.WriteRune(r)
		}
	}
	lines := strings.Split(b.String(), "\n")
	var out []string
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if ln != "" {
			out = append(out, ln)
		}
	}
	if !multiline {
		return strings.Join(out, " ")
	}
	if len(out) > maxGreetingLines {
		out = append(out[:maxGreetingLines-1], strings.Join(out[maxGreetingLines-1:], " "))
	}
	return strings.Join(out, "\n")
}

func isEmoji(r rune) bool {
	switch {
	case r >= 0x1F000 && r <= 0x1FAFF: // pictographs, emoticons, flags, skin tones
		return true
	case r == 0xFE0F || r == 0xFE0E || r == 0x20E3: // presentation selectors, keycap
		return true
	case r >= 0xE0020 && r <= 0xE007F: // tag sequences
		return true
	}
	return false
}

// isSymbol reports a decorative character that may be dropped when no font on
// this machine can draw it (a letter that can't be drawn is UNSUPPORTED
// instead: better to refuse than to draw part of a name).
func isSymbol(r rune) bool {
	return unicode.In(r, unicode.So, unicode.Sm, unicode.Sk, unicode.Co) || (r >= 0x2190 && r <= 0x2BFF)
}

// ---------------------------------------------------------------------------
// Rendering with ffmpeg. People's words go to ffmpeg only inside a per-call
// ASS file (rendered by libass through the `ass` filter), never on a command
// line; see README.md for why not drawtext.

type layout struct {
	withPhoto   bool
	placeholder bool // plates: an empty photo spot, no photo
	name        string
	greeting    string
	nameSize    int
	greetSize   int
	textTop     int
	textBottom  int
}

func newLayout(withPhoto bool) layout {
	l := layout{withPhoto: withPhoto, nameSize: 84, greetSize: 52, textBottom: 1170}
	if withPhoto {
		l.textTop = 800 // under the photo (photo spans y 300..740)
	} else {
		l.textTop = 700 // under the emblem (emblem spans y 280..660)
	}
	return l
}

var assEscaper = strings.NewReplacer(
	`\`, "\\\u2060", // a word joiner after each backslash: no \N, \h or \t from people's words
	`{`, `\{`, // libass's escapes for literal braces: no override blocks
	`}`, `\}`,
	"\n", `\N`,
)

func assText(s string) string { return assEscaper.Replace(s) }

// textEvent gives the style and text of the one event that holds the
// person's name and words, stacked: name, a small gap, then the greeting.
func textEvent(name, greeting string, top int, still bool) (style, text string) {
	pos := fmt.Sprintf(`\move(360,%d,360,%d,900,1600)`, top+30, top)
	nameIn := `\alpha&HFF&\t(900,1500,\alpha&H00&)`
	greetIn := `\alpha&HFF&\t(1600,2300,\alpha&H00&)`
	if name == "" {
		greetIn = `\alpha&HFF&\t(1000,1700,\alpha&H00&)`
	}
	if still {
		pos = fmt.Sprintf(`\pos(360,%d)`, top)
		nameIn, greetIn = "", ""
	}
	switch {
	case name != "" && greeting != "":
		return "Name", fmt.Sprintf(`{\an8%s%s}%s\N{\fs18}\h\N{\rGreeting%s}%s`, pos, nameIn, assText(name), greetIn, assText(greeting))
	case name != "":
		return "Name", fmt.Sprintf(`{\an8%s%s}%s`, pos, nameIn, assText(name))
	default:
		return "Greeting", fmt.Sprintf(`{\an8%s%s}%s`, pos, greetIn, assText(greeting))
	}
}

// assDoc writes the ASS script. With measure set it holds only the person's
// words, still, as three one-second events for the measuring pass: the name
// alone (frame 0), the greeting alone (frame 1) and both (frame 2).
func assDoc(family string, l layout, measure bool) string {
	var b strings.Builder
	b.WriteString("[Script Info]\nScriptType: v4.00+\nPlayResX: 720\nPlayResY: 1280\nWrapStyle: 0\nScaledBorderAndShadow: yes\nYCbCr Matrix: None\n\n")
	b.WriteString("[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	// Spacing stays 0: letter spacing breaks Devanagari shaping in libass.
	fmt.Fprintf(&b, "Style: Heading,%s,78,&H0070D2FF,&H0070D2FF,&H60200818,&H90000000,-1,0,0,0,100,100,0,0,1,1.5,3,5,40,40,0,1\n", family)
	fmt.Fprintf(&b, "Style: Name,%s,%d,&H00FFFFFF,&H00FFFFFF,&H70200818,&H90000000,-1,0,0,0,100,100,0,0,1,2,3,8,50,50,0,1\n", family, l.nameSize)
	fmt.Fprintf(&b, "Style: Greeting,%s,%d,&H00E6F4FF,&H00E6F4FF,&H70200818,&H90000000,0,0,0,0,100,100,0,0,1,1.6,2,8,50,50,0,1\n", family, l.greetSize)
	b.WriteString("\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	if measure {
		spans := []string{"0:00:00.00,0:00:01.00", "0:00:01.00,0:00:02.00", "0:00:02.00,0:00:03.00"}
		parts := [][2]string{{l.name, ""}, {"", l.greeting}, {l.name, l.greeting}}
		for i, p := range parts {
			if p[0] == "" && p[1] == "" {
				continue
			}
			style, text := textEvent(p[0], p[1], l.textTop, true)
			fmt.Fprintf(&b, "Dialogue: 3,%s,%s,,0,0,0,,%s\n", spans[i], style, text)
		}
		return b.String()
	}
	const span = "0:00:00.00,0:00:05.00"
	fmt.Fprintf(&b, "Dialogue: 2,%s,Heading,,0,0,0,,{\\an5\\pos(360,150)\\fad(600,0)\\fscx85\\fscy85\\t(150,900,\\fscx100\\fscy100)}%s\n", span, assText(headingText))
	if l.name != "" || l.greeting != "" {
		style, text := textEvent(l.name, l.greeting, l.textTop, false)
		fmt.Fprintf(&b, "Dialogue: 3,%s,%s,,0,0,0,,%s\n", span, style, text)
	}
	return b.String()
}

// Paths that go into a filter graph must need no escaping.
var safeGraphPath = regexp.MustCompile(`^[A-Za-z0-9/._+-]+$`)

func assFilter(cfg *config, path string) string {
	f := "ass=filename=" + path + ":shaping=complex"
	if cfg.fontsDir != "" {
		f += ":fontsdir=" + cfg.fontsDir
	}
	return f
}

// Sprites, drawn once with geq and looped for the whole video.
const (
	bokehAlpha  = `120*pow(clip(1-hypot(X-47.5,Y-47.5)/48,0,1),1.5)`
	ringAlpha   = `st(0,hypot(X-259.5,Y-259.5));max(255*clip(ld(0)-221,0,1)*clip(237-ld(0),0,1),110*pow(clip((262-ld(0))/25,0,1),2)*gte(ld(0),236))`
	maskLum     = `255*clip(220-hypot(X-219.5,Y-219.5),0,1)`
	discAlpha   = `52*clip(220-hypot(X-219.5,Y-219.5),0,1)`
	emblemAlpha = `st(0,hypot(X-189.5,Y-189.5));st(1,atan2(Y-189.5,X-189.5));255*max(0.85*clip(150+28*abs(cos(4*ld(1)))-ld(0),0,1)*clip(ld(0)-112,0,1),max(clip(ld(0)-92,0,1)*clip(100-ld(0),0,1),clip(70-ld(0),0,1)))`
	emblemG     = `200+45*clip((120-hypot(X-189.5,Y-189.5))/120,0,1)`
	emblemB     = `110+100*clip((120-hypot(X-189.5,Y-189.5))/120,0,1)`
)

type particle struct {
	size          int
	x, amp, freq  float64
	speed, offset float64
}

var particles = []particle{
	{96, 70, 26, 0.9, 95, 0},
	{72, 560, 20, 1.2, 120, 420},
	{110, 250, 30, 0.7, 80, 820},
	{64, 470, 18, 1.4, 140, 1180},
	{84, 620, 22, 1.0, 105, 260},
	{56, 150, 16, 1.6, 130, 1000},
}

func sprite(size string, rgbaExpr string, fadeStart float64) string {
	return fmt.Sprintf("color=c=black@0:s=%s:r=%d:d=0.04,format=rgba,geq=%s,loop=loop=%d:size=1:start=0,setpts=N/(%d*TB),fade=t=in:st=%g:d=0.6:alpha=1",
		size, fps, rgbaExpr, frames-1, fps, fadeStart)
}

// buildGraph returns the ffmpeg inputs and the filter graph for one video.
func buildGraph(cfg *config, l layout, photoPath, assPath string) ([]string, string) {
	inputs := []string{"-f", "lavfi", "-i", fmt.Sprintf(
		"gradients=s=%dx%d:r=%d:d=%g:n=3:c0=0x2A0B3F:c1=0x8C1D5B:c2=0xF08A2C:x0=0:y0=0:x1=%d:y1=%d:speed=0.012:seed=7",
		outW, outH, fps, seconds, outW, outH)}
	if photoPath != "" {
		inputs = append(inputs, "-i", photoPath)
	}
	var g []string
	g = append(g, "[0:v]format=rgba[v0]")

	labels := ""
	for i := range particles {
		labels += fmt.Sprintf("[k%d]", i)
	}
	g = append(g, fmt.Sprintf("color=c=black@0:s=96x96:r=%d:d=0.04,format=rgba,geq=r=255:g=236:b=204:a='%s',loop=loop=%d:size=1:start=0,setpts=N/(%d*TB),split=%d%s",
		fps, bokehAlpha, frames-1, fps, len(particles), labels))
	cur := "v0"
	n := 0
	next := func() string { n++; return fmt.Sprintf("v%d", n) }
	for i, p := range particles {
		g = append(g, fmt.Sprintf("[k%d]scale=%d:%d[ks%d]", i, p.size, p.size, i))
		out := next()
		g = append(g, fmt.Sprintf("[%s][ks%d]overlay=x='%g+%g*sin(%g*t)':y='1290-mod(%g*t+%g,1480)'[%s]",
			cur, i, p.x, p.amp, p.freq, p.speed, p.offset, out))
		cur = out
	}

	slide := "40*clip((0.95-t)/0.6,0,1)"
	if l.withPhoto || l.placeholder {
		g = append(g, sprite("520x520", fmt.Sprintf("r=255:g=222:b=150:a='%s'", ringAlpha), 0.35)+"[ring]")
		out := next()
		g = append(g, fmt.Sprintf("[%s][ring]overlay=x=100:y='260+%s'[%s]", cur, slide, out))
		cur = out
		if l.withPhoto {
			g = append(g,
				"[1:v]trim=end_frame=1,scale=440:440:force_original_aspect_ratio=increase:flags=lanczos,crop=440:440,setsar=1,format=rgba[phs]",
				fmt.Sprintf("color=c=black:s=440x440:r=%d:d=0.04,format=gray,geq=lum='%s'[pm]", fps, maskLum),
				fmt.Sprintf("[phs][pm]alphamerge,loop=loop=%d:size=1:start=0,setpts=N/(%d*TB),fade=t=in:st=0.35:d=0.6:alpha=1[ph]", frames-1, fps))
		} else {
			g = append(g, sprite("440x440", fmt.Sprintf("r=255:g=255:b=255:a='%s'", discAlpha), 0.35)+"[ph]")
		}
		out = next()
		g = append(g, fmt.Sprintf("[%s][ph]overlay=x=140:y='300+%s'[%s]", cur, slide, out))
		cur = out
	} else {
		g = append(g, fmt.Sprintf("color=c=black@0:s=380x380:r=%d:d=0.04,format=rgba,geq=r=255:g='%s':b='%s':a='%s',loop=loop=%d:size=1:start=0,setpts=N/(%d*TB),rotate=a='0.3*t':c=black@0:ow=380:oh=380,fade=t=in:st=0.3:d=0.8:alpha=1[emb]",
			fps, emblemG, emblemB, emblemAlpha, frames-1, fps))
		out := next()
		g = append(g, fmt.Sprintf("[%s][emb]overlay=x=170:y=280[%s]", cur, out))
		cur = out
	}

	g = append(g, fmt.Sprintf("[%s]%s,drawbox=x=210:y=1213:w=110:h=3:color=0xFFD27A@0.85:t=fill,drawbox=x=400:y=1213:w=110:h=3:color=0xFFD27A@0.85:t=fill,drawbox=x=353:y=1207:w=14:h=14:color=0xFFD27A@0.95:t=fill,format=yuv420p[out]",
		cur, assFilter(cfg, assPath)))
	return inputs, strings.Join(g, ";")
}

func encodeArgs(cfg *config) []string {
	if cfg.encoder == "h264_videotoolbox" {
		return []string{"-c:v", "h264_videotoolbox", "-b:v", "4M", "-profile:v", "high", "-pix_fmt", "yuv420p"}
	}
	return []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "20", "-profile:v", "high", "-pix_fmt", "yuv420p"}
}

type runResult struct {
	stdout, stderr []byte
}

func run(ctx context.Context, name string, args ...string) (runResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	return runResult{so.Bytes(), se.Bytes()}, err
}

// ctxErr turns a context ending into the documented code, or nil.
func ctxErr(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return terr("TIMEOUT", "Making the video took too long.")
	case context.Canceled:
		return errCancelled
	}
	return nil
}

// tail gives the last lines of ffmpeg's messages for this machine's log, with
// any line about glyphs (which names the person's characters) left out.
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

type bbox struct{ x1, x2, y1, y2 int }

var (
	bboxRe    = regexp.MustCompile(`n:(\d+) .*?x1:(-?\d+) x2:(-?\d+) y1:(-?\d+) y2:(-?\d+)`)
	missingRe = regexp.MustCompile(`failed to find any fallback with glyph 0x([0-9A-Fa-f]+)`)
)

// measure draws the person's words alone on black (name, greeting, both: one
// frame each) and returns where the ink landed in each, and any character no
// font here could draw.
func measure(ctx context.Context, cfg *config, family string, l layout, dir string) (map[int]bbox, []rune, error) {
	path := filepath.Join(dir, "measure.ass")
	if err := os.WriteFile(path, []byte(assDoc(family, l, true)), 0o600); err != nil {
		return nil, nil, err
	}
	res, err := run(ctx, cfg.ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "info",
		"-f", "lavfi", "-i", fmt.Sprintf("color=c=black:s=%dx%d:r=1:d=3", outW, outH),
		"-vf", assFilter(cfg, path)+",bbox=min_val=24", "-frames:v", "3", "-f", "null", "-")
	if e := ctxErr(ctx); e != nil {
		return nil, nil, e
	}
	if err != nil {
		return nil, nil, fmt.Errorf("measure: %v: %s", err, tail(res.stderr))
	}
	var missing []rune
	seen := map[rune]bool{}
	for _, m := range missingRe.FindAllStringSubmatch(string(res.stderr), -1) {
		if v, err := strconv.ParseUint(m[1], 16, 32); err == nil && !seen[rune(v)] {
			seen[rune(v)] = true
			missing = append(missing, rune(v))
		}
	}
	boxes := map[int]bbox{}
	for _, m := range bboxRe.FindAllStringSubmatch(string(res.stderr), -1) {
		a := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
		boxes[a(1)] = bbox{a(2), a(3), a(4), a(5)}
	}
	return boxes, missing, nil
}

func dropRunes(s string, bad map[rune]bool) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if bad[r] {
			return -1
		}
		return r
	}, s)), " ")
}

// hardWrap breaks words too long for a line (libass breaks only at spaces)
// into pieces on lines of their own. scale is how much of the widest line
// fits; a piece never starts with a combining mark or follows a virama or a
// joiner, so no Indic cluster is split.
func hardWrap(s string, scale float64) string {
	longest := 0
	for _, w := range strings.Fields(s) {
		if n := utf8.RuneCountInString(w); n > longest {
			longest = n
		}
	}
	limit := int(float64(longest) * scale * 0.92)
	if limit < 4 {
		limit = 4
	}
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		words := strings.Fields(ln)
		for j, w := range words {
			rs := []rune(w)
			if len(rs) <= limit {
				continue
			}
			k := (len(rs) + limit - 1) / limit // pieces of about equal length
			size := (len(rs) + k - 1) / k
			var pieces []string
			start := 0
			for start < len(rs) {
				end := start + size
				if end >= len(rs) {
					pieces = append(pieces, string(rs[start:]))
					break
				}
				for end > start+1 && !breakOK(rs, end) {
					end--
				}
				if end == start+1 && !breakOK(rs, end) {
					end = start + size // no safe point: cut anyway
				}
				pieces = append(pieces, string(rs[start:end]))
				start = end
			}
			words[j] = strings.Join(pieces, "\n")
		}
		lines[i] = strings.Join(words, " ")
	}
	return strings.Join(lines, "\n")
}

// breakOK reports whether a line may break before rs[i].
func breakOK(rs []rune, i int) bool {
	if unicode.In(rs[i], unicode.Mn, unicode.Mc, unicode.Me) || rs[i] == '\u200C' || rs[i] == '\u200D' {
		return false
	}
	p := rs[i-1]
	if p == '\u200C' || p == '\u200D' {
		return false
	}
	switch p { // viramas of the Indic scripts
	case 0x094D, 0x09CD, 0x0A4D, 0x0ACD, 0x0B4D, 0x0BCD, 0x0C4D, 0x0CCD, 0x0D4D, 0x0DCA:
		return false
	}
	return true
}

// fit measures the words and shrinks them until they sit inside the frame:
// a name or greeting too wide (one long word) shrinks on its own; the two
// together too tall shrink together.
func fit(ctx context.Context, cfg *config, family string, l *layout, dir string) error {
	const left, right = 24, outW - 24
	const minName, minGreet = 28, 24
	for i := 0; i < 10; i++ {
		if l.name == "" && l.greeting == "" {
			return nil
		}
		boxes, missing, err := measure(ctx, cfg, family, *l, dir)
		if err != nil {
			return err
		}
		if len(missing) > 0 {
			bad := map[rune]bool{}
			for _, r := range missing {
				if !isSymbol(r) {
					return terr("UNSUPPORTED", "This template can't draw some of the letters in the words (no font for that script on this machine).")
				}
				bad[r] = true
			}
			l.name = dropRunes(l.name, bad)
			g := strings.Split(l.greeting, "\n")
			var kept []string
			for _, ln := range g {
				if ln = dropRunes(ln, bad); ln != "" {
					kept = append(kept, ln)
				}
			}
			l.greeting = strings.Join(kept, "\n")
			continue
		}
		ns, gs := l.nameSize, l.greetSize
		nb, nok := boxes[0]
		gb, gok := boxes[1]
		both, bok := boxes[2]
		tooWide := func(b bbox, ok bool) bool { return ok && (b.x1 < left || b.x2 > right) }
		widthScale := func(b bbox) float64 { return 0.97 * float64(right-left) / float64(b.x2-b.x1+1) }
		wrapped := false
		if tooWide(nb, nok) {
			if ns > minName {
				ns = int(float64(ns) * widthScale(nb))
			} else {
				l.name, wrapped = hardWrap(l.name, widthScale(nb)), true
			}
		}
		if tooWide(gb, gok) {
			if gs > minGreet {
				gs = int(float64(gs) * widthScale(gb))
			} else {
				l.greeting, wrapped = hardWrap(l.greeting, widthScale(gb)), true
			}
		}
		if wrapped {
			continue
		}
		if ns == l.nameSize && gs == l.greetSize && bok && both.y2 > l.textBottom {
			s := 0.97 * float64(l.textBottom-l.textTop) / float64(both.y2-l.textTop)
			ns, gs = int(float64(ns)*s), int(float64(gs)*s)
		}
		if ns < minName {
			ns = minName
		}
		if gs < minGreet {
			gs = minGreet
		}
		if ns == l.nameSize && gs == l.greetSize {
			if !bok || (both.x1 >= left && both.x2 <= right && both.y2 <= l.textBottom) {
				return nil
			}
			return terr("INVALID_INPUT", "The words are too long to fit this template.")
		}
		l.nameSize, l.greetSize = ns, gs
	}
	return terr("INVALID_INPUT", "The words are too long to fit this template.")
}

type probeOut struct {
	Streams []struct {
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		PixFmt    string `json:"pix_fmt"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func probe(ctx context.Context, cfg *config, path string) (probeOut, error) {
	var p probeOut
	res, err := run(ctx, cfg.ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,width,height,pix_fmt:format=duration", "-of", "json", path)
	if e := ctxErr(ctx); e != nil {
		return p, e
	}
	if err != nil {
		return p, fmt.Errorf("ffprobe: %v: %s", err, tail(res.stderr))
	}
	if err := json.Unmarshal(res.stdout, &p); err != nil {
		return p, fmt.Errorf("ffprobe output: %v", err)
	}
	return p, nil
}

var photoExt = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
var photoCodec = map[string]string{"image/png": "png", "image/jpeg": "mjpeg", "image/webp": "webp"}

// render makes one video in its own temporary folder, removed before it
// returns, and gives back the MP4's bytes.
func render(ctx context.Context, cfg *config, family string, in *callInputs) ([]byte, error) {
	dir, err := os.MkdirTemp(cfg.workRoot, "batiyao-tplref-")
	if err != nil {
		return nil, fmt.Errorf("temp folder: %v", err)
	}
	defer os.RemoveAll(dir)
	if !safeGraphPath.MatchString(dir) {
		return nil, fmt.Errorf("work folder %q needs escaping in a filter graph; pass -workdir", dir)
	}

	l := newLayout(in.photo != nil)
	l.name, l.greeting = in.name, in.greeting

	photoPath := ""
	if in.photo != nil {
		photoPath = filepath.Join(dir, "photo"+photoExt[in.photoMime])
		if err := os.WriteFile(photoPath, in.photo, 0o600); err != nil {
			return nil, fmt.Errorf("write photo: %v", err)
		}
		p, err := probe(ctx, cfg, photoPath)
		if err != nil {
			var te *toolError
			if errors.As(err, &te) || errors.Is(err, errCancelled) {
				return nil, err
			}
			return nil, terr("INVALID_INPUT", "The photo can't be read as a picture.")
		}
		if len(p.Streams) == 0 || p.Streams[0].Width == 0 || p.Streams[0].Height == 0 {
			return nil, terr("INVALID_INPUT", "The photo can't be read as a picture (animated pictures aren't taken).")
		}
		s := p.Streams[0]
		if s.CodecName != photoCodec[in.photoMime] {
			return nil, terr("INVALID_INPUT", "The photo's bytes are not the "+in.photoMime+" it says it is.")
		}
		if s.Width < 16 || s.Height < 16 {
			return nil, terr("INVALID_INPUT", "The photo is too small (under 16 pixels on a side).")
		}
		if s.Width > 20000 || s.Height > 20000 || s.Width*s.Height > 80_000_000 {
			return nil, terr("TOO_LARGE", "The photo has too many pixels (over 80 megapixels).")
		}
	}

	if err := fit(ctx, cfg, family, &l, dir); err != nil {
		return nil, err
	}

	assPath := filepath.Join(dir, "words.ass")
	if err := os.WriteFile(assPath, []byte(assDoc(family, l, false)), 0o600); err != nil {
		return nil, fmt.Errorf("write words: %v", err)
	}
	out := filepath.Join(dir, "greeting.mp4")
	inputs, graph := buildGraph(cfg, l, photoPath, assPath)
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}
	args = append(args, inputs...)
	args = append(args, "-filter_complex", graph, "-map", "[out]", "-frames:v", strconv.Itoa(frames), "-r", strconv.Itoa(fps))
	args = append(args, encodeArgs(cfg)...)
	args = append(args, "-an", "-map_metadata", "-1", "-movflags", "+faststart", "-f", "mp4", out)
	res, err := run(ctx, cfg.ffmpeg, args...)
	if e := ctxErr(ctx); e != nil {
		return nil, e
	}
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: %v: %s", err, tail(res.stderr))
	}

	// Check our own result the way Batiyao will: size, codec, length.
	p, err := probe(ctx, cfg, out)
	if err != nil {
		return nil, err
	}
	if len(p.Streams) != 1 || p.Streams[0].Width != outW || p.Streams[0].Height != outH || p.Streams[0].CodecName != "h264" {
		return nil, fmt.Errorf("self-check: unexpected video stream %+v", p.Streams)
	}
	if d, err := strconv.ParseFloat(p.Format.Duration, 64); err != nil || d <= 0 || d > maxSeconds {
		return nil, fmt.Errorf("self-check: duration %q", p.Format.Duration)
	}
	return os.ReadFile(out)
}

// ---------------------------------------------------------------------------
// Plates: the clean cover and preview a real supplier hosts at https URLs.

func renderPlates(ctx context.Context, cfg *config, family, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(cfg.workRoot, "batiyao-tplref-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	l := newLayout(false)
	l.placeholder = true
	assPath := filepath.Join(dir, "words.ass")
	if err := os.WriteFile(assPath, []byte(assDoc(family, l, false)), 0o600); err != nil {
		return err
	}
	master := filepath.Join(dir, "master.mp4")
	inputs, graph := buildGraph(cfg, l, "", assPath)
	args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}, inputs...)
	args = append(args, "-filter_complex", graph, "-map", "[out]", "-frames:v", strconv.Itoa(frames))
	args = append(args, "-c:v", "libx264", "-preset", "slow", "-crf", "16", "-pix_fmt", "yuv420p", "-an", master)
	if res, err := run(ctx, cfg.ffmpeg, args...); err != nil {
		return fmt.Errorf("ffmpeg: %v: %s", err, tail(res.stderr))
	}
	cover := filepath.Join(outDir, "cover.jpg")
	var coverSize int64
	for q := 3; q <= 31; q++ {
		if res, err := run(ctx, cfg.ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-y", "-ss", "3", "-i", master,
			"-frames:v", "1", "-q:v", strconv.Itoa(q), "-update", "1", cover); err != nil {
			return fmt.Errorf("cover: %v: %s", err, tail(res.stderr))
		}
		st, err := os.Stat(cover)
		if err != nil {
			return err
		}
		if coverSize = st.Size(); coverSize <= 102400 {
			break
		}
	}
	preview := filepath.Join(outDir, "preview.mp4")
	var previewSize int64
	for crf := 26; crf <= 44; crf += 2 {
		if res, err := run(ctx, cfg.ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-y", "-ss", "1", "-t", "4", "-i", master,
			"-vf", "scale=360:640:flags=lanczos", "-c:v", "libx264", "-preset", "slow", "-crf", strconv.Itoa(crf), "-pix_fmt", "yuv420p",
			"-an", "-movflags", "+faststart", preview); err != nil {
			return fmt.Errorf("preview: %v: %s", err, tail(res.stderr))
		}
		st, err := os.Stat(preview)
		if err != nil {
			return err
		}
		if previewSize = st.Size(); previewSize <= 409600 {
			break
		}
	}
	fmt.Printf("%s %d bytes\n%s %d bytes\n\nHost both at https URLs, then run the server with:\n  -cover-url https://.../cover.jpg -cover-bytes %d -preview-url https://.../preview.mp4 -preview-bytes %d\n",
		cover, coverSize, preview, previewSize, coverSize, previewSize)
	return nil
}

// ---------------------------------------------------------------------------
// Startup checks: ffmpeg's pieces and a font family that draws Devanagari.

var preferredFamilies = []string{
	"Noto Sans Devanagari", "Noto Sans", "Mukta", "Hind", "Kohinoor Devanagari", "Poppins",
	"Baloo 2", "Lohit Devanagari", "Gargi", "Tiro Devanagari Hindi", "Arial Unicode MS",
}

func pickFamily(cfg *config) (string, error) {
	if cfg.fontFamily != "" {
		return cfg.fontFamily, nil
	}
	var out []byte
	var err error
	if cfg.fontsDir != "" {
		var res runResult
		res, err = run(context.Background(), cfg.fcScan, "--format", "%{family[0]}\n", cfg.fontsDir)
		out = res.stdout
	} else {
		var res runResult
		res, err = run(context.Background(), cfg.fcList, "--format", "%{family[0]}\n", ":lang=hi:charset=41-5a 61-7a")
		out = res.stdout
		if err == nil && len(bytes.TrimSpace(out)) == 0 {
			res, err = run(context.Background(), cfg.fcList, "--format", "%{family[0]}\n", ":lang=hi")
			out = res.stdout
		}
	}
	if err != nil {
		return "", fmt.Errorf("finding a font with fontconfig failed (%v); pass -font-family NAME (and -fonts-dir DIR)", err)
	}
	set := map[string]bool{}
	var all []string
	for _, f := range strings.Split(string(out), "\n") {
		f = strings.TrimSpace(f)
		if f == "" || strings.HasPrefix(f, ".") || strings.ContainsAny(f, ",{}\\") || set[f] {
			continue
		}
		set[f] = true
		all = append(all, f)
	}
	for _, p := range preferredFamilies {
		if set[p] {
			return p, nil
		}
	}
	if len(all) == 0 {
		return "", errors.New("no font that draws Hindi (Devanagari) was found; install one (e.g. Noto Sans Devanagari) or pass -font-family NAME / -fonts-dir DIR")
	}
	sort.Strings(all)
	return all[0], nil
}

func startupChecks(cfg *config) (string, error) {
	var err error
	if cfg.ffmpeg, err = exec.LookPath(cfg.ffmpeg); err != nil {
		return "", fmt.Errorf("ffmpeg not found (%v); install it or pass -ffmpeg PATH", err)
	}
	if cfg.ffprobe, err = exec.LookPath(cfg.ffprobe); err != nil {
		return "", fmt.Errorf("ffprobe not found (%v); install it or pass -ffprobe PATH", err)
	}
	res, err := run(context.Background(), cfg.ffmpeg, "-hide_banner", "-filters")
	if err != nil {
		return "", fmt.Errorf("ffmpeg -filters: %v", err)
	}
	for _, f := range []string{"ass", "gradients", "geq", "alphamerge", "overlay", "rotate", "loop", "fade", "bbox", "drawbox"} {
		if !regexp.MustCompile(`(?m)^\s*\S+\s+` + f + `\s`).Match(res.stdout) {
			if f == "ass" {
				return "", errors.New("this ffmpeg has no `ass` filter (libass); build or install ffmpeg with --enable-libass")
			}
			return "", fmt.Errorf("this ffmpeg has no %q filter", f)
		}
	}
	res, err = run(context.Background(), cfg.ffmpeg, "-hide_banner", "-encoders")
	if err != nil {
		return "", fmt.Errorf("ffmpeg -encoders: %v", err)
	}
	switch {
	case bytes.Contains(res.stdout, []byte(" libx264 ")):
		cfg.encoder = "libx264"
	case bytes.Contains(res.stdout, []byte(" h264_videotoolbox ")):
		cfg.encoder = "h264_videotoolbox"
	default:
		return "", errors.New("this ffmpeg has no H.264 encoder (libx264 or h264_videotoolbox)")
	}
	if cfg.workRoot == "" {
		cfg.workRoot = os.TempDir()
	}
	if abs, err := filepath.Abs(cfg.workRoot); err == nil {
		cfg.workRoot = abs
	}
	if !safeGraphPath.MatchString(cfg.workRoot) {
		return "", fmt.Errorf("work folder %q has characters a filter graph would need escaped; pass -workdir with letters, digits and / . _ + - only", cfg.workRoot)
	}
	if cfg.fontsDir != "" && !safeGraphPath.MatchString(cfg.fontsDir) {
		return "", fmt.Errorf("-fonts-dir %q has characters a filter graph would need escaped", cfg.fontsDir)
	}
	family, err := pickFamily(cfg)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(family, ",\n{}\\") {
		return "", fmt.Errorf("font family %q can't go in an ASS style", family)
	}
	// The template's own words must draw: measure them once.
	dir, err := os.MkdirTemp(cfg.workRoot, "batiyao-tplref-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	l := newLayout(false)
	l.greeting = headingText + "\nAa"
	boxes, missing, err := measure(context.Background(), cfg, family, l, dir)
	if err != nil {
		return "", fmt.Errorf("drawing test text failed: %v", err)
	}
	if _, ok := boxes[1]; !ok || len(missing) > 0 {
		return "", fmt.Errorf("font family %q doesn't draw Hindi (Devanagari) here; pass -font-family NAME", family)
	}
	cleanStale(cfg.workRoot)
	return family, nil
}

// cleanStale removes work folders a crashed earlier run left behind.
func cleanStale(root string) {
	matches, _ := filepath.Glob(filepath.Join(root, "batiyao-tplref-*"))
	for _, m := range matches {
		if st, err := os.Stat(m); err == nil && st.IsDir() && time.Since(st.ModTime()) > time.Hour {
			os.RemoveAll(m)
		}
	}
}

// ---------------------------------------------------------------------------
// MCP over stdio: one JSON-RPC 2.0 message per line.

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type server struct {
	cfg    *config
	family string
	out    io.Writer
	outMu  sync.Mutex
	sem    chan struct{}
	ctx    context.Context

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
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	if m.Method == "" {
		return // a response to something we never send
	}
	if !isRequest {
		s.notification(m)
		return
	}
	switch m.Method {
	case "initialize":
		s.reply(m.ID, map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}, "resources": map[string]any{}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
			"instructions":    "Batiyao template tool (test, no AI): " + templateID + ".",
		})
	case "ping":
		s.reply(m.ID, map[string]any{})
	case "tools/list":
		s.reply(m.ID, map[string]any{"tools": []any{buildTool(s.cfg)}})
	case "tools/call":
		s.call(m)
	case "resources/list":
		var list []any
		for _, p := range s.cfg.plates {
			list = append(list, map[string]any{"uri": p.uri(), "name": p.name, "mimeType": p.mime, "size": len(p.data)})
		}
		s.reply(m.ID, map[string]any{"resources": list})
	case "resources/read":
		s.readResource(m)
	default:
		s.replyErr(m.ID, -32601, "method not found: "+m.Method)
	}
}

// readResource serves the cover or preview the card names (Tool Spec
// 1.10): Batiyao fetches them through the engine, so they need no URL.
func (s *server) readResource(m rpcMsg) {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		s.replyErr(m.ID, -32602, "invalid params")
		return
	}
	for _, pl := range s.cfg.plates {
		if pl.uri() == p.URI {
			s.reply(m.ID, map[string]any{"contents": []any{map[string]any{"uri": p.URI, "mimeType": pl.mime, "blob": base64.StdEncoding.EncodeToString(pl.data)}}})
			return
		}
	}
	s.replyErr(m.ID, -32002, "resource not found: "+p.URI)
}

func (s *server) notification(m rpcMsg) {
	switch m.Method {
	case "notifications/cancelled":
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
	default: // notifications/initialized and others need nothing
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

// runCall returns the tools/call result and a log line with no people's words
// in it; a nil result means the call was cancelled and gets no answer.
func (s *server) runCall(ctx context.Context, args json.RawMessage) (map[string]any, string) {
	in, te := parseArgs(args)
	if te != nil {
		return errorResult(te), te.Code
	}
	shape := fmt.Sprintf("photo=%t name=%t greeting=%t", in.photo != nil, in.name != "", in.greeting != "")
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-ctx.Done():
		if errors.Is(ctxErr(ctx), errCancelled) {
			return nil, shape
		}
		e := terr("TIMEOUT", "Making the video took too long.")
		return errorResult(e), shape + " " + e.Code
	}
	video, err := render(ctx, s.cfg, s.family, in)
	in.photo = nil
	if err != nil {
		if errors.Is(err, errCancelled) {
			return nil, shape
		}
		var e *toolError
		if !errors.As(err, &e) {
			logf(s.cfg, "internal error: %v", err)
			e = terr("INTERNAL", "Something went wrong making the video.")
		}
		return errorResult(e), shape + " " + e.Code
	}
	result := map[string]any{
		"content": []any{map[string]any{
			"type": "resource",
			"resource": map[string]any{
				"uri":      "batiyao:result/1",
				"mimeType": "video/mp4",
				"blob":     base64.StdEncoding.EncodeToString(video),
			},
		}},
		"_meta": map[string]any{"batiyao/model": map[string]any{"name": templateID, "version": strconv.Itoa(s.cfg.cardVersion)}},
	}
	return result, fmt.Sprintf("%s ok %d KB", shape, len(video)/1024)
}

// ---------------------------------------------------------------------------

func main() {
	cfg := &config{}
	flag.StringVar(&cfg.ffmpeg, "ffmpeg", envOr("TPLREF_FFMPEG", "ffmpeg"), "ffmpeg program (env TPLREF_FFMPEG)")
	flag.StringVar(&cfg.ffprobe, "ffprobe", envOr("TPLREF_FFPROBE", "ffprobe"), "ffprobe program (env TPLREF_FFPROBE)")
	flag.StringVar(&cfg.fcList, "fc-list", envOr("TPLREF_FC_LIST", "fc-list"), "fontconfig's fc-list (env TPLREF_FC_LIST)")
	flag.StringVar(&cfg.fcScan, "fc-scan", envOr("TPLREF_FC_SCAN", "fc-scan"), "fontconfig's fc-scan, used with -fonts-dir (env TPLREF_FC_SCAN)")
	flag.StringVar(&cfg.fontFamily, "font-family", envOr("TPLREF_FONT_FAMILY", ""), "font family for all text; it must draw Devanagari (env TPLREF_FONT_FAMILY; default: found with fontconfig)")
	flag.StringVar(&cfg.fontsDir, "fonts-dir", envOr("TPLREF_FONTS_DIR", ""), "a folder of font files for libass to use (env TPLREF_FONTS_DIR)")
	flag.StringVar(&cfg.workRoot, "workdir", envOr("TPLREF_WORKDIR", ""), "where each call's temporary folder goes (env TPLREF_WORKDIR; default: the system temp folder)")
	flag.DurationVar(&cfg.timeout, "timeout", 10*time.Minute, "longest a call may take before it answers TIMEOUT")
	flag.IntVar(&cfg.parallel, "parallel", 1, "calls rendered at once (Batiyao sends consumer machines one at a time)")
	flag.IntVar(&cfg.maxLine, "max-message", 1300<<20, "largest JSON-RPC message read, in bytes")
	flag.BoolVar(&cfg.quiet, "quiet", false, "log nothing to stderr")
	flag.StringVar(&cfg.author, "author", envOr("TPLREF_AUTHOR", "Reference supplier (test tool)"), "the card's author.name: results credit \"Template by <name>\" (env TPLREF_AUTHOR)")
	flag.IntVar(&cfg.cardVersion, "card-version", envInt("TPLREF_CARD_VERSION", 1), "the card's version; raise it on every change (env TPLREF_CARD_VERSION)")
	platesDir := flag.String("plates-dir", envOr("TPLREF_PLATES_DIR", ""), "serve cover.jpg and preview.mp4 from this folder (made by -plates) instead of the built-in ones (env TPLREF_PLATES_DIR)")
	printCard := flag.Bool("print-card", false, "print the card (the tool's _meta batiyao/template) and exit")
	printTools := flag.Bool("print-tools", false, "print the tools/list result and exit")
	plates := flag.String("plates", "", "write the clean cover.jpg and preview.mp4 into this folder and exit")
	renderArgs := flag.String("render", "", "render one video from a JSON file of tools/call arguments and exit (needs -o)")
	renderOut := flag.String("o", "", "output file for -render")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *version {
		fmt.Println(serverName, serverVersion)
		return
	}
	var err error
	if cfg.plates, err = loadPlates(*platesDir); err != nil {
		logger.Printf("can't start: plates: %v", err)
		os.Exit(2)
	}
	if *printCard || *printTools {
		var v any = buildCard(cfg)
		if *printTools {
			v = map[string]any{"tools": []any{buildTool(cfg)}}
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
		return
	}
	if cfg.parallel < 1 {
		cfg.parallel = 1
	}
	family, err := startupChecks(cfg)
	if err != nil {
		logger.Printf("can't start: %v", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *plates != "" {
		if err := renderPlates(ctx, cfg, family, *plates); err != nil {
			logger.Printf("plates: %v", err)
			os.Exit(1)
		}
		return
	}
	if *renderArgs != "" {
		if *renderOut == "" {
			logger.Printf("-render needs -o OUT.mp4")
			os.Exit(2)
		}
		raw, err := os.ReadFile(*renderArgs)
		if err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		in, te := parseArgs(raw)
		if te != nil {
			logger.Printf("%s: %s", te.Code, te.Msg)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
		defer cancel()
		video, err := render(ctx, cfg, family, in)
		if err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*renderOut, video, 0o644); err != nil {
			logger.Printf("%v", err)
			os.Exit(1)
		}
		return
	}

	logf(cfg, "%s %s ready: tool %s (%s), font %q, encoder %s", serverName, serverVersion, toolName, templateID, family, cfg.encoder)
	s := &server{
		cfg: cfg, family: family, out: os.Stdout, ctx: ctx,
		sem: make(chan struct{}, cfg.parallel), cancels: map[string]context.CancelFunc{},
	}
	done := make(chan error, 1)
	go func() { done <- s.serve(os.Stdin) }()
	select {
	case err = <-done:
		// stdin closed: finish the calls already taken (their answers can
		// still be written), then leave.
	case <-ctx.Done():
		// A signal: stop what's running; each call still removes its
		// temporary folder.
		s.mu.Lock()
		for _, c := range s.cancels {
			c()
		}
		s.mu.Unlock()
	}
	s.wg.Wait()
	if err != nil {
		logger.Printf("stdin: %v", err)
		os.Exit(1)
	}
}
