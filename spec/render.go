package spec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg" // the picture version's size
	_ "image/png"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
)

// RenderKind is the kind that renders any batiyao-layout/1 template, for
// "Make it for me" (Tool Spec 1.13): the layout, the files and fonts it
// names, the person's values and any step results in; one video or its
// picture version out. Its calls come from the sample layouts (RenderCases),
// not from the kind's own sample.
const RenderKind = "template.render"

// FontFile is one of Batiyao's shared fonts, as a render call carries it.
type FontFile struct {
	Data     []byte
	MimeType string // font/ttf or font/otf
}

// FontType is a font file's type from its first bytes: font/ttf, font/otf,
// or "" when it is neither.
func FontType(data []byte) string {
	switch {
	case len(data) < 4:
		return ""
	case bytes.Equal(data[:4], []byte{0, 1, 0, 0}) || string(data[:4]) == "true":
		return "font/ttf"
	case string(data[:4]) == "OTTO":
		return "font/otf"
	}
	return ""
}

type renderSample struct {
	name         string
	card, layout []byte
}

// renderSamples are the valid sample templates that have a layout, looks
// left out: the phone draws a look's words over its result (§162.9).
func renderSamples() ([]renderSample, error) {
	const dir = "v1/samples/templates/valid"
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		return nil, err
	}
	var out []renderSample
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".layout.json")
		if !ok {
			continue
		}
		l, err := files.ReadFile(path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		c, err := files.ReadFile(path.Join(dir, name+".card.json"))
		if err != nil {
			return nil, fmt.Errorf("layout sample %s has no card", name)
		}
		var look struct {
			Sentence json.RawMessage `json:"sentence"`
		}
		if json.Unmarshal(c, &look) == nil && look.Sentence != nil {
			continue
		}
		out = append(out, renderSample{name: name, card: c, layout: l})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

// RenderFonts are the shared fonts a render self-test sends: every font the
// sample layouts name, sorted, once.
func (s *Spec) RenderFonts() ([]string, error) {
	samples, err := renderSamples()
	if err != nil {
		return nil, err
	}
	var all []string
	for _, r := range samples {
		_, fonts, err := s.LayoutFiles(r.layout)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", r.name, err)
		}
		all = append(all, fonts...)
	}
	sort.Strings(all)
	return slices.Compact(all), nil
}

// renderMedia is the sample file sent for a file a layout names: by where
// it is used and its extension.
func renderMedia(name string, background bool) (file, mime string) {
	ext := strings.ToLower(path.Ext(name))
	switch {
	case ext == ".mp4":
		return "clip.mp4", "video/mp4"
	case ext == ".m4a":
		return "sound.m4a", "audio/mp4"
	case ext == ".mp3":
		return "sound.mp3", "audio/mpeg"
	case ext == ".wav":
		return "sound.wav", "audio/wav"
	case background:
		return "picture2.png", "image/png"
	}
	return "overlay.png", "image/png" // a picture over the canvas: mostly see-through
}

func inlineSample(file, mime, name string) (map[string]any, error) {
	data, err := files.ReadFile("v1/samples/media/" + file)
	if err != nil {
		return nil, err
	}
	return map[string]any{"data": base64.StdEncoding.EncodeToString(data), "mime_type": mime, "name": name}, nil
}

// RenderCases are the calls a self-test makes to a template.render tool:
// each sample layout as a video (when its canvas is one) and as its picture
// version, with every slot the layout draws and every step's result; and
// the first sample's picture version with no slots, so each missing value
// is drawn as its layer's when_missing says. fonts holds every font
// RenderFonts names.
func (s *Spec) RenderCases(fonts map[string]FontFile) ([]Case, error) {
	samples, err := renderSamples()
	if err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("no sample layouts")
	}
	var out []Case
	for i, r := range samples {
		if err := s.CheckLayout(r.layout, r.card); err != nil {
			return nil, fmt.Errorf("%s: %v", r.name, err)
		}
		c, _ := s.parseCard(r.card)
		l, _ := s.parseLayout(r.layout)
		names, fontIDs, _ := s.LayoutFiles(r.layout)
		inFiles := map[string]any{}
		for _, n := range names {
			bg := l.Background != nil && l.Background.File == n
			f, mt := renderMedia(n, bg)
			if bg && l.Background.Type == "video" {
				f, mt = "clip.mp4", "video/mp4"
			}
			if inFiles[n], err = inlineSample(f, mt, n); err != nil {
				return nil, err
			}
		}
		inFonts := map[string]any{}
		for _, id := range fontIDs {
			f, ok := fonts[id]
			if !ok || len(f.Data) == 0 {
				return nil, fmt.Errorf("no font %s for the sample %s", id, r.name)
			}
			inFonts[id] = map[string]any{"data": base64.StdEncoding.EncodeToString(f.Data), "mime_type": f.MimeType, "name": id + "." + strings.TrimPrefix(f.MimeType, "font/")}
		}
		slots := map[string]any{}
		steps := map[string]any{}
		for _, ly := range l.Layers {
			for _, k := range ly.uses() {
				if d, ok := c.Slots.Properties[k]; ok {
					v := c.sampleValue(k, d, false)
					if m, isFile := v.(map[string]any); isFile {
						mt, _ := m["mime_type"].(string)
						f := "picture.png"
						if strings.HasPrefix(mt, "video/") {
							f = "clip.mp4"
						} else {
							mt = "image/png"
						}
						if v, err = inlineSample(f, mt, k); err != nil {
							return nil, err
						}
					}
					slots[k] = v
					continue
				}
				for _, st := range c.Steps {
					if st.ID != k {
						continue
					}
					d, err := s.MCPKind(st.Kind)
					if err != nil {
						return nil, err
					}
					switch {
					case ly.Type == "text" || d.Output.Text:
						steps[k] = "words"
					case slices.Contains(d.Output.MimeTypes, "video/mp4"):
						steps[k], err = inlineSample("clip.mp4", "video/mp4", k)
					default:
						steps[k], err = inlineSample("picture.png", "image/png", k)
					}
					if err != nil {
						return nil, err
					}
				}
			}
		}
		var layout map[string]any
		_ = json.Unmarshal(r.layout, &layout)
		// Batiyao writes a person's colour into color and leaves recolor
		// out (1.14), so a renderer never sees it.
		if layers, ok := layout["layers"].([]any); ok {
			for _, ly := range layers {
				if m, ok := ly.(map[string]any); ok {
					delete(m, "recolor")
				}
			}
		}
		outputs := []string{"picture"}
		if l.Canvas.DurationMS != nil {
			outputs = []string{"video", "picture"}
		}
		for _, o := range outputs {
			in := map[string]any{"layout": layout, "files": inFiles, "fonts": inFonts, "slots": slots, "output": o}
			if len(steps) > 0 {
				in["steps"] = steps
			}
			args, _ := json.Marshal(in)
			out = append(out, Case{Name: r.name + ", " + o, Arguments: args})
			if i == 0 && o == "picture" && len(slots) > 0 {
				in["slots"] = map[string]any{}
				args, _ := json.Marshal(in)
				out = append(out, Case{Name: r.name + ", " + o + ", no slots", Arguments: args})
			}
		}
	}
	return out, nil
}

// uses are the slots and steps a layer draws: its source, and the {key}s
// of its words and of their replacement.
func (l layer) uses() []string {
	var keys []string
	if l.Source != nil {
		keys = append(keys, l.Source.Slot, l.Source.Step)
	}
	keys = append(keys, keysIn(l.Text)...)
	if l.Replacement != nil {
		keys = append(keys, keysIn(l.Replacement.Text)...)
	}
	return slices.DeleteFunc(keys, func(k string) bool { return k == "" })
}

// RenderCanvas is what a render call asks for: its output (video or
// picture) and the canvas's size, frame rate and length (0 for a picture
// canvas), and the moment of its picture version.
func RenderCanvas(args json.RawMessage) (output string, width, height, fps, durationMS, stillAtMS int, err error) {
	var in struct {
		Output string `json:"output"`
		Layout layout `json:"layout"`
	}
	if err = json.Unmarshal(args, &in); err != nil {
		return
	}
	c := in.Layout.Canvas
	output, width, height, fps = in.Output, c.Width, c.Height, c.FPS
	if c.DurationMS != nil {
		durationMS = *c.DurationMS
	}
	if c.StillAtMS != nil {
		stillAtMS = *c.StillAtMS
	}
	return
}

// RenderHasMusic says whether a render call's layout has music.
func RenderHasMusic(args json.RawMessage) bool {
	var in struct {
		Layout layout `json:"layout"`
	}
	_ = json.Unmarshal(args, &in)
	return in.Layout.Music != nil
}

// CheckRenderOutput says whether a template.render result is what the call
// asked for: one file, an MP4 for video, a JPEG or PNG of the canvas's size
// for picture. (A video's size, length and frame rate are checked by the
// engine's selftest, with ffprobe.)
func (s *Spec) CheckRenderOutput(args json.RawMessage, result json.RawMessage, fs []ResultFile) error {
	if err := s.CheckOutput(RenderKind, result, fs, args); err != nil {
		return err
	}
	output, w, h, _, _, _, err := RenderCanvas(args)
	if err != nil {
		return err
	}
	f := fs[0]
	if output == "video" {
		if f.MimeType != "video/mp4" {
			return fmt.Errorf("a video was asked for; got %s", f.MimeType)
		}
		return nil
	}
	if f.MimeType != "image/jpeg" && f.MimeType != "image/png" {
		return fmt.Errorf("the picture version was asked for; got %s", f.MimeType)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(f.Data))
	if err != nil {
		return fmt.Errorf("the picture can't be read: %v", err)
	}
	if cfg.Width != w || cfg.Height != h {
		return fmt.Errorf("the picture is %d by %d; the canvas is %d by %d", cfg.Width, cfg.Height, w, h)
	}
	return nil
}

// RenderReference is the reference render of a render case's sample (the
// picture version, drawn by examples/render-mcp), or nil when there is none:
// v1/samples/templates/renders/<sample>.jpg.
func RenderReference(caseName string) []byte {
	sample, _, _ := strings.Cut(caseName, ",")
	if strings.HasSuffix(caseName, "no slots") {
		return nil
	}
	data, err := files.ReadFile("v1/samples/templates/renders/" + sample + ".jpg")
	if err != nil {
		return nil
	}
	return data
}
