package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		p, _ := videoProblem(ctx, "video.animate", json.RawMessage(c.args), c.video)
		if (c.want == "") != (p == "") || !strings.Contains(p, c.want) {
			t.Errorf("%s: %q, want %q", c.name, p, c.want)
		}
	}
}

// video.motion, video.restyle and video.recast follow the video they were
// given (MCP-INTERFACE.md §4); home-ai, 2026-12-24: a recast of the 480×864
// sample clip at 720×1296 was refused for not following the person's
// picture.
func TestGivenVideoProblem(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe")
	}
	dir := t.TempDir()
	mk := func(name, size string, seconds float64, sound bool) []byte {
		out := filepath.Join(dir, name)
		args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=size=" + size + ":rate=24:duration=" + strconv.FormatFloat(seconds, 'f', -1, 64)}
		if sound {
			args = append(args, "-f", "lavfi", "-i", "sine=duration="+strconv.FormatFloat(seconds, 'f', -1, 64), "-c:a", "aac", "-shortest")
		}
		cmd := exec.Command(ffmpeg, append(args, "-pix_fmt", "yuv420p", "-c:v", "libx264", "-movflags", "+faststart", out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make test videos here: %v %s", err, b)
		}
		b, _ := os.ReadFile(out)
		return b
	}
	// from is the given clip at another size, as a tool that keeps its
	// place returns it; vf may change its middle (the person).
	from := func(name, src, size, vf string, sound bool) []byte {
		out := filepath.Join(dir, name)
		args := []string{"-v", "error", "-y", "-i", filepath.Join(dir, src)}
		if sound {
			args = append(args, "-f", "lavfi", "-i", "sine=duration=2.5", "-c:a", "aac", "-shortest")
		} else {
			args = append(args, "-an")
		}
		args = append(args, "-vf", "scale="+strings.Replace(size, "x", ":", 1)+vf, "-pix_fmt", "yuv420p", "-c:v", "libx264", "-movflags", "+faststart", out)
		if b, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg can't make test videos here: %v %s", err, b)
		}
		b, _ := os.ReadFile(out)
		return b
	}
	person, _ := os.ReadFile(filepath.Join("..", "spec", "v1", "samples", "media", "person-market.jpg"))
	clip := mk("clip.mp4", "480x864", 2.5, false)
	clipSound := mk("clip-sound.mp4", "480x864", 2.5, true)
	args := func(video []byte, extra string) json.RawMessage {
		return json.RawMessage(`{` + extra + `"image":{"data":"` + base64.StdEncoding.EncodeToString(person) + `","mime_type":"image/jpeg"},"video":{"data":"` + base64.StdEncoding.EncodeToString(video) + `","mime_type":"video/mp4"}}`)
	}
	result := func(b []byte) []spec.ResultFile { return []spec.ResultFile{{MimeType: "video/mp4", Data: b}} }
	good := from("good.mp4", "clip.mp4", "720x1296", "", false)
	ctx := context.Background()
	for _, c := range []struct {
		name, kind string
		args       json.RawMessage
		out        []byte
		want       string
	}{
		{"recast keeps the video's shape, not the picture's", "video.recast", args(clip, ""), good, ""},
		{"recast keeps the video's sound", "video.recast", args(clipSound, ""), from("good-sound.mp4", "clip-sound.mp4", "720x1296", "", true), ""},
		{"recast loses the sound", "video.recast", args(clipSound, ""), from("lost.mp4", "clip-sound.mp4", "720x1296", "", false), "keep the sound"},
		{"recast adds sound", "video.recast", args(clip, ""), from("added.mp4", "clip.mp4", "720x1296", "", true), "add no sound"},
		{"recast changes the person in the middle", "video.recast", args(clip, ""), from("person.mp4", "clip.mp4", "720x1296", ",drawbox=x=200:y=200:w=320:h=1000:color=orange:t=fill", false), ""},
		{"recast takes another place", "video.recast", args(clip, ""), from("elsewhere.mp4", "clip.mp4", "720x1296", ",negate", false), "the video's place changed"},
		{"recast follows the picture", "video.recast", args(clip, ""), mk("square.mp4", "720x900", 2.5, false), "shape of the video it was given (480 by 864)"},
		{"recast too small", "video.recast", args(clip, ""), from("small.mp4", "clip.mp4", "480x864", "", false), "at least 720"},
		{"recast too short", "video.recast", args(mk("long.mp4", "480x864", 5, false), ""), good, "as long as the video it was given, 5.0 s"},
		{"restyle keeps the video's shape", "video.restyle", args(clip, ""), mk("restyled.mp4", "480x864", 2.5, false), ""},
		{"restyle another shape", "video.restyle", args(clip, ""), mk("wide.mp4", "864x480", 2.5, false), "shape of the video it was given"},
		{"motion of a short clip is as long as it", "video.motion", args(clip, `"duration_s":5,"aspect_ratio":"9:16",`), mk("motion.mp4", "720x1280", 2.5, false), ""},
		{"motion padded to duration_s", "video.motion", args(clip, `"duration_s":5,"aspect_ratio":"9:16",`), mk("motion5.mp4", "720x1280", 5, false), "at most duration_s 5"},
		{"motion still follows aspect_ratio", "video.motion", args(clip, `"aspect_ratio":"16:9",`), mk("motion-tall.mp4", "720x1280", 2.5, false), "aspect_ratio 16:9"},
	} {
		p, _ := videoProblem(ctx, c.kind, c.args, result(c.out))
		if (c.want == "") != (p == "") || !strings.Contains(p, c.want) {
			t.Errorf("%s: %q, want %q", c.name, p, c.want)
		}
	}
}
