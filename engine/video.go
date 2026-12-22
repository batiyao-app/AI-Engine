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

// videoProblem checks a video result as selftest does: its encoding, its
// length against duration_s and its shape against aspect_ratio or image.
// A warning when ffprobe isn't installed.
func videoProblem(ctx context.Context, args json.RawMessage, files []spec.ResultFile) (problem, warning string) {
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
	}
	_ = json.Unmarshal(args, &in)
	if in.Duration != nil && math.Abs(v.seconds-*in.Duration) > 1 {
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
