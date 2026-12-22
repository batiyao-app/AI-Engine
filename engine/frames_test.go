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
		t.Errorf("frames checked for video.generate: %q", w)
	}
}
