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
// a frame no longer counts as the picture; toneDiffers is how far apart
// (0 to 255) the two may be on average in grey, since the hash alone
// doesn't see a picture faded almost away.
const (
	frameDiffers = 12
	toneDiffers  = 32
)

// frameWarning compares a video's opening and closing frames with the
// pictures it was given, with perceptual hashes made with ffmpeg, if this
// machine has it. video.animate must open on image itself (close on it
// with frame last; open on image and close on end_image with end_image);
// video.generate must not open or close on a reference used unchanged. A
// picture of another shape is first fitted inside the frame, as the tool
// may letterbox it. "" when all is well or there is nothing to compare. A
// warning only: it is the tool's own check, not Batiyao's.
func frameWarning(ctx context.Context, kind string, args json.RawMessage, files []spec.ResultFile) string {
	if (kind != "video.animate" && kind != "video.generate") || len(files) != 1 {
		return ""
	}
	type pic struct{ Data string }
	var in struct {
		Image      *pic   `json:"image"`
		EndImage   *pic   `json:"end_image"`
		Frame      string `json:"frame"`
		References []pic  `json:"reference_images"`
	}
	if json.Unmarshal(args, &in) != nil || (kind == "video.animate" && in.Image == nil) || (kind == "video.generate" && len(in.References) == 0) {
		return ""
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "ffmpeg isn't installed here, so the frames weren't compared with the pictures"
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
	fit := ""
	if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
		if p, err := probeVideo(ctx, ffprobe, video); err == nil && p.width > 0 {
			fit = fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:black,", p.width, p.height, p.width, p.height)
		}
	}
	// distance is how many hash bits differ; a frame that doesn't look
	// like the picture in tone counts as wholly different (64).
	distance := func(picture, frame string) (int, error) {
		p, pt, err1 := frameHash(ctx, ffmpeg, picture, "", fit)
		v, vt, err2 := frameHash(ctx, ffmpeg, video, frame, "")
		if err := firstErr(err1, err2); err != nil {
			return 0, err
		}
		tone := 0
		for i := range pt {
			tone += max(int(pt[i])-int(vt[i]), int(vt[i])-int(pt[i]))
		}
		if tone/len(pt) > toneDiffers {
			return 64, nil
		}
		return bits.OnesCount64(p ^ v), nil
	}
	verb := map[string]string{"first": "open", "last": "close"}
	var off []string
	if kind == "video.generate" {
		for i, r := range in.References {
			path := write(fmt.Sprintf("reference%d", i+1), r.Data)
			for _, frame := range []string{"first", "last"} {
				d, err := distance(path, frame)
				if err != nil {
					return "the frames couldn't be compared: " + err.Error()
				}
				if d <= frameDiffers {
					off = append(off, fmt.Sprintf("it %ss on reference %d unchanged (its %s frame differs in only %d of 64 hash bits)", verb[frame], i+1, frame, d))
				}
			}
		}
		if len(off) == 0 {
			return ""
		}
		return strings.Join(off, "; ") + ". In video.generate the references guide who or what appears; the video doesn't open or close on one used unchanged (that is video.animate)"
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
	for _, w := range wants {
		d, err := distance(w.picture, w.frame)
		if err != nil {
			return "the frames couldn't be compared: " + err.Error()
		}
		if d > frameDiffers {
			off = append(off, fmt.Sprintf("it doesn't %s on %s (its %s frame differs in %d of 64 hash bits)", verb[w.frame], w.what, w.frame, d))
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
// fit, for a picture, first fits it inside the video's frame. It also
// gives the 9×8 grey thumbnail the hash was made from.
func frameHash(ctx context.Context, ffmpeg, path, frame, fit string) (uint64, []byte, error) {
	args := []string{"-v", "error"}
	switch frame {
	case "first":
		args = append(args, "-i", path, "-frames:v", "1")
	case "last":
		args = append(args, "-sseof", "-0.5", "-i", path)
	default:
		args = append(args, "-i", path)
	}
	args = append(args, "-vf", fit+"scale=9:8:flags=area,format=gray", "-f", "rawvideo", "pipe:")
	out, err := exec.CommandContext(ctx, ffmpeg, args...).Output()
	if err != nil {
		return 0, nil, fmt.Errorf("ffmpeg: %v", err)
	}
	if len(out) < 72 {
		return 0, nil, fmt.Errorf("ffmpeg gave no frame")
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
	return h, px, nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
