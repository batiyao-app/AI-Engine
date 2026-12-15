package spec

import (
	"io/fs"
	"strings"
	"testing"
)

func TestEveryKindHasAValidSample(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Kinds()) != 19 {
		t.Fatalf("%d kinds, want 19", len(s.Kinds()))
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
