package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// fakeVideo makes an MP4 every phone plays: the size, rate and length
// asked, with silent AAC sound when sound is set.
func fakeVideo(t *testing.T, w, h, fps int, seconds float64, sound bool) []byte {
	dir := t.TempDir()
	out := filepath.Join(dir, "v.mp4")
	args := []string{"-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("color=c=gray:s=%dx%d:r=%d:d=%g", w, h, fps, seconds)}
	if sound {
		args = append(args, "-f", "lavfi", "-t", fmt.Sprint(seconds), "-i", "anullsrc=r=44100:cl=stereo", "-c:a", "aac", "-shortest")
	}
	args = append(args, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-tag:v", "avc1", "-movflags", "+faststart", "-y", out)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make a test video here: %v %s", err, b)
	}
	data, _ := os.ReadFile(out)
	return data
}

func TestRenderTools(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The shared fonts, from a folder: the engine only carries them.
	fonts := t.TempDir()
	ids, _ := s.RenderFonts()
	for _, id := range ids {
		_ = os.WriteFile(filepath.Join(fonts, id+".ttf"), append([]byte{0, 1, 0, 0}, make([]byte, 60)...), 0o600)
	}
	t.Setenv("BATIYAO_FONTS_DIR", fonts)
	d, _ := s.MCPKind(spec.RenderKind)
	tag := map[string]any{"batiyao/kind": spec.RenderKind, "batiyao/model": "ffmpeg-render"}
	tools := []map[string]any{
		{"name": "render", "inputSchema": json.RawMessage(d.InputSchema), "_meta": tag},
		{"name": "render_small", "inputSchema": json.RawMessage(d.InputSchema), "_meta": tag},
		{"name": "render_short", "inputSchema": json.RawMessage(d.InputSchema), "_meta": tag},
	}
	var mu sync.Mutex
	videos := map[string][]byte{}
	video := func(w, h, fps int, seconds float64, sound bool) []byte {
		mu.Lock()
		defer mu.Unlock()
		k := fmt.Sprint(w, h, fps, seconds, sound)
		if videos[k] == nil {
			videos[k] = fakeVideo(t, w, h, fps, seconds, sound)
		}
		return videos[k]
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &m)
		if m.ID == nil {
			w.WriteHeader(202)
			return
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "render"}}
		case "tools/list":
			result = map[string]any{"tools": tools}
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			output, cw, ch, fps, dur, _, _ := spec.RenderCanvas(p.Arguments)
			if output == "video" {
				secs := float64(dur) / 1000
				if p.Name == "render_short" {
					secs = 1
				}
				data := video(cw, ch, fps, secs, spec.RenderHasMusic(p.Arguments))
				result = map[string]any{"content": []any{map[string]any{"type": "resource", "resource": map[string]any{"uri": "file:///v.mp4", "mimeType": "video/mp4", "blob": base64.StdEncoding.EncodeToString(data)}}}}
				break
			}
			if p.Name == "render_small" {
				cw, ch = 64, 64
			}
			var b bytes.Buffer
			_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, cw, ch)))
			result = map[string]any{"content": []any{map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(b.Bytes()), "mimeType": "image/png"}}}
		}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	defer srv.Close()

	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	reports, cases, err := e.SelfTest(context.Background(), &MCPServer{Name: "render", URL: srv.URL}, "", func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range reports {
		if r.Problem != "" {
			t.Errorf("%s: %s", r.Tool, r.Problem)
		}
	}
	results := map[string][]string{}
	for _, c := range cases {
		results[c.Tool] = append(results[c.Tool], c.Case+":"+map[bool]string{true: "ok", false: c.Problem}[c.OK])
	}
	if got := strings.Join(results["render"], " | "); got != "birthday-balloons, picture:ok | birthday-balloons, picture, no slots:ok | diwali-lamps, video:ok | diwali-lamps, picture:ok | diwali-lamps-ai, video:ok | diwali-lamps-ai, picture:ok | rangoli-layout, video:ok | rangoli-layout, picture:ok" {
		t.Errorf("render: %s", got)
	}
	if got := strings.Join(results["render_small"], " | "); !strings.Contains(got, "birthday-balloons, picture:the picture is 64 by 64; the canvas is 1080 by 1350") || !strings.Contains(got, "diwali-lamps, video:ok") {
		t.Errorf("render_small: %s", got)
	}
	if got := strings.Join(results["render_short"], " | "); !strings.Contains(got, "diwali-lamps, video:the video is 1.00 s; the canvas is 8.00 s") {
		t.Errorf("render_short: %s", got)
	}

	// Without the fonts, the self-test says what it lacks.
	t.Setenv("BATIYAO_FONTS_DIR", t.TempDir())
	_, cases, _ = e.SelfTest(context.Background(), &MCPServer{Name: "render", URL: srv.URL}, "render", func(string) {})
	if len(cases) == 0 || !strings.Contains(cases[0].Problem, "BATIYAO_FONTS_DIR has no") {
		t.Errorf("no fonts: %+v", cases)
	}
}

// A shared font kept in the engine's home is used while its hash matches
// the list's, and refetched when it doesn't.
func TestSharedFontCache(t *testing.T) {
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	font := append([]byte("OTTO"), make([]byte, 40)...)
	sum := sha256.Sum256(font)
	f := sharedFontEntry{ID: "x", SHA256: hex.EncodeToString(sum[:]), Bytes: len(font), URL: "https://fonts.invalid/x.otf"}
	_ = os.MkdirAll(filepath.Join(e.home, "fonts"), 0o700)
	_ = os.WriteFile(filepath.Join(e.home, "fonts", f.SHA256), font, 0o600)
	if got, err := e.sharedFont(context.Background(), f); err != nil || !bytes.Equal(got, font) {
		t.Errorf("kept font: %v", err)
	}
	_ = os.WriteFile(filepath.Join(e.home, "fonts", f.SHA256), []byte("OTTO tampered"), 0o600)
	if _, err := e.sharedFont(context.Background(), f); err == nil {
		t.Error("a tampered kept font was used")
	}
	f.URL = "http://fonts.invalid/x.otf"
	if _, err := e.sharedFont(context.Background(), f); err == nil || !strings.Contains(err.Error(), "https") {
		t.Errorf("an http font url: %v", err)
	}
}

// A font on Batiyao's list that the spec doesn't describe is skipped, and
// the self-test says why rather than that the font is missing.
func TestFontListSkipped(t *testing.T) {
	entry := func(id string, extra string) string {
		return `{"id":"` + id + `","family":"F","scripts":["Deva"],"sha256":"` + strings.Repeat("a", 64) +
			`","bytes":10,"license":"OFL-1.1","url":"https://f.invalid/` + id + `"` + extra + `}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != FontsPath {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"fonts":[` + entry("noto-sans-devanagari-bold", `,"mime_type":"font/ttf"`) + `,` + entry("noto-sans-devanagari-regular", "") + `]}`))
	}))
	defer srv.Close()
	e, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.cfg.Server = srv.URL
	fonts, skipped, err := e.fontList(context.Background())
	if err != nil || len(fonts) != 1 || fonts["noto-sans-devanagari-regular"].URL == "" || !strings.Contains(skipped["noto-sans-devanagari-bold"], "mime_type") {
		t.Fatalf("%v %+v %v", err, fonts, skipped)
	}
	t.Setenv("BATIYAO_FONTS_DIR", "")
	if _, err := e.renderFonts(context.Background()); err == nil || !strings.Contains(err.Error(), "not as Tool Spec") || !strings.Contains(err.Error(), "mime_type") {
		t.Errorf("the skipped font wasn't explained: %v", err)
	}
}
