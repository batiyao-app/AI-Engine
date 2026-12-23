package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

func TestWords(t *testing.T) {
	v := values{words: map[string]string{"name": "Asha", "empty": "  "}}
	for _, c := range []struct {
		text, missing, replacement, want string
	}{
		{"Happy Diwali, {name}", "", "", "Happy Diwali, Asha"},
		{"Good morning, {friend}", "", "", "Good morning"},
		{"Good morning, {friend}", "hide", "", ""},
		{"Good morning, {friend}", "replace", "Good morning", "Good morning"},
		{"{empty} , hello", "", "", "hello"},
		{"शुभ दीपावली {friend} ।", "", "", "शुभ दीपावली।"},
	} {
		l := layer{Type: "text", Text: c.text, WhenMissing: c.missing}
		if c.replacement != "" {
			l.Replacement = &struct {
				File string `json:"file"`
				Text string `json:"text"`
			}{Text: c.replacement}
		}
		if got := wordsOf(l, v); got != c.want {
			t.Errorf("%q (%s): %q, want %q", c.text, c.missing, got, c.want)
		}
	}
}

func TestGraphemes(t *testing.T) {
	for s, want := range map[string]int{
		"Asha":      4,
		"नमस्ते":    3, // न, म, स्ते
		"दीपावली":   4, // दी, पा, व, ली
		"क्षमा":     2, // क्ष, मा
		"မင်္ဂလာပါ": 4, // မ, င်္ဂ (stacked), လာ, ပါ
	} {
		if got := len(graphemes(s)); got != want {
			t.Errorf("%s: %d letters %q, want %d", s, got, graphemes(s), want)
		}
	}
}

func TestMotion(t *testing.T) {
	if inMS("fade", 6000) != 400 || inMS("pop", 6000) != 450 || inMS("pop", 900) != 300 || inMS("typewriter", 6000) != 0 || outMS("fade", 600) != 200 {
		t.Error("entrance and exit times")
	}
	// 55 ms a letter, at least 400 ms, at most 1800 ms or 0.6 of the time on.
	if typingMS(4, 6000) != 400 || typingMS(20, 6000) != 1100 || typingMS(100, 6000) != 1800 || typingMS(100, 2000) != 1200 {
		t.Error("typing times")
	}
	if lettersAt(10, 0, 550) != 0 || lettersAt(10, 275, 550) != 5 || lettersAt(10, 550, 550) != 10 || lettersAt(120, 100, 1000) != 12 {
		t.Error("letters shown")
	}
	alpha, scale, enable := motion(layer{In: "pop", Out: "fade"}, 1000, 4000)
	if alpha == "" || scale == "" || enable != "between(t,1.000,1.450)+between(t,3.700,4.000)" {
		t.Errorf("pop and fade: %s | %s | %s", alpha, scale, enable)
	}
	if a, _, _ := motion(layer{In: "none", Out: "none"}, 0, 4000); a != "" {
		t.Error("a still layer got motion")
	}
	if y := slideY(layer{In: "slide_up"}, 100, 1280, 1000, 5000); !strings.Contains(y, "76.800") {
		t.Errorf("slide: %s", y)
	}
}

func TestFit(t *testing.T) {
	f := &fontInfo{upem: 1000, asc: 900, desc: -300, gap: 0}
	// Every letter 0.5 em wide at refPX, a space 0.25 em.
	m := &measured{width: map[string]float64{}, space: 0.25 * refPX}
	for _, w := range []string{"Happy", "Diwali", "Asha", "…"} {
		m.width[w] = 0.5 * refPX * float64(len([]rune(w)))
	}
	l := layer{Type: "text", MinPX: 20, MaxPX: 80, MaxLines: 2, Fit: "shrink"}
	// "Happy Diwali Asha": 15 letters + 2 spaces = 8 em on one line.
	got := fitWords(l, "Happy Diwali Asha", f, m, 480, 200)
	if math.Abs(got.size-60) > 0.5 || len(got.lines) != 1 || got.overflowed {
		t.Errorf("one line: %+v", got)
	}
	// Too narrow for one line at 20 px: two lines, as large as fits
	// ("Happy" / "Diwali Asha", 5.25 em in 130 px).
	got = fitWords(l, "Happy Diwali Asha", f, m, 130, 200)
	if len(got.lines) != 2 || got.overflowed || math.Abs(got.size-130/5.25) > 0.3 {
		t.Errorf("two lines: %+v", got)
	}
	// Room for nothing: min_px, cut short.
	got = fitWords(layer{Type: "text", MinPX: 40, MaxPX: 40, MaxLines: 1}, "Happy Diwali Asha", f, m, 150, 60)
	if !got.overflowed || len(got.lines) != 1 || !strings.HasSuffix(got.lines[0], "…") {
		t.Errorf("cut short: %+v", got)
	}
}

// With BATIYAO_FONTS_DIR (a folder of <id>.ttf, as for the engine's
// selftest) and ffmpeg, every sample layout is drawn both ways and checked
// as the selftest checks it. RENDER_OUT keeps the results.
func TestRenderSamples(t *testing.T) {
	dir := os.Getenv("BATIYAO_FONTS_DIR")
	if dir == "" {
		t.Skip("no BATIYAO_FONTS_DIR")
	}
	cfg := &config{ffmpeg: "ffmpeg", timeout: 5 * time.Minute, quiet: true}
	if err := startupChecks(cfg); err != nil {
		t.Skip(err)
	}
	s, _ := spec.Load()
	ids, _ := s.RenderFonts()
	fonts := map[string]spec.FontFile{}
	for _, id := range ids {
		data, err := os.ReadFile(filepath.Join(dir, id+".ttf"))
		if err != nil {
			t.Fatalf("BATIYAO_FONTS_DIR has no %s.ttf", id)
		}
		fonts[id] = spec.FontFile{Data: data, MimeType: spec.FontType(data)}
	}
	cases, err := s.RenderCases(fonts)
	if err != nil {
		t.Fatal(err)
	}
	keep := os.Getenv("RENDER_OUT")
	for _, c := range cases {
		start := time.Now()
		data, mt, err := render(context.Background(), cfg, c.Arguments)
		if err != nil {
			t.Errorf("%s: %v", c.Name, err)
			continue
		}
		res := json.RawMessage(`{"kind":"template.render","spec":"1.13","model":{"name":"ffmpeg-libass","version":"1","hash":"sha256:` + strings.Repeat("0", 64) + `"}}`)
		if err := s.CheckRenderOutput(c.Arguments, res, []spec.ResultFile{{Name: "r", MimeType: mt, Data: data}}); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
		if mt == "video/mp4" {
			if _, err := exec.LookPath("ffprobe"); err == nil {
				p := filepath.Join(t.TempDir(), "v.mp4")
				_ = os.WriteFile(p, data, 0o600)
				out, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration:stream=width,height,avg_frame_rate,codec_name", "-of", "compact", p).Output()
				t.Logf("%s: %s", c.Name, strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", " / "))
			}
		}
		t.Logf("%s: %s, %d KB in %s", c.Name, mt, len(data)/1024, time.Since(start).Round(time.Millisecond))
		if keep != "" {
			ext := map[string]string{"video/mp4": ".mp4", "image/jpeg": ".jpg"}[mt]
			_ = os.WriteFile(filepath.Join(keep, strings.NewReplacer(", ", "--", " ", "-").Replace(c.Name)+ext), data, 0o644)
		}
	}
}

// Words in a colour leave the background beside them as it was: no faint
// box of their colour over the layer's box (seen with ffmpeg 4.4, when the
// mask went through gray and black came out as 16). Needs
// BATIYAO_FONTS_DIR, as TestRenderSamples does.
func TestTextLeavesBackground(t *testing.T) {
	dir := os.Getenv("BATIYAO_FONTS_DIR")
	if dir == "" {
		t.Skip("no BATIYAO_FONTS_DIR")
	}
	cfg := &config{ffmpeg: "ffmpeg", timeout: 5 * time.Minute, quiet: true}
	if err := startupChecks(cfg); err != nil {
		t.Skip(err)
	}
	const font = "noto-sans-devanagari-bold"
	fontData, err := os.ReadFile(filepath.Join(dir, font+".ttf"))
	if err != nil {
		t.Fatal(err)
	}
	grey := image.NewRGBA(image.Rect(0, 0, 720, 1280))
	for i := range grey.Pix {
		grey.Pix[i] = 128
		if i%4 == 3 {
			grey.Pix[i] = 255
		}
	}
	var bg bytes.Buffer
	_ = png.Encode(&bg, grey)
	text := func(y float64, c string) map[string]any {
		return map[string]any{"type": "text", "text": "Hi", "font": font, "box": map[string]any{"x": 0.08, "y": y, "w": 0.84, "h": 0.1}, "min_px": 32, "max_px": 64, "color": c}
	}
	args, _ := json.Marshal(map[string]any{
		"layout": map[string]any{
			"format":     "batiyao-layout/1",
			"canvas":     map[string]any{"width": 720, "height": 1280},
			"background": map[string]any{"file": "grey.png", "type": "picture", "fit": "cover"},
			"layers":     []any{text(0.3, "#FF0000"), text(0.6, "#00FF00")},
		},
		"files":  map[string]any{"grey.png": map[string]any{"data": base64.StdEncoding.EncodeToString(bg.Bytes()), "mime_type": "image/png", "name": "grey.png"}},
		"fonts":  map[string]any{font: map[string]any{"data": base64.StdEncoding.EncodeToString(fontData), "mime_type": spec.FontType(fontData), "name": font + ".ttf"}},
		"slots":  map[string]any{},
		"output": "picture",
	})
	data, mt, err := render(context.Background(), cfg, args)
	if err != nil {
		t.Fatal(err)
	}
	if mt != "image/jpeg" {
		t.Fatalf("got %s", mt)
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Inside each layer's box, well left of the centred "Hi".
	for _, y := range []int{int(0.35 * 1280), int(0.65 * 1280)} {
		c := color.RGBAModel.Convert(img.At(80, y)).(color.RGBA)
		for _, v := range []uint8{c.R, c.G, c.B} {
			if v < 124 || v > 132 {
				t.Errorf("at (80, %d) the background is %v, want grey 128: a box of the words' colour", y, c)
				break
			}
		}
	}
}

// libass reports the font it chose; a name it couldn't find falls back to a
// system font, which must fail the render rather than draw in it.
func TestCheckFontSelect(t *testing.T) {
	f := &fontInfo{id: "great-vibes", fullName: "Great Vibes Regular", psName: "GreatVibes-Regular"}
	good := "[Parsed_ass_0 @ 0x1] fontselect: (Great Vibes Regular, 400, 0) -> GreatVibes-Regular, 0, GreatVibes-Regular\n"
	if err := checkFontSelect(good, []*fontInfo{f}, "/w/fonts"); err != nil {
		t.Errorf("the sent font refused: %v", err)
	}
	inDir := "fontselect: (Great Vibes Regular, 400, 0) -> /w/fonts/great-vibes.ttf, 0, GreatVibes-Regular\n"
	if err := checkFontSelect(inDir, []*fontInfo{f}, "/w/fonts"); err != nil {
		t.Errorf("the sent font, by its path, refused: %v", err)
	}
	for name, log := range map[string]string{
		"fallback":   "fontselect: (Great Vibes Regular, 400, 0) -> /usr/share/fonts/truetype/dejavu/DejaVuSans.ttf, 0, DejaVuSans\n",
		"not found":  "fontselect: (Great Vibes Regular, 400, 0) -> /System/Library/Fonts/Helvetica.ttc, -1, Helvetica\n",
		"no report":  "",
		"other font": "fontselect: (GreatVibes-Regular, 400, 0) -> GreatVibes-Regular, 0, GreatVibes-Regular\n",
	} {
		if err := checkFontSelect(log, []*fontInfo{f}, "/w/fonts"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for s, want := range map[string]bool{"Noto Sans Devanagari Bold": true, "Great Vibes Regular": true, "A,B": false, "@Vertical": false, " Lead": false, "": false, "Line\nBreak": false} {
		if fullNameOK(s) != want {
			t.Errorf("fullNameOK(%q) = %v", s, !want)
		}
	}
}

// Words are measured and drawn with the font's kerning, as HarfBuzz does
// on the phones: libass leaves it off unless the script says so.
func TestKerning(t *testing.T) {
	if !strings.Contains(assHead, "\nKerning: yes\n") {
		t.Fatal("assHead must turn kerning on")
	}
	dir := os.Getenv("BATIYAO_FONTS_DIR")
	if dir == "" {
		t.Skip("no BATIYAO_FONTS_DIR")
	}
	cfg := &config{ffmpeg: "ffmpeg", timeout: 5 * time.Minute, quiet: true}
	if err := startupChecks(cfg); err != nil {
		t.Skip(err)
	}
	const id = "noto-sans-devanagari-bold" // has Latin letters, with kerning pairs
	data, err := os.ReadFile(filepath.Join(dir, id+".ttf"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := readFont(data)
	if err != nil {
		t.Fatal(err)
	}
	j := &job{cfg: cfg, dir: t.TempDir(), fonts: map[string]*fontInfo{id: f}}
	j.fontsDir = filepath.Join(j.dir, "fonts")
	_ = os.MkdirAll(j.fontsDir, 0o700)
	f.id, f.mime, f.path = id, "font/ttf", filepath.Join(j.fontsDir, id+".ttf")
	if err := os.WriteFile(f.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	const word = "AVAVAVAVAVAVTo"
	width := func() float64 {
		m, err := j.measure(context.Background(), map[string][]string{id: {word}})
		if err != nil {
			t.Fatal(err)
		}
		return m[id].width[word]
	}
	kerned := width()
	old := assHead
	assHead = strings.Replace(assHead, "Kerning: yes\n", "", 1)
	plain := width()
	assHead = old
	if !(kerned < plain-2) {
		t.Fatalf("%q is %.1f px kerned and %.1f px without: kerning should pull AV and To together", word, kerned, plain)
	}
}
