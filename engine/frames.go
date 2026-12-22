package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// frameDiffers is how many of a perceptual hash's 64 bits may differ before
// a frame no longer counts as the picture.
const frameDiffers = 12

// frameWarning says, for video.animate, whether the video opens on its
// picture itself (closes on it with frame last; opens on image and closes
// on end_image with end_image), comparing perceptual hashes made with
// ffmpeg, if this machine has it. "" when the frames match or the kind has
// no frames to check. A warning only: the spec's own check is on Batiyao.
func frameWarning(ctx context.Context, kind string, args json.RawMessage, files []spec.ResultFile) string {
	if kind != "video.animate" || len(files) != 1 {
		return ""
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "ffmpeg isn't installed here, so the frames weren't compared with the pictures"
	}
	var in struct {
		Image    struct{ Data string } `json:"image"`
		EndImage *struct {
			Data string
		} `json:"end_image"`
		Frame string `json:"frame"`
	}
	if json.Unmarshal(args, &in) != nil {
		return ""
	}
	dir, err := os.MkdirTemp("", "batiyao-frames-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(dir)
	write := func(name, b64 string) string {
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || os.WriteFile(filepath.Join(dir, name), b, 0o600) != nil {
			return ""
		}
		return filepath.Join(dir, name)
	}
	video := filepath.Join(dir, "result.mp4")
	if os.WriteFile(video, files[0].Data, 0o600) != nil {
		return ""
	}
	type want struct{ frame, picture, what string }
	var wants []want
	switch {
	case in.EndImage != nil:
		wants = []want{{"first", write("image", in.Image.Data), "image"}, {"last", write("end_image", in.EndImage.Data), "end_image"}}
	case in.Frame == "last":
		wants = []want{{"last", write("image", in.Image.Data), "image"}}
	default:
		wants = []want{{"first", write("image", in.Image.Data), "image"}}
	}
	var off []string
	for _, w := range wants {
		p, err1 := frameHash(ctx, ffmpeg, w.picture, "")
		v, err2 := frameHash(ctx, ffmpeg, video, w.frame)
		if err1 != nil || err2 != nil {
			return "the frames couldn't be compared: " + firstErr(err1, err2).Error()
		}
		if d := bits.OnesCount64(p ^ v); d > frameDiffers {
			verb := "open"
			if w.frame == "last" {
				verb = "close"
			}
			off = append(off, fmt.Sprintf("it doesn't %s on %s (its %s frame differs in %d of 64 hash bits)", verb, w.what, w.frame, d))
		}
	}
	if len(off) == 0 {
		return ""
	}
	return strings.Join(off, "; ") + ". In video.animate the pictures are literal frames; a model that only uses pictures as references for who appears belongs in video.generate with reference_images"
}

// frameHash is a 64-bit difference hash (dHash) of a picture, or of a
// video's first or last frame: the frame shrunk to 9×8 in grey, one bit
// per pair of neighbours.
func frameHash(ctx context.Context, ffmpeg, path, frame string) (uint64, error) {
	args := []string{"-v", "error"}
	switch frame {
	case "first":
		args = append(args, "-i", path, "-frames:v", "1")
	case "last":
		args = append(args, "-sseof", "-0.5", "-i", path)
	default:
		args = append(args, "-i", path)
	}
	args = append(args, "-vf", "scale=9:8:flags=area,format=gray", "-f", "rawvideo", "pipe:")
	out, err := exec.CommandContext(ctx, ffmpeg, args...).Output()
	if err != nil {
		return 0, fmt.Errorf("ffmpeg: %v", err)
	}
	if len(out) < 72 {
		return 0, fmt.Errorf("ffmpeg gave no frame")
	}
	px := out[len(out)-72:] // the last frame read
	var h uint64
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			h <<= 1
			if px[y*9+x] < px[y*9+x+1] {
				h |= 1
			}
		}
	}
	return h, nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
