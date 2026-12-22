package comfyui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// tools are ffmpeg and ffprobe, which the adapter needs.
type tools struct{ ffmpeg, ffprobe string }

func findTools() (tools, error) {
	f, err1 := exec.LookPath("ffmpeg")
	p, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		return tools{}, errors.New("the ComfyUI adapter needs ffmpeg and ffprobe (with libx264): install ffmpeg")
	}
	return tools{f, p}, nil
}

type media struct {
	W, H  int
	FPS   float64
	Dur   float64
	Audio bool
}

func (t tools) probe(ctx context.Context, path string) (media, error) {
	out, err := exec.CommandContext(ctx, t.ffprobe, "-v", "error", "-show_entries",
		"stream=codec_type,width,height,avg_frame_rate,r_frame_rate:format=duration", "-of", "json", path).Output()
	if err != nil {
		return media{}, errors.New("ffprobe can't read it")
	}
	var r struct {
		Streams []struct {
			Type string `json:"codec_type"`
			W    int    `json:"width"`
			H    int    `json:"height"`
			Avg  string `json:"avg_frame_rate"`
			Rate string `json:"r_frame_rate"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return media{}, err
	}
	var m media
	for _, s := range r.Streams {
		switch s.Type {
		case "video":
			if m.W == 0 {
				m.W, m.H = s.W, s.H
				if m.FPS = rate(s.Avg); m.FPS == 0 {
					m.FPS = rate(s.Rate)
				}
			}
		case "audio":
			m.Audio = true
		}
	}
	m.Dur, _ = strconv.ParseFloat(r.Format.Duration, 64)
	if m.W == 0 || m.H == 0 {
		return media{}, errors.New("it has no picture")
	}
	return m, nil
}

func rate(s string) float64 {
	n, d, ok := strings.Cut(s, "/")
	a, _ := strconv.ParseFloat(n, 64)
	if !ok {
		return a
	}
	b, _ := strconv.ParseFloat(d, 64)
	if b == 0 {
		return 0
	}
	return a / b
}

func even(f float64) int { return int(math.Round(f/2)) * 2 }

// outSize is the size Batiyao's rules ask for a shape (width/height): the
// short side at least 720 (more if the video has more), the long side at
// most 1920.
func outSize(ratio float64, srcShort int) (int, int) {
	r := ratio
	if r < 1 {
		r = 1 / r
	}
	short := float64(max(720, srcShort))
	long := short * r
	if long > 1920 {
		long = 1920
		short = long / r
	}
	if ratio >= 1 {
		return even(long), even(short)
	}
	return even(short), even(long)
}

// workflowSize is the size to ask a video.animate workflow for: the
// picture's shape with the owner's long side, in steps of 16.
func workflowSize(pw, ph, long int) (int, int) {
	step := func(f float64) int { return max(16, int(math.Round(f/16))*16) }
	if pw >= ph {
		return step(float64(long)), step(float64(long) * float64(ph) / float64(pw))
	}
	return step(float64(long) * float64(pw) / float64(ph)), step(float64(long))
}

// normalise makes the workflow's video meet Batiyao's rules (section 4):
// H.264 yuv420p, 24 to 30 fps, the shape asked within 1%, the short side
// at least 720 and the long side at most 1920, faststart, AAC only if it
// has sound, and none of the file's metadata (ComfyUI can write the
// workflow and the prompt into it). reverse plays it backwards.
func (t tools) normalise(ctx context.Context, in, out string, ratio float64, reverse bool) (media, error) {
	src, err := t.probe(ctx, in)
	if err != nil {
		return media{}, &errComfy{"the workflow's output isn't a video ffprobe can read"}
	}
	w, h := outSize(ratio, min(src.W, src.H))
	var vf []string
	if reverse {
		vf = append(vf, "reverse")
	}
	switch {
	case src.FPS < 24:
		vf = append(vf, "fps=24")
	case src.FPS > 30.01:
		vf = append(vf, "fps=30")
	}
	vf = append(vf, fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase:flags=lanczos,crop=%d:%d,setsar=1,format=yuv420p", w, h, w, h))
	args := []string{"-v", "error", "-y", "-i", in, "-map", "0:v:0", "-vf", strings.Join(vf, ","),
		"-c:v", "libx264", "-preset", "medium", "-crf", "20", "-profile:v", "high", "-pix_fmt", "yuv420p", "-tag:v", "avc1"}
	if src.Audio {
		args = append(args, "-map", "0:a:0", "-c:a", "aac", "-b:a", "160k")
		if reverse {
			args = append(args, "-af", "areverse")
		}
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-map_metadata", "-1", "-map_chapters", "-1", "-movflags", "+faststart", out)
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, t.ffmpeg, args...)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return media{}, ctx.Err()
		}
		if strings.Contains(stderr.String(), "libx264") || strings.Contains(stderr.String(), "Unknown encoder") {
			return media{}, errors.New("this ffmpeg has no libx264 (H.264) encoder: install an ffmpeg with it")
		}
		return media{}, fmt.Errorf("ffmpeg couldn't convert the workflow's video: %s", firstLine(stderr.String()))
	}
	return t.probe(ctx, out)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
