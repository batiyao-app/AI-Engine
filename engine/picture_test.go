package engine

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// picture makes a w by h PNG, opaque inside box (all of it when box is
// empty) and fully see-through outside.
func picture(t *testing.T, w, h int, box image.Rectangle) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if box.Empty() || image.Pt(x, y).In(box) {
				img.Set(x, y, color.NRGBA{200, 120, 40, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngFile(data []byte) []spec.ResultFile {
	return []spec.ResultFile{{Name: "result.png", MimeType: "image/png", Data: data}}
}

func args(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPictureProblem(t *testing.T) {
	full := picture(t, 90, 160, image.Rectangle{})
	// The phone's report: only a centred box of 768 by 1360 is opaque.
	boxed := picture(t, 768/4, 1360/4, image.Rect(155/4, 383/4, 613/4, 1224/4))
	ref := base64.StdEncoding.EncodeToString(picture(t, 60, 80, image.Rectangle{})) // 3:4

	cases := []struct {
		name, kind string
		args       map[string]any
		files      []spec.ResultFile
		problem    string // a part of it; "" for none
		warning    string
	}{
		{"opaque at the asked shape", "image.generate", map[string]any{"aspect_ratio": "9:16"}, pngFile(full), "", ""},
		{"see-through edges", "image.generate", map[string]any{"aspect_ratio": "9:16"}, pngFile(boxed), "of the picture is see-through (its edges): fill the whole picture", ""},
		{"see-through edges in an edit", "image.edit", map[string]any{"operation": "change"}, pngFile(boxed), "(its edges)", ""},
		{"remove_background may be see-through", "image.edit", map[string]any{"operation": "remove_background"}, pngFile(boxed), "", ""},
		{"another shape than asked", "image.generate", map[string]any{"aspect_ratio": "3:4"}, pngFile(full), "it should follow aspect_ratio 3:4", ""},
		{"a change of shape is only a warning", "image.edit", map[string]any{"images": []map[string]any{{"data": ref}}}, pngFile(full), "", "another shape than the first picture (60 by 80)"},
		{"extend says nothing of shape", "image.edit", map[string]any{"operation": "extend", "images": []map[string]any{{"data": ref}}}, pngFile(full), "", ""},
		{"WebP isn't read", "image.generate", map[string]any{}, []spec.ResultFile{{MimeType: "image/webp", Data: []byte("RIFF")}}, "", "weren't checked"},
		{"other kinds aren't looked at", "video.generate", map[string]any{}, pngFile(boxed), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, w := pictureProblem(c.kind, args(t, c.args), c.files)
			if c.problem == "" && p != "" || c.problem != "" && !strings.Contains(p, c.problem) {
				t.Errorf("problem %q, want %q", p, c.problem)
			}
			if c.warning == "" && w != "" || c.warning != "" && !strings.Contains(w, c.warning) {
				t.Errorf("warning %q, want %q", w, c.warning)
			}
		})
	}
	p, _ := pictureProblem("image.generate", nil, pngFile(boxed))
	if !strings.HasPrefix(p, "63% ") {
		t.Errorf("the share: %q", p)
	}
}

// One soft corner pixel is fine; a few rows are not. A JPEG and a PNG
// whose alpha is all opaque pass.
func TestPictureSeeThroughShare(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.SetNRGBA(0, 0, color.NRGBA{255, 255, 255, 120})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	if p, _ := pictureProblem("image.generate", nil, pngFile(b.Bytes())); p != "" {
		t.Errorf("one pixel in 10000: %q", p)
	}
	for x := 0; x < 100; x++ {
		img.SetNRGBA(x, 50, color.NRGBA{255, 255, 255, 249})
	}
	b.Reset()
	_ = png.Encode(&b, img)
	if p, _ := pictureProblem("image.generate", nil, pngFile(b.Bytes())); !strings.Contains(p, "1% of the picture is see-through (parts of it)") {
		t.Errorf("a row: %q", p)
	}

	b.Reset()
	_ = jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 32, 32)), nil)
	if p, w := pictureProblem("image.generate", nil, []spec.ResultFile{{MimeType: "image/jpeg", Data: b.Bytes()}}); p != "" || w != "" {
		t.Errorf("a JPEG: %q %q", p, w)
	}
	if p, _ := pictureProblem("image.generate", nil, pngFile([]byte("not a picture"))); !strings.HasPrefix(p, "the picture can't be read") {
		t.Errorf("unreadable: %q", p)
	}
}
