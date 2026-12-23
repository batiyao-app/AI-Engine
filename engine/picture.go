package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"  // picture formats a reference may come in
	_ "image/jpeg" // a JPEG has no alpha: always opaque
	_ "image/png"
	"log"
	"math"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// A picture result is opaque: MCP-INTERFACE.md §4 says results carry no
// alpha, made exact in engine 0.24.0 (the server's decision, 2026-12-23):
// every pixel of an image.generate or image.edit result is opaque, but for
// image.edit's remove_background. A see-through pixel is one below alpha
// 250, and up to 0.1% of the picture may be (a soft corner). An
// image.generate with an aspect_ratio follows it within 2%; an image.edit
// that changes or restyles keeps the first picture's shape, or is warned
// about. selftest and add's try fail on a problem; a live result is
// delivered as it is, with a warning in this machine's log.

const (
	seeThroughBelow = 250   // alpha out of 255
	seeThroughShare = 0.001 // of the picture's pixels
)

// pictureProblem checks a picture result as selftest does: each picture
// (image.generate makes up to four), naming which one when there are more.
func pictureProblem(kind string, args json.RawMessage, files []spec.ResultFile) (problem, warning string) {
	if kind != "image.generate" && kind != "image.edit" {
		return "", ""
	}
	var warnings []string
	for i, f := range files {
		if !strings.HasPrefix(f.MimeType, "image/") {
			continue
		}
		which := ""
		if len(files) > 1 {
			which = fmt.Sprintf("picture %d of %d: ", i+1, len(files))
		}
		p, w := onePicture(kind, args, f)
		if p != "" {
			return which + p, ""
		}
		if w != "" {
			warnings = append(warnings, which+w)
		}
	}
	return "", strings.Join(warnings, "; ")
}

// onePicture checks one picture of a result.
func onePicture(kind string, args json.RawMessage, f spec.ResultFile) (problem, warning string) {
	var in struct {
		Aspect    string `json:"aspect_ratio"`
		Operation string `json:"operation"`
		Images    []struct {
			Data string `json:"data"`
		} `json:"images"`
	}
	_ = json.Unmarshal(args, &in)
	if f.MimeType == "image/webp" {
		return "", "the picture is WebP, which this engine can't read, so its see-through parts and shape weren't checked"
	}
	var cfg image.Config
	var err error
	if kind != "image.edit" || in.Operation != "remove_background" {
		var share float64
		var edges bool
		cfg, share, edges, err = seeThrough(f.Data, f.MimeType)
		if err != nil {
			return "the picture can't be read: " + err.Error(), ""
		}
		if share > seeThroughShare {
			where := "parts of it"
			if edges {
				where = "its edges"
			}
			return fmt.Sprintf("%s of the picture is see-through (%s): fill the whole picture", percent(share), where), ""
		}
	} else if cfg, _, err = image.DecodeConfig(bytes.NewReader(f.Data)); err != nil {
		return "the picture can't be read: " + err.Error(), ""
	}
	if cfg.Height == 0 {
		return "", ""
	}
	got := float64(cfg.Width) / float64(cfg.Height)
	switch {
	case kind == "image.generate":
		if w, h, ok := strings.Cut(in.Aspect, ":"); ok {
			a, _ := strconv.ParseFloat(w, 64)
			b, _ := strconv.ParseFloat(h, 64)
			if b > 0 && a > 0 && math.Abs(got-a/b)/(a/b) > 0.02 {
				return fmt.Sprintf("the picture is %d by %d; it should follow aspect_ratio %s", cfg.Width, cfg.Height, in.Aspect), ""
			}
		}
	case in.Operation == "" || in.Operation == "change" || in.Operation == "restyle":
		if len(in.Images) == 0 {
			break
		}
		b, err := base64.StdEncoding.DecodeString(in.Images[0].Data)
		if err != nil {
			break
		}
		if first, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil && first.Height > 0 {
			want := float64(first.Width) / float64(first.Height)
			if math.Abs(got-want)/want > 0.02 {
				return "", fmt.Sprintf("the picture is %d by %d, another shape than the first picture (%d by %d)", cfg.Width, cfg.Height, first.Width, first.Height)
			}
		}
	}
	return "", ""
}

// seeThrough reads a picture's size and the share of its pixels below
// alpha 250, and whether its four corners are see-through. A JPEG has no
// alpha; a picture its decoder knows is opaque isn't counted.
func seeThrough(data []byte, mime string) (cfg image.Config, share float64, edges bool, err error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return cfg, 0, false, err
	}
	if format == "jpeg" || mime == "image/jpeg" {
		return cfg, 0, false, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return cfg, 0, false, err
	}
	if o, ok := img.(interface{ Opaque() bool }); ok && o.Opaque() {
		return cfg, 0, false, nil
	}
	share, edges = alphaShare(img)
	return cfg, share, edges, nil
}

func alphaShare(img image.Image) (share float64, edges bool) {
	b := img.Bounds()
	if b.Empty() {
		return 0, false
	}
	const below = seeThroughBelow * 257 // in 16-bit
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a < below {
				n++
			}
		}
	}
	clear := func(x, y int) bool { _, _, _, a := img.At(x, y).RGBA(); return a < below }
	edges = clear(b.Min.X, b.Min.Y) && clear(b.Max.X-1, b.Min.Y) && clear(b.Min.X, b.Max.Y-1) && clear(b.Max.X-1, b.Max.Y-1)
	return float64(n) / float64(b.Dx()*b.Dy()), edges
}

func percent(f float64) string {
	p := f * 100
	if p >= 1 {
		return fmt.Sprintf("%.0f%%", p)
	}
	return fmt.Sprintf("%.1f%%", p)
}

// notePicture checks a live picture result and only logs what selftest
// would fail or warn about: it is delivered as it is (never failed, which
// would rest the machine; never flattened, which would hide the fault).
// The log names the tool and the problem, never the picture or prompt.
func notePicture(taskID string, t EnrolledTool, args, raw json.RawMessage) {
	if t.Kind != "image.generate" && t.Kind != "image.edit" {
		return
	}
	_, files, err := spec.FromMCP(t.Kind, t.Model, raw)
	if err != nil {
		return
	}
	if p, w := pictureProblem(t.Kind, args, files); p != "" {
		log.Printf("task %s: %s's picture went to Batiyao as it is, but %s; fix the tool (batiyao-engine selftest -- %s shows it)", taskID, t.ID(), p, t.Server)
	} else if w != "" {
		log.Printf("task %s: %s's picture: %s", taskID, t.ID(), w)
	}
}
