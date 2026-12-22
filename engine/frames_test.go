package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// The self-test's frame check: video.animate must open on its picture
// (close on it with frame last; open on image, close on end_image).
func TestFrameWarning(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	pic := filepath.Join("..", "spec", "v1", "samples", "media", "picture.png")
	pic2 := filepath.Join("..", "spec", "v1", "samples", "media", "picture2.png")
	mk := func(name string, args ...string) []byte {
		out := filepath.Join(dir, name)
		cmd := exec.Command(ffmpeg, append(append([]string{"-v", "error", "-y"}, args...), "-pix_fmt", "yuv420p", "-c:v", "libx264", out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make test videos here: %v %s", err, b)
		}
		b, _ := os.ReadFile(out)
		return b
	}
	still := mk("still.mp4", "-loop", "1", "-i", pic, "-t", "1", "-r", "10")
	fade := mk("fade.mp4", "-loop", "1", "-t", "1", "-i", pic, "-loop", "1", "-t", "1", "-i", pic2,
		"-filter_complex", "[0][1]xfade=transition=fade:duration=0.5:offset=0.5", "-r", "10")
	b64 := func(p string) string { b, _ := os.ReadFile(p); return base64.StdEncoding.EncodeToString(b) }
	args := func(extra string) json.RawMessage {
		return json.RawMessage(`{"image":{"data":"` + b64(pic) + `","mime_type":"image/png"}` + extra + `}`)
	}
	end := `,"end_image":{"data":"` + b64(pic2) + `","mime_type":"image/png"}`
	file := func(b []byte) []spec.ResultFile { return []spec.ResultFile{{MimeType: "video/mp4", Data: b}} }
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		args  json.RawMessage
		video []byte
		warn  string
	}{
		{"opens on the picture", args(""), still, ""},
		{"closes on the picture", args(`,"frame":"last"`), still, ""},
		{"crossfade to end_image", args(end), fade, ""},
		{"still, but end_image asked", args(end), still, "doesn't close on end_image"},
		{"opens on another picture", args(""), file(fade)[0].Data, ""},
	} {
		w := frameWarning(ctx, "video.animate", c.args, file(c.video))
		if (c.warn == "") != (w == "") || !strings.Contains(w, c.warn) {
			t.Errorf("%s: warning %q, want %q", c.name, w, c.warn)
		}
	}
	other := mk("other.mp4", "-loop", "1", "-i", pic2, "-t", "1", "-r", "10")
	if w := frameWarning(ctx, "video.animate", args(""), file(other)); !strings.Contains(w, "doesn't open on image") || !strings.Contains(w, "reference_images") {
		t.Errorf("a video of another picture: %q", w)
	}
	if w := frameWarning(ctx, "video.generate", args(""), file(other)); w != "" {
		t.Errorf("frames checked for video.generate without references: %q", w)
	}
	// Server, 2026-12-22: references guide who appears; the video doesn't
	// open or close on one used unchanged.
	refs := func(p string) json.RawMessage {
		return json.RawMessage(`{"reference_images":[{"data":"` + b64(p) + `","mime_type":"image/png"}]}`)
	}
	if w := frameWarning(ctx, "video.generate", refs(pic), file(still)); !strings.Contains(w, "opens on reference 1 unchanged") || !strings.Contains(w, "closes on reference 1") {
		t.Errorf("a video that is the reference: %q", w)
	}
	// Faded almost away: the hash still sees its shape, but it isn't the
	// picture unchanged.
	faded := mk("faded.mp4", "-loop", "1", "-i", pic, "-t", "1", "-r", "10", "-vf", "fade=t=out:st=0.3:d=0.65")
	if w := frameWarning(ctx, "video.generate", refs(pic), file(faded)); strings.Contains(w, "closes on") {
		t.Errorf("a reference faded almost away counted as unchanged: %q", w)
	}
	if w := frameWarning(ctx, "video.generate", refs(pic2), file(still)); w != "" {
		t.Errorf("a video of another picture than the reference: %q", w)
	}
	// A picture of another shape may be letterboxed: compared after fitting.
	wide := mk("wide.mp4", "-loop", "1", "-i", pic, "-t", "1", "-r", "10", "-vf", "pad=768:512:128:0:black")
	if w := frameWarning(ctx, "video.animate", args(""), file(wide)); w != "" {
		t.Errorf("a letterboxed opening frame: %q", w)
	}
}

// Server, 2026-12-22: what a video must be, tested by selftest (Batiyao
// checks only the count, types and bytes).
func TestVideoProblem(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	dir := t.TempDir()
	pic := filepath.Join("..", "spec", "v1", "samples", "media", "picture.png")
	mk := func(name string, args ...string) []spec.ResultFile {
		out := filepath.Join(dir, name)
		cmd := exec.Command(ffmpeg, append(append([]string{"-v", "error", "-y", "-loop", "1", "-i", pic, "-t", "2", "-c:v", "libx264"}, args...), out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make test videos here: %v %s", err, b)
		}
		b, _ := os.ReadFile(out)
		return []spec.ResultFile{{MimeType: "video/mp4", Data: b}}
	}
	good := mk("good.mp4", "-r", "24", "-pix_fmt", "yuv420p", "-movflags", "+faststart")
	b, _ := os.ReadFile(pic)
	image := `"image":{"data":"` + base64.StdEncoding.EncodeToString(b) + `","mime_type":"image/png"}`
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		args  string
		video []spec.ResultFile
		want  string
	}{
		{"good", `{"duration_s":2,` + image + `}`, good, ""},
		{"a second off is fine", `{"duration_s":3}`, good, ""},
		{"too short", `{"duration_s":5}`, good, "duration_s asked for 5"},
		{"another shape", `{"aspect_ratio":"16:9"}`, good, "aspect_ratio 16:9"},
		{"moov at the end", `{}`, mk("late.mp4", "-r", "24", "-pix_fmt", "yuv420p"), "faststart"},
		{"yuv444p", `{}`, mk("444.mp4", "-r", "24", "-pix_fmt", "yuv444p", "-movflags", "+faststart"), "yuv420p"},
		{"60 fps", `{}`, mk("60.mp4", "-r", "60", "-pix_fmt", "yuv420p", "-movflags", "+faststart"), "24 to 30"},
	} {
		p, _ := videoProblem(ctx, json.RawMessage(c.args), c.video)
		if (c.want == "") != (p == "") || !strings.Contains(p, c.want) {
			t.Errorf("%s: %q, want %q", c.name, p, c.want)
		}
	}
}
