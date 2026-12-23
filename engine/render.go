package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/bits"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

// template.render (Tool Spec 1.13): Batiyao sends a layout with every file
// and font it names, and the tool draws it as the apps do. The self-test
// sends each sample layout with Batiyao's shared fonts, which the engine
// fetches once from Batiyao's font list and keeps in its home, checked
// against their sha256. BATIYAO_FONTS_DIR (a folder of <id>.ttf or <id>.otf)
// stands in for the list, for machines testing offline.

// FontsPath is where Batiyao lists its shared fonts (font.json each).
const FontsPath = "/api/v1/engine/templates/fonts"

// renderFonts are the shared fonts the render self-test sends.
func (e *Engine) renderFonts(ctx context.Context) (map[string]spec.FontFile, error) {
	ids, err := e.spec.RenderFonts()
	if err != nil {
		return nil, err
	}
	out := map[string]spec.FontFile{}
	if dir := os.Getenv("BATIYAO_FONTS_DIR"); dir != "" {
		for _, id := range ids {
			var data []byte
			for _, ext := range []string{".ttf", ".otf"} {
				if data, err = os.ReadFile(filepath.Join(dir, id+ext)); err == nil {
					break
				}
			}
			if err != nil {
				return nil, fmt.Errorf("BATIYAO_FONTS_DIR has no %s.ttf or %s.otf", id, id)
			}
			mt := spec.FontType(data)
			if mt == "" {
				return nil, fmt.Errorf("%s in BATIYAO_FONTS_DIR isn't a TrueType or OpenType font", id)
			}
			out[id] = spec.FontFile{Data: data, MimeType: mt}
		}
		return out, nil
	}
	list, skipped, err := e.fontList(ctx)
	if err != nil {
		return nil, fmt.Errorf("couldn't read Batiyao's shared fonts (%v); the render self-test draws its samples with them", err)
	}
	for _, id := range ids {
		f, ok := list[id]
		if why, bad := skipped[id]; !ok && bad {
			return nil, fmt.Errorf("Batiyao's list has the shared font %s, but not as Tool Spec %s describes a font: %s", id, spec.Version, why)
		}
		if !ok {
			return nil, fmt.Errorf("Batiyao's shared fonts have no %s", id)
		}
		data, err := e.sharedFont(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("the shared font %s: %v", id, err)
		}
		out[id] = spec.FontFile{Data: data, MimeType: spec.FontType(data)}
	}
	return out, nil
}

type sharedFontEntry struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
	URL    string `json:"url"`
}

// fontList reads Batiyao's font list: {"fonts": [...]} or a bare list.
func (e *Engine) fontList(ctx context.Context) (fonts map[string]sharedFontEntry, skipped map[string]string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(e.cfg.Server, "/")+FontsPath, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("%s answered %s", FontsPath, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, err
	}
	var raws []json.RawMessage
	var wrapped struct {
		Fonts []json.RawMessage `json:"fonts"`
	}
	if json.Unmarshal(body, &wrapped) == nil && wrapped.Fonts != nil {
		raws = wrapped.Fonts
	} else if err := json.Unmarshal(body, &raws); err != nil {
		return nil, nil, fmt.Errorf("the font list isn't JSON: %v", err)
	}
	fonts, skipped = map[string]sharedFontEntry{}, map[string]string{}
	for _, r := range raws {
		var f sharedFontEntry
		_ = json.Unmarshal(r, &f)
		switch err := e.spec.CheckFont(r); {
		case err != nil: // a font this engine's spec doesn't know the shape of
			skipped[f.ID] = err.Error()
		case f.URL == "":
			skipped[f.ID] = "it has no url"
		default:
			fonts[f.ID] = f
		}
	}
	return fonts, skipped, nil
}

// sharedFont is a shared font's bytes: kept in the engine's home once
// fetched, and always checked against the list's size and sha256.
func (e *Engine) sharedFont(ctx context.Context, f sharedFontEntry) ([]byte, error) {
	dir := filepath.Join(e.home, "fonts")
	path := filepath.Join(dir, f.SHA256)
	check := func(data []byte) error {
		sum := sha256.Sum256(data)
		switch {
		case len(data) != f.Bytes:
			return fmt.Errorf("it is %d bytes; the list says %d", len(data), f.Bytes)
		case hex.EncodeToString(sum[:]) != f.SHA256:
			return fmt.Errorf("its sha256 isn't the list's")
		case spec.FontType(data) == "":
			return fmt.Errorf("it isn't a TrueType or OpenType font")
		}
		return nil
	}
	if data, err := os.ReadFile(path); err == nil && check(data) == nil {
		return data, nil
	}
	u, err := url.Parse(f.URL)
	if err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("its url isn't https")
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	if server, _ := url.Parse(e.cfg.Server); server != nil && server.Host == u.Host {
		client = e.http
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching it answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20+1))
	if err != nil {
		return nil, err
	}
	if err := check(data); err != nil {
		return nil, err
	}
	if os.MkdirAll(dir, 0o700) == nil {
		_ = os.WriteFile(path, data, 0o600)
	}
	return data, nil
}

// checkRenderResult checks a template.render result against its call: the
// spec's checks, then for a video its size, length and frame rate, its
// encoding, sound when the layout has music, and a readable frame at
// still_at_ms. Against a reference render of the sample (when the spec has
// one) a far-off picture is a warning only.
func checkRenderResult(ctx context.Context, s *spec.Spec, caseName string, args, result json.RawMessage, files []spec.ResultFile) (problem, warning string) {
	if err := s.CheckRenderOutput(args, result, files); err != nil {
		return err.Error(), ""
	}
	output, w, h, fps, durationMS, stillAtMS, _ := spec.RenderCanvas(args)
	ffmpeg, ffErr := exec.LookPath("ffmpeg")
	ffprobe, probeErr := exec.LookPath("ffprobe")
	dir, err := os.MkdirTemp("", "batiyao-render-")
	if err != nil {
		return "", ""
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "result"+map[string]string{"video/mp4": ".mp4", "image/jpeg": ".jpg", "image/png": ".png"}[files[0].MimeType])
	if os.WriteFile(path, files[0].Data, 0o600) != nil {
		return "", ""
	}
	picture := path
	if output == "video" {
		if probeErr != nil || ffErr != nil {
			return "", "ffmpeg and ffprobe aren't installed here, so the video's size, length and frames weren't checked"
		}
		v, err := probeVideo(ctx, ffprobe, path)
		want := float64(durationMS) / 1000
		switch {
		case err != nil:
			return "the video can't be read: " + err.Error(), ""
		case v.width != w || v.height != h:
			return fmt.Sprintf("the video is %d by %d; the canvas is %d by %d", v.width, v.height, w, h), ""
		case math.Abs(v.seconds-want) > 0.1+1/float64(max(fps, 1)):
			return fmt.Sprintf("the video is %.2f s; the canvas is %.2f s", v.seconds, want), ""
		case fps > 0 && math.Abs(v.fps-float64(fps)) > 0.05:
			return fmt.Sprintf("the video is %.2f fps; the canvas is %d", v.fps, fps), ""
		case spec.RenderHasMusic(args) && len(v.audio) == 0:
			return "the layout has music, and the video has no sound", ""
		}
		if p := encodingProblem(v, files[0].Data); p != "" {
			return p, ""
		}
		picture = filepath.Join(dir, "still.png")
		out, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-ss", strconv.FormatFloat(float64(stillAtMS)/1000, 'f', 3, 64), "-i", path, "-frames:v", "1", "-y", picture).CombinedOutput()
		if err != nil {
			return fmt.Sprintf("the frame at still_at_ms (%d ms) can't be read: %v %s", stillAtMS, err, strings.TrimSpace(string(out))), ""
		}
	}
	ref := spec.RenderReference(caseName)
	if ref == nil || ffErr != nil {
		return "", ""
	}
	refPath := filepath.Join(dir, "reference.jpg")
	if os.WriteFile(refPath, ref, 0o600) != nil {
		return "", ""
	}
	a, _, err1 := frameHash(ctx, ffmpeg, picture, "", "")
	b, _, err2 := frameHash(ctx, ffmpeg, refPath, "", "")
	if firstErr(err1, err2) != nil {
		return "", ""
	}
	if d := bits.OnesCount64(a ^ b); d > RenderRefDistance {
		what := "the picture"
		if output == "video" {
			what = "the frame at still_at_ms"
		}
		return "", fmt.Sprintf("%s looks unlike the reference render (%d of 64 bits differ): check it against README, Drawing a layout", what, d)
	}
	return "", ""
}

// RenderRefDistance is how far (in dHash bits) a render may be from the
// reference render before selftest warns.
const RenderRefDistance = 12
