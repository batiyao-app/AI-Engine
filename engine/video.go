package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg" // picture shapes for the aspect check
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// What a video result must be (tested by selftest with ffprobe; Batiyao
// itself checks only the file count, types and bytes): H.264 (avc1),
// yuv420p, 24 to 30 fps, at most 1920 on the long side, moov before the
// media (faststart), AAC if it has sound; duration_s long, within a
// second; and the shape aspect_ratio asks for, or else image's.

type videoInfo struct {
	width, height int
	seconds       float64
	codec, tag    string
	pixFmt        string
	fps           float64
	audio         []string
}

// probeVideo reads a video's first video stream, its sound and its length.
func probeVideo(ctx context.Context, ffprobe, path string) (videoInfo, error) {
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries",
		"stream=codec_type,codec_name,codec_tag_string,width,height,pix_fmt,avg_frame_rate:format=duration", "-of", "json", path).Output()
	if err != nil {
		return videoInfo{}, err
	}
	var p struct {
		Streams []struct {
			Type   string `json:"codec_type"`
			Codec  string `json:"codec_name"`
			Tag    string `json:"codec_tag_string"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
			PixFmt string `json:"pix_fmt"`
			FPS    string `json:"avg_frame_rate"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		return videoInfo{}, err
	}
	var v videoInfo
	found := false
	for _, s := range p.Streams {
		switch {
		case s.Type == "video" && !found:
			found = true
			v.width, v.height, v.codec, v.tag, v.pixFmt = s.Width, s.Height, s.Codec, s.Tag, s.PixFmt
			if n, d, ok := strings.Cut(s.FPS, "/"); ok {
				a, _ := strconv.ParseFloat(n, 64)
				b, _ := strconv.ParseFloat(d, 64)
				if b > 0 {
					v.fps = a / b
				}
			}
		case s.Type == "audio":
			v.audio = append(v.audio, s.Codec)
		}
	}
	if !found {
		return videoInfo{}, fmt.Errorf("no video stream")
	}
	if v.seconds, err = strconv.ParseFloat(strings.TrimSpace(p.Format.Duration), 64); err != nil || math.IsNaN(v.seconds) {
		return videoInfo{}, fmt.Errorf("no length")
	}
	return v, nil
}

// encodingProblem says what of a video's encoding every phone can't play.
func encodingProblem(v videoInfo, data []byte) string {
	switch {
	case v.codec != "h264" || v.tag != "avc1":
		return fmt.Sprintf("the video is %s (%s); it must be H.264 (avc1)", v.codec, v.tag)
	case v.pixFmt != "yuv420p":
		return fmt.Sprintf("the video is %s; it must be yuv420p", v.pixFmt)
	case v.fps < 23.9 || v.fps > 30.01:
		return fmt.Sprintf("the video is %.2f fps; it must be 24 to 30", v.fps)
	case max(v.width, v.height) > 1920:
		return fmt.Sprintf("the video is %d by %d; at most 1920 on the long side", v.width, v.height)
	case !faststart(data):
		return "the video's moov comes after its media; encode with -movflags +faststart"
	}
	for _, a := range v.audio {
		if a != "aac" {
			return fmt.Sprintf("the sound is %s; it must be AAC", a)
		}
	}
	return ""
}

// faststart says whether an MP4's moov box comes before its mdat.
func faststart(data []byte) bool {
	for i := 0; i+8 <= len(data); {
		size := uint64(binary.BigEndian.Uint32(data[i:]))
		typ := string(data[i+4 : i+8])
		switch typ {
		case "moov":
			return true
		case "mdat":
			return false
		}
		switch size {
		case 0:
			return false
		case 1:
			if i+16 > len(data) {
				return false
			}
			size = binary.BigEndian.Uint64(data[i+8:])
		}
		if size < 8 || uint64(i)+size > uint64(len(data)) {
			return false
		}
		i += int(size)
	}
	return false
}

// videoProblem checks a video result as selftest does (MCP-INTERFACE.md
// §4): its encoding; its length against duration_s, or for the kinds that
// take a video, against that video; its shape against aspect_ratio or
// image, or the video's for video.restyle and video.recast; and
// video.recast's sound. A warning when ffprobe isn't installed.
func videoProblem(ctx context.Context, kind string, args json.RawMessage, files []spec.ResultFile) (problem, warning string) {
	if len(files) != 1 || files[0].MimeType != "video/mp4" {
		return "", ""
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return "", "ffprobe isn't installed here, so the video's encoding, length and shape weren't checked"
	}
	dir, err := os.MkdirTemp("", "batiyao-video-")
	if err != nil {
		return "", ""
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "result.mp4")
	if os.WriteFile(path, files[0].Data, 0o600) != nil {
		return "", ""
	}
	v, err := probeVideo(ctx, ffprobe, path)
	if err != nil {
		return "the video can't be read: " + err.Error(), ""
	}
	if p := encodingProblem(v, files[0].Data); p != "" {
		return p, ""
	}
	var in struct {
		Duration *float64 `json:"duration_s"`
		Aspect   string   `json:"aspect_ratio"`
		Image    *struct {
			Data string `json:"data"`
		} `json:"image"`
		Video *struct {
			Data string `json:"data"`
		} `json:"video"`
	}
	_ = json.Unmarshal(args, &in)
	p, length, shape := givenVideoProblem(ctx, ffprobe, dir, kind, in.Duration, in.Video, v)
	if p != "" || shape {
		return p, ""
	}
	if !length && in.Duration != nil && math.Abs(v.seconds-*in.Duration) > 1 {
		return fmt.Sprintf("the video is %.1f s; duration_s asked for %g (within a second)", v.seconds, *in.Duration), ""
	}
	want, what := 0.0, ""
	if w, h, ok := strings.Cut(in.Aspect, ":"); ok {
		a, _ := strconv.ParseFloat(w, 64)
		b, _ := strconv.ParseFloat(h, 64)
		if b > 0 {
			want, what = a/b, "aspect_ratio "+in.Aspect
		}
	} else if in.Image != nil {
		if b, err := base64.StdEncoding.DecodeString(in.Image.Data); err == nil {
			if cfg, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil && cfg.Height > 0 {
				want, what = float64(cfg.Width)/float64(cfg.Height), fmt.Sprintf("image's shape (%d by %d)", cfg.Width, cfg.Height)
			}
		}
	}
	if got := float64(v.width) / float64(v.height); want > 0 && math.Abs(got-want)/want > 0.02 {
		return fmt.Sprintf("the video is %d by %d; it should follow %s", v.width, v.height, what), ""
	}
	return "", ""
}

// givenVideoProblem checks a result against the video its kind took
// (MCP-INTERFACE.md §4): video.motion is as long as it, at most duration_s
// (15 s without); video.restyle and video.recast cover it up to its first
// 30 s and keep its shape; video.recast's short side is at least 720 and it
// keeps the video's sound, or has none. length and shape say what was
// settled here: video.motion's shape is still aspect_ratio's or image's.
func givenVideoProblem(ctx context.Context, ffprobe, dir, kind string, duration *float64, video *struct {
	Data string `json:"data"`
}, out videoInfo) (problem string, length, shape bool) {
	upTo := map[string]float64{"video.motion": 15, "video.restyle": 30, "video.recast": 30}[kind]
	if upTo == 0 || video == nil {
		return "", false, false
	}
	b, err := base64.StdEncoding.DecodeString(video.Data)
	if err != nil {
		return "", false, false
	}
	path := filepath.Join(dir, "given.mp4")
	if os.WriteFile(path, b, 0o600) != nil {
		return "", false, false
	}
	given, err := probeVideo(ctx, ffprobe, path)
	if err != nil || given.height == 0 || out.height == 0 {
		return "", false, false
	}
	what := fmt.Sprintf("its first %g s", upTo)
	if kind == "video.motion" && duration != nil {
		upTo, what = *duration, fmt.Sprintf("duration_s %g", *duration)
	}
	if long := min(given.seconds, upTo); math.Abs(out.seconds-long) > 1 {
		return fmt.Sprintf("the video is %.1f s; it should be as long as the video it was given, %.1f s, at most %s (within a second)", out.seconds, given.seconds, what), true, false
	}
	if kind == "video.motion" {
		return "", true, false
	}
	want, got := float64(given.width)/float64(given.height), float64(out.width)/float64(out.height)
	if math.Abs(got-want)/want > 0.02 {
		return fmt.Sprintf("the video is %d by %d; it should keep the shape of the video it was given (%d by %d)", out.width, out.height, given.width, given.height), true, true
	}
	if kind != "video.recast" {
		return "", true, true
	}
	switch {
	case min(out.width, out.height) < 720:
		return fmt.Sprintf("the video is %d by %d; its short side should be at least 720", out.width, out.height), true, true
	case len(given.audio) == 0 && len(out.audio) > 0:
		return "the video has sound, but the video it was given has none; add no sound", true, true
	case len(given.audio) > 0 && len(out.audio) == 0:
		return "the video has no sound; keep the sound of the video it was given", true, true
	}
	return placeProblem(ctx, path, filepath.Join(dir, "result.mp4"), given), true, true
}

// placeDiffers is how far, out of 255 on average, the edges of a
// video.recast's frames may be from its video's: codec loss and a model's
// own redrawing stay well under it; another place is far over it.
const placeDiffers = 24

// placeProblem checks that a video.recast kept its video's place: the
// frames' left and right sixths and top tenth, where the sample's person
// never comes, compared with the video's, a few frames a second, shrunk
// to 32 wide in colour.
func placeProblem(ctx context.Context, givenPath, resultPath string, given videoInfo) string {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil || given.width == 0 {
		return ""
	}
	w, h := 32, max(2, int(math.Round(32*float64(given.height)/float64(given.width))))
	frames := func(path string) ([]byte, error) {
		return exec.CommandContext(ctx, ffmpeg, "-v", "error", "-i", path, "-an", "-vf",
			fmt.Sprintf("fps=4,scale=%d:%d:flags=area,format=rgb24", w, h), "-f", "rawvideo", "pipe:").Output()
	}
	a, err1 := frames(givenPath)
	b, err2 := frames(resultPath)
	if firstErr(err1, err2) != nil {
		return ""
	}
	size := w * h * 3
	n := min(len(a), len(b)) / size
	sum, count := 0, 0
	for f := 0; f < n; f++ {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if x >= w/6 && x < w-w/6 && y >= h/10 {
					continue
				}
				for c := 0; c < 3; c++ {
					i := f*size + (y*w+x)*3 + c
					sum += max(int(a[i])-int(b[i]), int(b[i])-int(a[i]))
					count++
				}
			}
		}
	}
	if count == 0 || sum/count <= placeDiffers {
		return ""
	}
	return fmt.Sprintf("the video's place changed: at the edges of its frames, where the sample's person never comes, it differs from the video it was given by %d of 255 on average (at most %d); keep the video's place and change only the person, taking nothing from the picture's background", sum/count, placeDiffers)
}
