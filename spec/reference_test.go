package spec

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Tool Spec 1.22 (owner, 2026-12-29: "Yes, publish the rules and build
// it"): music.accompany takes a second sound for the band, reference, with
// what it is for, reference_use. The two always come together.

// accompany is a music.accompany tool's inputSchema: the kind's own without
// the inputs in drop, with reference_use's values when uses isn't nil.
func accompany(t *testing.T, s *Spec, uses []any, drop ...string) json.RawMessage {
	t.Helper()
	k, err := s.MCPKind("music.accompany")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(k.InputSchema, &m)
	props := m["properties"].(map[string]any)
	for _, d := range drop {
		delete(props, d)
	}
	if uses != nil {
		props["reference_use"].(map[string]any)["enum"] = uses
	}
	b, _ := json.Marshal(m)
	return b
}

func TestReferenceCases(t *testing.T) {
	s := loaded(t)
	if got := strings.Join(s.OptionalInputs("music.accompany"), ","); got != "reference,reference_use" {
		t.Errorf("optional inputs: %s", got)
	}
	if got := s.Partners("music.accompany", "reference"); !slices.Equal(got, []string{"reference_use"}) {
		t.Errorf("reference comes with %v", got)
	}
	if got := s.Partners("video.animate", "end_image"); len(got) != 0 {
		t.Errorf("end_image comes with %v", got)
	}
	const none, melody, style = "no optional inputs", "with reference, reference_use melody", "with reference, reference_use style"
	for _, c := range []struct {
		name string
		tool json.RawMessage
		want []string
		add  string // the reference_use of the sample add sends first
	}{
		{"takes both uses", accompany(t, s, nil), []string{none, melody, style}, "melody"},
		{"only the tune", accompany(t, s, []any{"melody"}), []string{none, melody}, "melody"},
		{"only the style", accompany(t, s, []any{"style"}), []string{none, style}, "style"},
		{"from before 1.22", accompany(t, s, nil, "reference", "reference_use"), []string{none}, ""},
		{"lists only reference", accompany(t, s, nil, "reference_use"), []string{none}, ""},
		{"lists only reference_use", accompany(t, s, nil, "reference"), []string{none}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			// None is refused: one that lists only some gets a note.
			if err := s.CheckToolSchema("music.accompany", c.tool); err != nil {
				t.Fatal(err)
			}
			cases, err := s.Cases("music.accompany", "", c.tool)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, x := range cases {
				if x.Text == "" {
					names = append(names, x.Name)
				}
				var in referenceIn
				_ = json.Unmarshal(x.Arguments, &in)
				want := referenceIn{}
				switch x.Name {
				case melody:
					want.Use, want.Reference.Name = "melody", "hum.m4a"
				case style:
					want.Use, want.Reference.Name = "style", "band.m4a"
				}
				if in.Use != want.Use || in.Reference.Name != want.Reference.Name || (in.Reference.Data != "") != (want.Use != "") {
					t.Errorf("%s sends %q as %q", x.Name, in.Reference.Name, in.Use)
				}
				if l := s.SampleLengths("music.accompany", x.Arguments)["reference"]; want.Use != "" && (l < LeastReference || l >= LeastLength) {
					t.Errorf("%s: a reference of %v s", x.Name, l)
				}
			}
			if !slices.Equal(names, c.want) {
				t.Errorf("cases %q, want %q", names, c.want)
			}
			raw, err := s.SampleArgumentsForTool("music.accompany", "", c.tool)
			if err != nil {
				t.Fatal(err)
			}
			var in referenceIn
			_ = json.Unmarshal(raw, &in)
			if in.Use != c.add || in.Reference.Name != map[string]string{"melody": "hum.m4a", "style": "band.m4a"}[c.add] {
				t.Errorf("add sends %q as %q, want %q", in.Reference.Name, in.Use, c.add)
			}
		})
	}
}

type referenceIn struct {
	Use       string `json:"reference_use"`
	Reference struct {
		Name string `json:"name"`
		Data string `json:"data"`
	} `json:"reference"`
}

// Which tool gets which request: the first input that is both optional and
// one a tool may narrow.
func TestReferenceFits(t *testing.T) {
	s := loaded(t)
	const sound = `{"url":"https://api.batiyao.com/api/v1/engine/inputs/x?exp=1&sig=x","mime_type":"audio/mp4"}`
	request := func(more string) json.RawMessage {
		return json.RawMessage(`{"track":` + sound + `,"instruments":["drums"],"prompt":"soft"` + more + `}`)
	}
	plain := request("")
	melody := request(`,"reference":` + sound + `,"reference_use":"melody"`)
	style := request(`,"reference":` + sound + `,"reference_use":"style"`)
	for in, ok := range map[string]bool{
		string(plain): true, string(melody): true, string(style): true,
		string(request(`,"reference":` + sound)):                             false,
		string(request(`,"reference_use":"style"`)):                          false,
		string(request(`,"reference":` + sound + `,"reference_use":"both"`)): false,
	} {
		if err := s.CheckRequest([]byte(`{"kind":"music.accompany","spec":"1.22","inputs":` + in + `}`)); (err == nil) != ok {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, c := range []struct {
		name                 string
		tool                 json.RawMessage
		plain, melody, style string // "" fits, else part of why not
	}{
		{"both", accompany(t, s, nil), "", "", ""},
		{"only the tune", accompany(t, s, []any{"melody"}), "", "", "reference_use melody only"},
		{"only the style", accompany(t, s, []any{"style"}), "", "reference_use style only", ""},
		{"neither", accompany(t, s, nil, "reference", "reference_use"), "", "doesn't take reference, reference_use", "doesn't take reference, reference_use"},
		{"reference alone", accompany(t, s, nil, "reference_use"), "", "doesn't take reference_use", "doesn't take reference_use"},
	} {
		for _, r := range []struct {
			in   json.RawMessage
			want string
		}{{plain, c.plain}, {melody, c.melody}, {style, c.style}} {
			err := s.Fits("music.accompany", c.tool, r.in)
			if (err == nil) != (r.want == "") || err != nil && !strings.Contains(err.Error(), r.want) {
				t.Errorf("%s: %v, want %q", c.name, err, r.want)
			}
		}
	}
	if got := s.Choices("music.accompany", accompany(t, s, []any{"melody"})); len(got) != 1 || len(got["reference_use"]) != 1 || got["reference_use"][0] != "melody" {
		t.Errorf("choices %v", got)
	}
	if err := s.CheckToolSchema("music.accompany", accompany(t, s, []any{"tempo"})); err == nil || !strings.Contains(err.Error(), "tempo") {
		t.Errorf("a use nobody knows: %v", err)
	}
}

func TestReferenceTime(t *testing.T) {
	s := loaded(t)
	says := Time{FixedS: 60, Per: map[string]float64{"track": 1, "reference": 0.5}}
	with := json.RawMessage(`{"track":{"url":"x"},"reference":{"url":"y"},"reference_use":"melody"}`)
	if n, err := s.Expected("music.accompany", says, with, map[string]float64{"track": 30, "reference": 8}); err != nil || n != 94 {
		t.Errorf("%v, %v", n, err)
	}
	if n, err := s.Expected("music.accompany", says, json.RawMessage(`{"track":{"url":"x"}}`), map[string]float64{"track": 30}); err != nil || n != 90 {
		t.Errorf("without one: %v, %v", n, err)
	}
	if got := s.TooLong("music.accompany", map[string]float64{"track": 240, "reference": 30}, with, map[string]float64{"track": 60, "reference": 45}); got != "reference" {
		t.Errorf("too long: %q", got)
	}
}

// Only inputs a tool may leave out can be partners.
func TestPartnersAreOptional(t *testing.T) {
	if got, err := partnerInputs("kinds/music.accompany.json", []string{"reference", "reference_use"}); err != nil || len(got) != 2 {
		t.Errorf("%v, %v", got, err)
	}
	if _, err := partnerInputs("kinds/music.accompany.json", []string{"reference"}); err == nil || !strings.Contains(err.Error(), "reference_use") {
		t.Errorf("%v", err)
	}
}
