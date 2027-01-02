package spec

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestEveryKindHasAValidSample(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Kinds()) != 22 {
		t.Fatalf("%d kinds, want 22", len(s.Kinds()))
	}
	families := map[string]map[bool]bool{}
	for _, k := range s.Kinds() {
		raw, err := files.ReadFile("v1/samples/valid/" + k.Kind + ".json")
		if err != nil {
			t.Errorf("%s: no valid sample", k.Kind)
			continue
		}
		if err := s.CheckRequest(raw); err != nil {
			t.Errorf("%s: valid sample refused: %v", k.Kind, err)
		}
		if families[k.Family] == nil {
			families[k.Family] = map[bool]bool{}
		}
		families[k.Family][k.Reference] = true
	}
	// Owner, 2026-12-15: text, image, video, audio and music, each with and
	// without a reference.
	for _, f := range []string{"text", "image", "video", "audio", "music"} {
		if !families[f][true] || !families[f][false] {
			t.Errorf("family %s lacks a kind with and without a reference: %v", f, families[f])
		}
	}
}

func TestInvalidSamplesAreRefused(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := fs.ReadDir(files, "v1/samples/invalid")
	if len(entries) == 0 {
		t.Fatal("no invalid samples")
	}
	for _, e := range entries {
		raw, _ := files.ReadFile("v1/samples/invalid/" + e.Name())
		if err := s.CheckRequest(raw); err == nil {
			t.Errorf("%s: accepted, should be refused", e.Name())
		}
	}
}

func TestUnknownKindAndResults(t *testing.T) {
	s, _ := Load()
	if err := s.CheckRequest([]byte(`{"kind":"image.teleport","spec":"1.0","inputs":{}}`)); err == nil || !strings.Contains(err.Error(), "unknown tool kind") {
		t.Fatalf("unknown kind: %v", err)
	}
	good := `{"kind":"image.generate","spec":"1.0","files":[{"name":"a.png","mime_type":"image/png","size":10,"sha256":"` + strings.Repeat("a", 64) + `"}],"model":{"name":"flux","version":"1","hash":"sha256:` + strings.Repeat("b", 64) + `"}}`
	if err := s.CheckResult([]byte(good)); err != nil {
		t.Fatalf("good result: %v", err)
	}
	if err := s.CheckResult([]byte(`{"kind":"image.generate","spec":"1.0"}`)); err == nil {
		t.Fatal("a result without its model was accepted")
	}
	if err := s.CheckOffer([]byte(`{"kind":"image.generate","model":{"name":"flux","version":"1","hash":"sha256:` + strings.Repeat("b", 64) + `"},"price_millis":10,"typical_seconds":40,"deterministic":true}`)); err != nil {
		t.Fatalf("good offer: %v", err)
	}
	if err := s.CheckError([]byte(`{"code":"REFUSED_CONTENT","message":"Not allowed."}`)); err != nil {
		t.Fatalf("good error: %v", err)
	}
}

func TestModelChoice(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"minimax-h3-image", "qwen2.5:1.5b", "qwen4-35b-128k:latest", "gemma-4-E4B", "org/model"} {
		if err := s.CheckRequest([]byte(`{"kind":"text.generate","spec":"1.1","inputs":{"prompt":"hi","model":"` + m + `"}}`)); err != nil {
			t.Errorf("%s refused: %v", m, err)
		}
	}
	if err := s.CheckRequest([]byte(`{"kind":"text.generate","spec":"1.1","inputs":{"prompt":"hi","model":"bad model!"}}`)); err == nil {
		t.Error("a model with spaces accepted")
	}
}

func TestMCPKind(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range s.Kinds() {
		d, err := s.MCPKind(k.Kind)
		if err != nil {
			t.Fatalf("%s: %v", k.Kind, err)
		}
		in := string(d.InputSchema)
		if strings.Contains(in, "$ref") || strings.Contains(in, `"model"`) {
			t.Errorf("%s: schema not resolved: %s", k.Kind, in)
		}
	}
	d, _ := s.MCPKind("image.edit")
	if !strings.Contains(string(d.InputSchema), `"contentEncoding":"base64"`) || strings.Contains(string(d.InputSchema), `"url"`) {
		t.Errorf("image.edit files are not inline: %s", d.InputSchema)
	}
}

func TestFromMCP(t *testing.T) {
	_, _, err := FromMCP("image.generate", "m", []byte(`{"isError":true,"content":[{"type":"text","text":"no"}],"structuredContent":{"code":"UNSUPPORTED","message":"no masks"}}`))
	if te, ok := err.(*ToolError); !ok || te.Code != "UNSUPPORTED" || te.Message != "no masks" {
		t.Fatalf("error: %v", err)
	}
	_, _, err = FromMCP("image.generate", "m", []byte(`{"isError":true,"content":[{"type":"text","text":"boom"}]}`))
	if te, ok := err.(*ToolError); !ok || te.Code != "INTERNAL" || te.Message != "boom" {
		t.Fatalf("plain error: %v", err)
	}
	res, fs, err := FromMCP("video.generate", "vid-1", []byte(`{"content":[{"type":"resource","resource":{"uri":"batiyao:result/1","mimeType":"video/mp4","blob":"AAAAIGZ0eXBpc29t"}}],"_meta":{"batiyao/model":{"name":"wan","version":"2.2"}}}`))
	if err != nil || len(fs) != 1 || fs[0].MimeType != "video/mp4" || !strings.Contains(string(res), `"name":"wan"`) {
		t.Fatalf("video: %v %s %+v", err, res, fs)
	}
	_, fs, _ = FromMCP("audio.separate", "m", []byte(`{"content":[{"type":"audio","data":"SUQz","mimeType":"audio/mpeg","_meta":{"batiyao/stem":"vocals"}}]}`))
	if len(fs) != 1 || fs[0].Stem != "vocals" {
		t.Fatalf("stem: %+v", fs)
	}
}

func TestSampleArgumentsIn(t *testing.T) {
	s, _ := Load()
	raw, err := s.SampleArgumentsIn("audio.speech", "hi")
	if err != nil || !strings.Contains(string(raw), `"language":"hi"`) || !strings.Contains(string(raw), "नमस्ते") || !strings.Contains(string(raw), `"voice":"female-1"`) {
		t.Fatalf("%s %v", raw, err)
	}
	raw, _ = s.SampleArgumentsIn("image.generate", "hi")
	if strings.Contains(string(raw), `"language"`) {
		t.Fatalf("language added where the kind has none: %s", raw)
	}
}

func TestAppKind(t *testing.T) {
	s, _ := Load()
	for _, k := range s.Kinds() {
		d, err := s.AppKind(k.Kind)
		if err != nil || strings.Contains(string(d.InputSchema), "$ref") {
			t.Fatalf("%s: %v %s", k.Kind, err, d.InputSchema)
		}
	}
	d, _ := s.AppKind("image.edit")
	if !strings.Contains(string(d.InputSchema), `"url"`) || strings.Contains(string(d.InputSchema), "contentEncoding") || !strings.Contains(string(d.InputSchema), `"model"`) {
		t.Fatalf("app schema: %s", d.InputSchema)
	}
}

// Owner, 2026-12-22: reusable pieces, not one-off capabilities. An input a
// kind marks x-batiyao-optional may be left out of a tool's inputSchema;
// Batiyao sends it only to tools that list it. video.animate's end_image is
// the first.
func TestOptionalInputs(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if s.Version != Version || Version != "1.24" {
		t.Fatalf("spec %s, package %s; want 1.24", s.Version, Version)
	}
	for _, k := range s.Kinds() {
		got := strings.Join(s.OptionalInputs(k.Kind), ",")
		want := map[string]string{"video.animate": "end_image", "video.generate": "reference_images", "video.recast": "who", "audio.voice": "sample_text", "music.accompany": "reference,reference_use", "template": "model"}[k.Kind]
		if got != want {
			t.Errorf("%s: optional inputs %q, want %q", k.Kind, got, want)
		}
	}
	full, _ := s.MCPKind("video.animate")
	if strings.Join(full.OptionalInputs, ",") != "end_image" || !strings.Contains(string(full.InputSchema), `"end_image":{`) {
		t.Fatalf("MCP kind: %v %s", full.OptionalInputs, full.InputSchema)
	}
	var schema map[string]any
	_ = json.Unmarshal(full.InputSchema, &schema)
	end := schema["properties"].(map[string]any)["end_image"].(map[string]any)
	if end["required"] == nil || !strings.Contains(fmt.Sprint(end), "base64") {
		t.Errorf("end_image is not an inline file for MCP: %v", end)
	}
	app, _ := s.AppKind("video.animate")
	if !strings.Contains(string(app.InputSchema), `"end_image":{`) || !strings.Contains(string(app.InputSchema), `"url"`) {
		t.Errorf("app kind lacks end_image as a link: %s", app.InputSchema)
	}

	without := func(drop string, require ...string) json.RawMessage {
		var m map[string]any
		_ = json.Unmarshal(full.InputSchema, &m)
		delete(m["properties"].(map[string]any), drop)
		if require != nil {
			m["required"] = require
		}
		b, _ := json.Marshal(m)
		return b
	}
	if err := s.CheckToolSchema("video.animate", full.InputSchema); err != nil {
		t.Errorf("a tool that takes end_image refused: %v", err)
	}
	old := without("end_image")
	if err := s.CheckToolSchema("video.animate", old); err != nil {
		t.Errorf("a tool without the optional end_image refused: %v", err)
	}
	if err := s.CheckToolSchema("video.animate", without("frame")); err == nil || !strings.Contains(err.Error(), "lacks frame") {
		t.Errorf("a tool without frame (not optional) accepted: %v", err)
	}
	if err := s.CheckToolSchema("video.animate", without("", "image", "prompt", "duration_s", "end_image")); err == nil || !strings.Contains(err.Error(), "requires end_image") {
		t.Errorf("a tool requiring the optional end_image accepted: %v", err)
	}
	if got := s.Takes("video.animate", full.InputSchema); strings.Join(got, ",") != "end_image" {
		t.Errorf("Takes(full) = %v", got)
	}
	if got := s.Takes("video.animate", old); len(got) != 0 {
		t.Errorf("Takes(without end_image) = %v", got)
	}
	if got := s.Takes("image.edit", full.InputSchema); len(got) != 0 {
		t.Errorf("Takes on a kind with no optional inputs = %v", got)
	}

	req := func(inputs string) []byte {
		return []byte(`{"kind":"video.animate","spec":"1.4","inputs":` + inputs + `}`)
	}
	img := `{"url":"https://api.batiyao.com/api/v1/supplier-tasks/inputs/x?exp=1&sig=x","mime_type":"image/png"}`
	for inputs, ok := range map[string]bool{
		`{"image":` + img + `,"end_image":` + img + `,"prompt":"p","duration_s":5}`:                                                 true,
		`{"image":` + img + `,"end_image":` + img + `,"frame":"first","prompt":"p","duration_s":5}`:                                 true,
		`{"image":` + img + `,"end_image":` + img + `,"frame":"last","prompt":"p","duration_s":5}`:                                  false,
		`{"image":` + img + `,"frame":"last","prompt":"p","duration_s":5}`:                                                          true,
		`{"image":` + img + `,"end_image":{"url":"https://example.com/a.png","mime_type":"image/png"},"prompt":"p","duration_s":5}`: false,
	} {
		if err := s.CheckRequest(req(inputs)); (err == nil) != ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", inputs, err == nil, ok, err)
		}
	}
	if got := s.Needs("video.animate", json.RawMessage(`{"image":`+img+`,"end_image":`+img+`}`)); strings.Join(got, ",") != "end_image" {
		t.Errorf("Needs with end_image = %v", got)
	}
	if got := s.Needs("video.animate", json.RawMessage(`{"image":`+img+`,"end_image":null}`)); len(got) != 0 {
		t.Errorf("Needs with end_image null = %v", got)
	}

	plain, _ := s.SampleArguments("video.animate")
	both, err := s.SampleArgumentsFor("video.animate", "", s.Takes("video.animate", full.InputSchema))
	if err != nil || strings.Contains(string(plain), "end_image") || !strings.Contains(string(both), `"end_image":{"data":`) {
		t.Errorf("samples: plain %.120s / with end_image %.160s (%v)", plain, both, err)
	}
}

// The README is the human-readable spec: it must list every kind in
// index.json, and each kind's inputs (all but "model") with the right
// Required column, so it can't fall behind the schemas again.
func TestREADMEMatchesTheSchemas(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	if !strings.Contains(doc, "(version "+s.Version+",") {
		t.Errorf("README doesn't say version %s", s.Version)
	}
	sections := map[string]string{}
	for _, part := range strings.Split(doc, "\n### ")[1:] {
		name, body, _ := strings.Cut(part, "\n")
		sections[name] = body
	}
	row := regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\| (yes|no)")
	for _, k := range s.Kinds() {
		if !strings.Contains(doc, "| [`"+k.Kind+"`](#"+strings.ReplaceAll(k.Kind, ".", "")+") |") {
			t.Errorf("%s: not in the kinds table", k.Kind)
		}
		body, ok := sections[k.Kind]
		if !ok {
			t.Errorf("%s: no section", k.Kind)
			continue
		}
		file, _ := files.ReadFile("v1/" + k.Schema)
		var sch struct {
			Properties struct {
				Inputs struct {
					Required   []string                   `json:"required"`
					Properties map[string]json.RawMessage `json:"properties"`
				} `json:"inputs"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(file, &sch)
		in := sch.Properties.Inputs
		listed := map[string]string{}
		for _, m := range row.FindAllStringSubmatch(body, -1) {
			listed[m[1]] = m[2]
		}
		for name := range in.Properties {
			if name == "model" {
				continue
			}
			want := "no"
			for _, r := range in.Required {
				if r == name {
					want = "yes"
				}
			}
			if got, ok := listed[name]; !ok {
				t.Errorf("%s: input %s not in the README", k.Kind, name)
			} else if got != want {
				t.Errorf("%s: input %s Required %s in the README, %s in the schema", k.Kind, name, got, want)
			}
			delete(listed, name)
		}
		for name := range listed {
			t.Errorf("%s: the README lists %s, which the schema doesn't have", k.Kind, name)
		}
	}
}

// Owner, 2026-12-22 ("Photos in a scene"): video.generate takes reference
// pictures, and any optional list may be capped per tool by its own
// maxItems; Batiyao sends a tool no more than its limit.
func TestListLimits(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	full, _ := s.MCPKind("video.generate")
	withMax := func(n any) json.RawMessage {
		var m map[string]any
		_ = json.Unmarshal(full.InputSchema, &m)
		m["properties"].(map[string]any)["reference_images"].(map[string]any)["maxItems"] = n
		b, _ := json.Marshal(m)
		return b
	}
	var plain map[string]any
	_ = json.Unmarshal(full.InputSchema, &plain)
	delete(plain["properties"].(map[string]any), "reference_images")
	without, _ := json.Marshal(plain)

	ref := full.InputSchema
	if !strings.Contains(string(ref), `"reference_images":{`) || !strings.Contains(string(ref), "base64") {
		t.Fatalf("MCP schema lacks inline reference_images: %s", ref)
	}
	for _, c := range []struct {
		schema json.RawMessage
		err    string
	}{
		{full.InputSchema, ""}, {withMax(1), ""}, {withMax(3), ""}, {without, ""},
		{withMax(5), "sends at most 4"}, {withMax(0), "leave reference_images out"}, {withMax(2.5), "whole number"},
	} {
		err := s.CheckToolSchema("video.generate", c.schema)
		if (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("CheckToolSchema(%.60s...): %v, want %q", c.schema, err, c.err)
		}
	}
	if l := s.Limits("video.generate", full.InputSchema); len(l) != 0 {
		t.Errorf("Limits(spec's own maxItems) = %v, want none", l)
	}
	if l := s.Limits("video.generate", withMax(3)); l["reference_images"] != 3 || len(l) != 1 {
		t.Errorf("Limits(maxItems 3) = %v", l)
	}
	if l := s.Limits("video.generate", without); len(l) != 0 {
		t.Errorf("Limits(no reference_images) = %v", l)
	}
	img := `{"url":"https://api.batiyao.com/api/v1/supplier-tasks/inputs/x?exp=1&sig=x","mime_type":"image/png"}`
	four := json.RawMessage(`{"prompt":"p","duration_s":5,"aspect_ratio":"1:1","reference_images":[` + strings.Repeat(img+",", 3) + img + `]}`)
	none := json.RawMessage(`{"prompt":"p","duration_s":5,"aspect_ratio":"1:1"}`)
	if c := s.Counts("video.generate", four); c["reference_images"] != 4 || len(c) != 1 {
		t.Errorf("Counts(four) = %v", c)
	}
	if c := s.Counts("video.generate", none); len(c) != 0 {
		t.Errorf("Counts(none) = %v", c)
	}
	if c := s.Counts("image.edit", json.RawMessage(`{"images":[`+img+`,`+img+`]}`)); c["images"] != 2 {
		t.Errorf("Counts(image.edit) = %v", c)
	}
	for _, c := range []struct {
		schema json.RawMessage
		inputs json.RawMessage
		err    string
	}{
		{full.InputSchema, four, ""}, {withMax(3), none, ""}, {without, none, ""},
		{withMax(3), four, "at most 3 reference_images; the request has 4"},
		{without, four, "doesn't take reference_images"},
	} {
		err := s.Fits("video.generate", c.schema, c.inputs)
		if (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("Fits: %v, want %q", err, c.err)
		}
	}
	sample, err := s.SampleArgumentsForTool("video.generate", "", withMax(1))
	var args struct {
		Refs []any `json:"reference_images"`
	}
	_ = json.Unmarshal(sample, &args)
	if err != nil || len(args.Refs) != 1 {
		t.Errorf("sample for a tool taking 1 reference: %d refs (%v)", len(args.Refs), err)
	}
	sample, _ = s.SampleArgumentsForTool("video.generate", "", without)
	if strings.Contains(string(sample), "reference_images") {
		t.Errorf("sample for a tool without references: %.200s", sample)
	}
}

// MiniMax, Seedance and Veo refuse a frame and references in one call: no
// kind combines reference_images with a frame input (image, end_image)
// until the spec says how.
func TestNoKindMixesFramesAndReferences(t *testing.T) {
	s, _ := Load()
	for _, k := range s.Kinds() {
		d, _ := s.MCPKind(k.Kind)
		var m struct {
			Properties map[string]any `json:"properties"`
		}
		_ = json.Unmarshal(d.InputSchema, &m)
		_, refs := m.Properties["reference_images"]
		_, frame := m.Properties["image"]
		_, end := m.Properties["end_image"]
		if refs && (frame || end) {
			t.Errorf("%s has reference_images and a frame input", k.Kind)
		}
	}
}

// Owner, 2026-12-22: "Video priced per request". Batiyao has always charged
// one price per request, so every kind says so, in index.json and in its
// own file.
func TestPricePerRequest(t *testing.T) {
	s, _ := Load()
	for _, k := range s.Kinds() {
		d, _ := s.MCPKind(k.Kind)
		file, _ := files.ReadFile("v1/" + k.Schema)
		var x struct {
			X struct {
				PriceUnit string `json:"price_unit"`
			} `json:"x-batiyao"`
		}
		_ = json.Unmarshal(file, &x)
		if k.PriceUnit != "request" || d.PriceUnit != "request" || x.X.PriceUnit != "request" {
			t.Errorf("%s: price_unit %q in index.json, %q in its file; want request", k.Kind, k.PriceUnit, x.X.PriceUnit)
		}
	}
}

// A self-test tries every combination a tool claims (owner, 2026-12-22:
// "make sure that we are able to build based on specs").
func TestCases(t *testing.T) {
	s, _ := Load()
	names := func(kind string, schema json.RawMessage) []string {
		cs, err := s.Cases(kind, "", schema)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		var out []string
		for _, c := range cs {
			out = append(out, c.Name)
			if strings.Contains(string(c.Arguments), `"url"`) || strings.Contains(string(c.Arguments), `"model"`) {
				t.Errorf("%s %s: not MCP arguments: %.200s", kind, c.Name, c.Arguments)
			}
		}
		return out
	}
	animate, _ := s.MCPKind("video.animate")
	got := strings.Join(names("video.animate", animate.InputSchema), " | ")
	if got != "no optional inputs, frame first | no optional inputs, frame last | with end_image, frame first | duration_s 5 | duration_s 15" {
		t.Errorf("video.animate cases: %s", got)
	}
	cs, _ := s.Cases("video.animate", "", animate.InputSchema)
	var both map[string]struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(cs[2].Arguments, &both)
	if both["image"].Data == "" || both["image"].Data == both["end_image"].Data {
		t.Errorf("image and end_image are the same sample picture")
	}
	generate, _ := s.MCPKind("video.generate")
	var m map[string]any
	_ = json.Unmarshal(generate.InputSchema, &m)
	m["properties"].(map[string]any)["reference_images"].(map[string]any)["maxItems"] = 2
	capped, _ := json.Marshal(m)
	got = strings.Join(names("video.generate", capped), " | ")
	if got != "no optional inputs | with reference_images, 1 reference_images | with reference_images, 2 reference_images | aspect_ratio 1:1 | aspect_ratio 4:5 | aspect_ratio 16:9 | duration_s 10 | duration_s 15" {
		t.Errorf("video.generate cases (cap 2): %s", got)
	}
	got = strings.Join(names("video.generate", generate.InputSchema), " | ")
	if !strings.Contains(got, "4 reference_images") {
		t.Errorf("video.generate cases (no cap): %s", got)
	}
	for _, k := range s.Kinds() {
		d, _ := s.MCPKind(k.Kind)
		_, err := s.Cases(k.Kind, "", d.InputSchema)
		if k.Kind == TemplateKind || k.Kind == RenderKind {
			if err == nil {
				t.Errorf("%s: cases without the card or the sample layouts", k.Kind)
			}
		} else if err != nil {
			t.Errorf("%s: %v", k.Kind, err)
		}
	}
}

// A tool may narrow duration_s and aspect_ratio to the values it can do
// (Tool Spec 1.8): add checks it, Fits routes by it, and the sample and
// self-test use only those values.
func TestChoices(t *testing.T) {
	s, _ := Load()
	narrow := func(kind string, set map[string][]any) json.RawMessage {
		d, _ := s.MCPKind(kind)
		var m map[string]any
		_ = json.Unmarshal(d.InputSchema, &m)
		for name, vals := range set {
			m["properties"].(map[string]any)[name].(map[string]any)["enum"] = vals
		}
		b, _ := json.Marshal(m)
		return b
	}
	wan := narrow("video.animate", map[string][]any{"duration_s": {5}})
	if err := s.CheckToolSchema("video.animate", wan); err != nil {
		t.Fatalf("a tool that does 5 s only: %v", err)
	}
	if got := fmt.Sprint(s.Choices("video.animate", wan)); got != "map[duration_s:[5]]" {
		t.Errorf("choices: %s", got)
	}
	full, _ := s.MCPKind("video.animate")
	if len(s.Choices("video.animate", full.InputSchema)) != 0 {
		t.Error("the published schema narrows nothing")
	}
	for _, bad := range []map[string][]any{{"duration_s": {7}}, {"duration_s": {}}} {
		if err := s.CheckToolSchema("video.animate", narrow("video.animate", bad)); err == nil {
			t.Errorf("%v enrolled", bad)
		}
	}
	in := func(d int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"image":{"url":"https://x/a.png"},"prompt":"p","duration_s":%d}`, d))
	}
	if err := s.Fits("video.animate", wan, in(5)); err != nil {
		t.Errorf("5 s to a 5 s tool: %v", err)
	}
	if err := s.Fits("video.animate", wan, in(10)); err == nil || !strings.Contains(err.Error(), "takes duration_s 5 only; the request has 10") {
		t.Errorf("10 s to a 5 s tool: %v", err)
	}
	if err := s.Fits("video.animate", full.InputSchema, in(15)); err != nil {
		t.Errorf("15 s to a tool that takes them all: %v", err)
	}
	// The sample is 10 s; a 5 s tool gets 5 s, and only 5 s is tried.
	args, _ := s.SampleArgumentsForTool("video.animate", "", wan)
	if !strings.Contains(string(args), `"duration_s":5`) {
		t.Errorf("sample for a 5 s tool: %.300s", args)
	}
	cs, _ := s.Cases("video.animate", "", wan)
	for _, c := range cs {
		if !strings.Contains(string(c.Arguments), `"duration_s":5`) || strings.Contains(c.Name, "duration_s") {
			t.Errorf("case %q for a 5 s tool: %.200s", c.Name, c.Arguments)
		}
	}
	sq := narrow("video.generate", map[string][]any{"aspect_ratio": {"1:1", "16:9"}, "duration_s": {5, 10}})
	if got := fmt.Sprint(s.Choices("video.generate", sq)); got != "map[aspect_ratio:[1:1 16:9] duration_s:[5 10]]" {
		t.Errorf("choices: %s", got)
	}
	var names []string
	cs, _ = s.Cases("video.generate", "", sq)
	for _, c := range cs {
		names = append(names, c.Name)
	}
	if got := strings.Join(names, " | "); !strings.HasSuffix(got, "| with reference_images, 4 reference_images | aspect_ratio 16:9 | duration_s 10") {
		t.Errorf("cases for a square and wide 5 or 10 s tool: %s", got)
	}
}
