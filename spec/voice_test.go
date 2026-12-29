package spec

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// Tool Spec 1.21 (owner, 2026-12-29: "why is our app not able to support
// reference audio"): audio.voice takes a voice from a recording, and a tool
// may take the words spoken in it, sample_text.
func TestVoiceSampleText(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	k, err := s.MCPKind("audio.voice")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(k.OptionalInputs, ",") != "sample_text" {
		t.Errorf("optional inputs: %v", k.OptionalInputs)
	}

	// Every tool from before 1.21 stays as it is.
	var m map[string]any
	_ = json.Unmarshal(k.InputSchema, &m)
	delete(m["properties"].(map[string]any), "sample_text")
	before, _ := json.Marshal(m)
	for _, c := range []struct {
		tool json.RawMessage
		want string
	}{{k.InputSchema, "no optional inputs|with sample_text"}, {before, "no optional inputs"}} {
		if err := s.CheckToolSchema("audio.voice", c.tool); err != nil {
			t.Fatal(err)
		}
		cases, err := s.Cases("audio.voice", "my", c.tool)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range cases {
			names = append(names, x.Name)
			var in struct {
				Text       string `json:"text"`
				Language   string `json:"language"`
				SampleText string `json:"sample_text"`
			}
			if err := json.Unmarshal(x.Arguments, &in); err != nil {
				t.Fatal(err)
			}
			// The words of the recording stay in its own language.
			if in.Language != "my" || in.Text != sampleText["my"] {
				t.Errorf("%s: %q in %q", x.Name, in.Text, in.Language)
			}
			if (in.SampleText != "") != (x.Name == "with sample_text") || strings.Contains(in.SampleText, in.Text) {
				t.Errorf("%s: sample_text %q", x.Name, in.SampleText)
			}
		}
		if strings.Join(names, "|") != c.want {
			t.Errorf("cases %v, want %s", names, c.want)
		}
	}
}

// The sample is somebody speaking, not the test tone. That no tool may find it
// too long is in TestSampleLengths.
func TestVoiceSampleIsSpoken(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.SampleArguments("audio.voice")
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Sample struct {
			Data string `json:"data"`
			Mime string `json:"mime_type"`
			Name string `json:"name"`
		} `json:"voice_sample"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	if b, err := base64.StdEncoding.DecodeString(in.Sample.Data); err != nil || in.Sample.Name != "voice.m4a" || in.Sample.Mime != "audio/mp4" || len(b) < 10000 {
		t.Errorf("%q, %q, %d bytes, %v", in.Sample.Name, in.Sample.Mime, len(b), err)
	}
}
