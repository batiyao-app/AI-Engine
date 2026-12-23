package main

import (
	"context"
	"encoding/json"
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
	if alpha == "" || scale == "" || !strings.Contains(enable, "lt(t,1.450)") || !strings.Contains(enable, "gte(t,3.700)") {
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
