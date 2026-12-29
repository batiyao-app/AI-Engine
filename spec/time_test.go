package spec

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

// Tool Spec 1.19 (owner, 2026-12-27: "define how we can allow the engines
// tell how long thier services usually take"): the shared cases in
// v1/samples/time are the numbers every app and Batiyao must get too.
func readSample(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := files.ReadFile("v1/samples/time/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func loaded(t *testing.T) *Spec {
	t.Helper()
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestExpectedSamples(t *testing.T) {
	s := loaded(t)
	var f struct {
		Cases []struct {
			Name, Kind      string
			Time, Corrected json.RawMessage
			Inputs          json.RawMessage
			Lengths         map[string]float64
			ExpectedS       int `json:"expected_s"`
			LimitS          int `json:"limit_s"`
		}
	}
	readSample(t, "expected.json", &f)
	if len(f.Cases) < 15 {
		t.Fatalf("%d cases", len(f.Cases))
	}
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			says, err := s.ToolTime(c.Kind, c.Time)
			if err != nil || says == nil {
				t.Fatalf("%v, %v", says, err)
			}
			stated, err := s.Expected(c.Kind, *says, c.Inputs, c.Lengths)
			if err != nil {
				t.Fatal(err)
			}
			now := stated
			if c.Corrected != nil {
				fixed, err := s.ToolTime(c.Kind, c.Corrected)
				if err != nil {
					t.Fatal(err)
				}
				if now, err = s.Expected(c.Kind, *fixed, c.Inputs, c.Lengths); err != nil {
					t.Fatal(err)
				}
			}
			if WholeSeconds(now) != c.ExpectedS || LimitSeconds(stated, now) != c.LimitS {
				t.Errorf("%d s, stopped at %d; want %d and %d", WholeSeconds(now), LimitSeconds(stated, now), c.ExpectedS, c.LimitS)
			}
		})
	}
}

func TestLongestSamples(t *testing.T) {
	s := loaded(t)
	var f struct {
		Cases []struct {
			Name, Kind string
			LongestS   json.RawMessage `json:"longest_s"`
			Inputs     json.RawMessage
			Lengths    map[string]float64
			TooLong    string `json:"too_long"`
		}
	}
	readSample(t, "longest.json", &f)
	for _, c := range f.Cases {
		longest, err := s.ToolLongest(c.Kind, c.LongestS)
		if err != nil || longest == nil {
			t.Fatalf("%s: %v, %v", c.Name, longest, err)
		}
		if got := s.TooLong(c.Kind, longest, c.Inputs, c.Lengths); got != c.TooLong {
			t.Errorf("%s: %q, want %q", c.Name, got, c.TooLong)
		}
	}
}

func TestStatementsNotRead(t *testing.T) {
	s := loaded(t)
	var f struct {
		Cases []struct {
			Name, Kind, Meta string
			Value            json.RawMessage
		}
	}
	readSample(t, "not-read.json", &f)
	d, err := s.MCPKind("music.generate")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range f.Cases {
		var err error
		if c.Meta == TimeMeta {
			var got *Time
			if got, err = s.ToolTime(c.Kind, c.Value); got != nil {
				t.Errorf("%s: read as %+v", c.Name, got)
			}
		} else {
			var got map[string]float64
			if got, err = s.ToolLongest(c.Kind, c.Value); got != nil {
				t.Errorf("%s: read as %v", c.Name, got)
			}
		}
		if err == nil {
			t.Errorf("%s: no problem named", c.Name)
		}
		if c.Kind != "music.generate" {
			continue
		}
		tool := ListedTool{Name: "o/song", Kind: c.Kind, Model: "m1", InputSchema: d.InputSchema}
		if c.Meta == TimeMeta {
			tool.Time = c.Value
		} else {
			tool.LongestS = c.Value
		}
		notes := s.ListingNotes("", []ListedTool{tool})
		if len(notes) != 1 || notes[0].Code != NoteMetaNotRead || notes[0].Tool != "o/song" || !strings.Contains(notes[0].Text, c.Meta) {
			t.Errorf("%s: notes %+v", c.Name, notes)
		}
	}
	// None stated, or null: nothing to say.
	for _, raw := range []string{"", "null", " null "} {
		if got, err := s.ToolTime("music.generate", json.RawMessage(raw)); got != nil || err != nil {
			t.Errorf("%q: %v, %v", raw, got, err)
		}
		if got, err := s.ToolLongest("video.speak", json.RawMessage(raw)); got != nil || err != nil {
			t.Errorf("%q: %v, %v", raw, got, err)
		}
	}
	// A tool with a statement of its own that a later version adds is read.
	if got, err := s.ToolTime("music.generate", json.RawMessage(`{"fixed_s":0,"later":true}`)); err != nil || got == nil {
		t.Errorf("a key from later: %v, %v", got, err)
	}
	// A long name of the tool's own is cut in the note.
	if _, err := s.ToolTime("music.generate", json.RawMessage(`{"fixed_s":1,"per":{"`+strings.Repeat("x", 5000)+`":1}}`)); err == nil || len(err.Error()) > 300 {
		t.Errorf("long name: %v", err)
	}
}

func TestTimeInputs(t *testing.T) {
	s := loaded(t)
	for kind, want := range map[string]string{
		"music.generate":   "duration_s lyrics prompt",
		"image.generate":   "count prompt",
		"video.speak":      "audio duration_s prompt second_audio",
		"audio.separate":   "audio stems",
		"music.accompany":  "instruments lyrics prompt reference track",
		"music.repaint":    "lyrics prompt track",
		"text.generate":    "prompt",
		"text.transform":   "files instruction text",
		"video.generate":   "duration_s prompt reference_images",
		"video.recast":     "prompt video",
		"audio.voice":      "text voice_sample",
		"template":         "",
		"template.render":  "",
		"no.such":          "",
		"audio.transcribe": "audio",
	} {
		if got := strings.Join(s.TimeInputs(kind), " "); got != want {
			t.Errorf("%s: %q, want %q", kind, got, want)
		}
	}
	if got := strings.Join(s.LengthInputs("video.speak"), " "); got != "audio second_audio" {
		t.Errorf("video.speak's sounds: %q", got)
	}
	// A template tool may say a fixed time, and nothing per input.
	if tm, err := s.ToolTime(TemplateKind, json.RawMessage(`{"fixed_s":90}`)); err != nil || tm.FixedS != 90 {
		t.Errorf("template: %v, %v", tm, err)
	}
}

func TestExpectedNeedsLengths(t *testing.T) {
	s := loaded(t)
	in := json.RawMessage(`{"image":{},"audio":{"url":"x"},"prompt":"hi"}`)
	if _, err := s.Expected("video.speak", Time{FixedS: 1, Per: map[string]float64{"audio": 1}}, in, nil); err == nil || !strings.Contains(err.Error(), "audio") {
		t.Errorf("a length nobody knows: %v", err)
	}
	// Not needed, so not asked for.
	if n, err := s.Expected("video.speak", Time{FixedS: 7}, in, nil); err != nil || n != 7 {
		t.Errorf("%v, %v", n, err)
	}
	if n, err := s.Expected("video.speak", Time{FixedS: 1, Per: map[string]float64{"duration_s": 2}}, json.RawMessage(`{"duration_s":3.5}`), nil); err != nil || n != 8 {
		t.Errorf("%v, %v", n, err)
	}
	if _, err := s.Expected("music.generate", Time{Per: map[string]float64{"duration_s": 2}}, json.RawMessage(`{"duration_s":"long"}`), nil); err == nil {
		t.Error("a length in words was taken")
	}
	got := Time{FixedS: 28, Per: map[string]float64{"duration_s": 0.22}}.Times(1.4)
	if got.FixedS != 39.2 || got.Per["duration_s"] != 0.308 {
		t.Errorf("corrected: %+v", got)
	}
}

// The self-test's own sounds and videos are as long as the table says, and
// shorter than any tool may say it takes.
func TestSampleLengths(t *testing.T) {
	s := loaded(t)
	ffprobe, _ := exec.LookPath("ffprobe")
	for name, want := range sampleLengths {
		if want >= LeastLength {
			t.Errorf("%s is %v s; a tool may take only %d", name, want, LeastLength)
		}
		if ffprobe == "" {
			continue
		}
		out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", "v1/samples/media/"+name).Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); got < want-0.05 || got > want+0.05 {
			t.Errorf("%s is %v s, the table says %v", name, got, want)
		}
	}
	dir, err := os.ReadDir("v1/samples/media")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range dir {
		if n := f.Name(); !strings.HasSuffix(n, ".md") && !strings.HasSuffix(n, ".png") && !strings.HasSuffix(n, ".jpg") && sampleLengths[n] == 0 {
			t.Errorf("%s has no length in the table", n)
		}
	}
	for _, k := range s.Kinds() {
		if len(s.LengthInputs(k.Kind)) == 0 {
			continue
		}
		args, err := s.SampleArguments(k.Kind)
		if err != nil {
			t.Fatal(err)
		}
		var in map[string]json.RawMessage
		_ = json.Unmarshal(args, &in)
		got := s.SampleLengths(k.Kind, args)
		for _, name := range s.LengthInputs(k.Kind) {
			if in[name] != nil && got[name] == 0 {
				t.Errorf("%s: no length for the sample's %s", k.Kind, name)
			}
		}
	}
}
