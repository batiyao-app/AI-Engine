package spec

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path"
	"sort"
	"strings"
)

// sampleMedia are small files the self-check sends in place of a person's.
var sampleMedia = map[string]string{
	"image/png": "picture.png", "image/jpeg": "picture.png", "image/webp": "picture.png",
	"audio/wav": "sound.wav", "audio/mpeg": "sound.mp3", "audio/mp4": "sound.m4a",
	"video/mp4": "clip.mp4",
}

// sampleText is the sample's words in a tool's own language, where the
// sample has words to say.
var sampleText = map[string]string{
	"hi": "बतियाओ की ओर से नमस्ते।", "my": "မင်္ဂလာပါ။", "es": "Hola desde Batiyao.", "fr": "Bonjour de la part de Batiyao.",
	"de": "Hallo von Batiyao.", "pt": "Olá do Batiyao.", "ja": "バティヤオからこんにちは。", "zh": "来自Batiyao的问候。",
}

// SampleArgumentsIn is SampleArguments in a tool's own language (one it
// declares in _meta batiyao/languages): the language input, and the words
// where the sample says some.
func (s *Spec) SampleArgumentsIn(kind, lang string) (json.RawMessage, error) {
	return s.SampleArgumentsFor(kind, lang, nil)
}

// SampleArgumentsFor is SampleArgumentsIn for a tool that takes the given
// optional inputs (Takes): the sample keeps those of them it has, and
// leaves out the rest.
func (s *Spec) SampleArgumentsFor(kind, lang string, takes []string) (json.RawMessage, error) {
	return s.sampleFor(kind, lang, takes, nil, nil)
}

// SampleArgumentsForTool is the sample a tool is tried with: in lang, with
// the optional inputs its inputSchema lists (Takes), each list cut to the
// tool's limit (Limits), and each narrowed input at a value it takes
// (Choices).
func (s *Spec) SampleArgumentsForTool(kind, lang string, toolSchema json.RawMessage) (json.RawMessage, error) {
	return s.sampleFor(kind, lang, s.Takes(kind, toolSchema), s.Limits(kind, toolSchema), s.Choices(kind, toolSchema))
}

// SampleArguments is a kind's sample request as the MCP arguments a tool
// receives: files inline (small samples of the right type), no "model",
// and none of the kind's optional inputs.
func (s *Spec) SampleArguments(kind string) (json.RawMessage, error) {
	return s.sampleFor(kind, "", nil, nil, nil)
}

// sampleFor reads a kind's valid sample, which carries every optional
// input, keeps only the optional inputs in takes, cuts each list to its
// limit, puts a value the tool takes in each narrowed input, and inlines it
// in lang.
func (s *Spec) sampleFor(kind, lang string, takes []string, limits map[string]int, choices map[string][]any) (json.RawMessage, error) {
	inputs, err := sampleInputs(kind)
	if err != nil {
		return nil, err
	}
	keep := map[string]bool{}
	for _, t := range takes {
		keep[t] = true
	}
	for _, o := range s.optional[kind] {
		if !keep[o] {
			delete(inputs, o)
		}
	}
	for _, o := range s.alone(kind, takes) {
		delete(inputs, o)
	}
	for name, n := range limits {
		if items, ok := inputs[name].([]any); ok && len(items) > n {
			inputs[name] = items[:n]
		}
	}
	fitChoices(inputs, choices)
	suitReference(inputs)
	inLanguage(kind, inputs, lang)
	return inlineArgs(inputs)
}

// inLanguage puts a sample in a tool's own language, lang: the language
// input, and the words where the sample says some. "" leaves it as it is,
// and so does a kind whose sample has no words in a language.
func inLanguage(kind string, inputs map[string]any, lang string) {
	if lang == "" {
		return
	}
	if kind == "text.transform" && lang != "hi" {
		inputs["instruction"] = "Make it shorter." // the sample's asks for Hindi
	} else if _, ok := inputs["language"]; !ok && kind != "text.transform" {
		return
	}
	inputs["language"] = lang
	if t, ok := sampleText[lang]; ok {
		if _, has := inputs["text"]; has {
			inputs["text"] = t
		}
	}
}

// sampleInputs reads a kind's valid sample inputs (files as Batiyao links),
// without "model".
func sampleInputs(kind string) (map[string]any, error) {
	raw, err := files.ReadFile("v1/samples/valid/" + kind + ".json")
	if err != nil {
		return nil, fmt.Errorf("no sample for %s", kind)
	}
	var sample struct {
		Inputs map[string]any `json:"inputs"`
	}
	if err := json.Unmarshal(raw, &sample); err != nil {
		return nil, err
	}
	delete(sample.Inputs, "model")
	if kind == "video.speak" {
		// At most the audio's length (Tool Spec 1.2), and the sound a
		// self-test sends is 3 s long.
		sample.Inputs["duration_s"] = 2
	}
	return sample.Inputs, nil
}

// samplePictures are the pictures sample files get, a different one for
// each differently named picture in a sample (in input-name order), so a
// tool's frames can be told apart: image and end_image, two references.
var samplePictures = []string{"picture.png", "picture2.png"}

// ownSample is the media file a sample's file names, when it names one in
// v1/samples/media of the same family as its mime_type (a picture for a
// picture): video.recast's needs a person in it, which the test pattern
// lacks. Other samples give names of their own, and get a file of their type.
func ownSample(name, mime string) (file, fileMime string, ok bool) {
	if name == "" || strings.ContainsAny(name, "/\\") {
		return "", "", false
	}
	fileMime = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".mp4": "video/mp4", ".m4a": "audio/mp4", ".mp3": "audio/mpeg", ".wav": "audio/wav"}[strings.ToLower(path.Ext(name))]
	family := func(m string) string { f, _, _ := strings.Cut(m, "/"); return f }
	if fileMime == "" || family(fileMime) != family(mime) {
		return "", "", false
	}
	if _, err := files.ReadFile("v1/samples/media/" + name); err != nil {
		return "", "", false
	}
	return name, fileMime, true
}

// referenceSounds are what a self-test sends as music.accompany's
// reference, by what it is for: a hum for its tune, a short piece for its
// style (since 1.22).
var referenceSounds = map[string]string{"melody": "hum.m4a", "style": "band.m4a"}

// suitReference puts in inputs the reference that suits its reference_use.
func suitReference(inputs map[string]any) {
	use, _ := inputs["reference_use"].(string)
	was, ok := inputs["reference"].(map[string]any)
	name := referenceSounds[use]
	if !ok || name == "" {
		return
	}
	now := maps.Clone(was)
	now["name"], now["mime_type"] = name, "audio/mp4"
	inputs["reference"] = now
}

// inlineArgs turns sample inputs into the MCP arguments a tool receives:
// each file inline, a small sample of its type; and, in lang, the language
// input and the words where the sample says some.
func inlineArgs(inputs map[string]any) (json.RawMessage, error) {
	pictures := map[string]string{} // sample file name: picture
	var walk func(any) (any, error)
	walk = func(x any) (any, error) {
		switch t := x.(type) {
		case map[string]any:
			if _, isFile := t["url"]; isFile {
				mt, _ := t["mime_type"].(string)
				given, _ := t["name"].(string)
				if f, fm, ok := ownSample(given, mt); ok {
					data, err := files.ReadFile("v1/samples/media/" + f)
					if err != nil {
						return nil, err
					}
					return map[string]any{"data": base64.StdEncoding.EncodeToString(data), "mime_type": fm, "name": f}, nil
				}
				name, ok := sampleMedia[mt]
				if !ok {
					name, mt = "picture.png", "image/png"
				}
				if mt == "image/jpeg" || mt == "image/webp" {
					mt = "image/png"
				}
				if name == "picture.png" {
					if p, seen := pictures[given]; seen {
						name = p
					} else {
						name = samplePictures[len(pictures)%len(samplePictures)]
						pictures[given] = name
					}
				}
				data, err := files.ReadFile("v1/samples/media/" + name)
				if err != nil {
					return nil, err
				}
				return map[string]any{"data": base64.StdEncoding.EncodeToString(data), "mime_type": mt, "name": name}, nil
			}
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make(map[string]any, len(t))
			for _, k := range keys {
				w, err := walk(t[k])
				if err != nil {
					return nil, err
				}
				out[k] = w
			}
			return out, nil
		case []any:
			out := make([]any, len(t))
			for i := range t {
				w, err := walk(t[i])
				if err != nil {
					return nil, err
				}
				out[i] = w
			}
			return out, nil
		}
		return x, nil
	}
	w, err := walk(inputs)
	if err != nil {
		return nil, err
	}
	return json.Marshal(w)
}

// CheckOutput says whether a converted result is what the kind returns:
// the result schema, text when text is due, the right number of files, and
// each file's bytes really of its type.
func (s *Spec) CheckOutput(kind string, result json.RawMessage, fs []ResultFile, inputs json.RawMessage) error {
	if err := s.CheckResult(result); err != nil {
		return fmt.Errorf("result: %v", err)
	}
	d, err := s.MCPKind(kind)
	if err != nil {
		return err
	}
	var r struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(result, &r)
	if d.Output.Text && r.Text == "" {
		return fmt.Errorf("%s returns text, and there is none", kind)
	}
	want := -1
	switch n := d.Output.Files.(type) {
	case float64:
		want = int(n)
	case string:
		if n == "count" {
			var in struct {
				Count int `json:"count"`
			}
			_ = json.Unmarshal(inputs, &in)
			want = max(1, in.Count)
		}
		if n == "stems" {
			var in struct {
				Stems []string `json:"stems"`
			}
			_ = json.Unmarshal(inputs, &in)
			want = len(in.Stems)
		}
	}
	if !d.Output.Text && want >= 0 && len(fs) != want {
		return fmt.Errorf("%s returns %d file(s); got %d", kind, want, len(fs))
	}
	for i, f := range fs {
		ok := false
		for _, m := range d.Output.MimeTypes {
			ok = ok || m == f.MimeType
		}
		if !ok {
			return fmt.Errorf("file %d is %s; %s returns %v", i+1, f.MimeType, kind, d.Output.MimeTypes)
		}
		if err := CheckFileType(f.MimeType, f.Data); err != nil {
			return fmt.Errorf("file %d: %v", i+1, err)
		}
		if d.Output.Files == "stems" && f.Stem == "" {
			return fmt.Errorf("file %d doesn't say which stem it is (_meta batiyao/stem)", i+1)
		}
	}
	return nil
}

// CheckFileType says whether the bytes really are of the declared type.
func CheckFileType(declared string, data []byte) error {
	sniffed := http.DetectContentType(data)
	ok := false
	switch declared {
	case "image/png", "image/jpeg", "image/webp":
		ok = sniffed == declared
	case "video/mp4":
		ok = sniffed == "video/mp4"
	case "audio/mpeg":
		ok = sniffed == "audio/mpeg" || sniffed == "application/octet-stream"
	case "audio/wav":
		ok = sniffed == "audio/wave"
	case "audio/mp4":
		ok = sniffed == "video/mp4" || sniffed == "audio/mp4"
	}
	if !ok {
		return fmt.Errorf("declared %s, but the bytes are %s", declared, sniffed)
	}
	return nil
}
