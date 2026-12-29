package spec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// How long a job takes (Tool Spec 1.19). A tool may say in its _meta how
// long it usually takes (batiyao/time) and the longest sound or video it
// takes (batiyao/longest_s). Batiyao tells the person the time before they
// ask, sends no longer file, and stops a job Grace after its expected time.
// Both are optional: one that can't be read is left out with a note
// (ListingNotes) and never takes the tool off.

const (
	TimeMeta    = "batiyao/time"
	LongestMeta = "batiyao/longest_s"

	// MostSeconds is the most fixed_s or one number of per may be.
	MostSeconds = 3600
	// MostPer is how many inputs per may name.
	MostPer = 4
	// LeastLength is the smallest batiyao/longest_s, in seconds: every
	// sample a self-test sends is shorter.
	LeastLength = 5
	// LeastReference is the shortest music.accompany's reference may be, in
	// seconds (since 1.22): Batiyao sends none shorter.
	LeastReference = 3
	// LengthSlack is how much longer than a tool's longest_s a file may be,
	// in seconds, and still count as fitting: a sound cut at 30 s comes out
	// at 30.04.
	LengthSlack = 0.5
	// Grace is how long after its expected time a job is stopped, in
	// seconds.
	Grace = 300
	// NoTimeLimit is the limit, in seconds, of a job on a tool that states
	// no time.
	NoTimeLimit = 900
)

// unit is what one unit of an input is, for a tool's time.
type unit string

const (
	unitNumber unit = "number" // duration_s, count: 1
	unitLength unit = "length" // a sound or a video: one second of it
	unitText   unit = "text"   // 1,000 characters
	unitList   unit = "list"   // one item
)

// timeInput is an input a tool's time may name.
type timeInput struct {
	unit unit
	def  *float64 // a number's default
}

// timeInputs reads the inputs of a kind a tool's time may name: duration_s
// and count, each sound and video, each text whose length a tool may state,
// and each list. No other number says how much is made.
func timeInputs(schema string, texts map[string]text) (map[string]timeInput, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Properties map[string]struct {
					Ref     string `json:"$ref"`
					Type    string `json:"type"`
					Default any    `json:"default"`
				} `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := map[string]timeInput{}
	for name, p := range doc.Properties.Inputs.Properties {
		_, isText := texts[name]
		switch {
		case name == "duration_s" || name == "count":
			in := timeInput{unit: unitNumber}
			if d, ok := p.Default.(float64); ok {
				in.def = &d
			}
			out[name] = in
		case strings.HasSuffix(p.Ref, "/AudioRef") || strings.HasSuffix(p.Ref, "/VideoRef"):
			out[name] = timeInput{unit: unitLength}
		case isText:
			out[name] = timeInput{unit: unitText}
		case p.Type == "array":
			out[name] = timeInput{unit: unitList}
		}
	}
	return out, nil
}

// TimeInputs lists the inputs of a kind a tool's batiyao/time may name,
// sorted.
func (s *Spec) TimeInputs(kind string) []string { return sortedKeys(s.times[kind]) }

// TimeUnit says in words what one unit of such an input is.
func (s *Spec) TimeUnit(kind, name string) string {
	switch in := s.times[kind][name]; {
	case name == "duration_s":
		return "second"
	case in.unit == unitNumber:
		return "one"
	case in.unit == unitLength:
		return "second of it"
	case in.unit == unitText:
		return "1,000 characters"
	case in.unit == unitList:
		return "item"
	}
	return ""
}

// LengthInputs lists a kind's inputs that are a sound or a video, sorted:
// those a tool's batiyao/longest_s may name.
func (s *Spec) LengthInputs(kind string) []string {
	var out []string
	for name, in := range s.times[kind] {
		if in.unit == unitLength {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Time is how long a tool usually takes: FixedS, the same for every
// request, and Per, the seconds to add for each unit of an input.
type Time struct {
	FixedS float64            `json:"fixed_s"`
	Per    map[string]float64 `json:"per,omitempty"`
}

// stated says whether a tool's _meta has a statement at all.
func stated(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// ToolTime reads a tool's _meta batiyao/time; nil when it states none.
func (s *Spec) ToolTime(kind string, raw json.RawMessage) (*Time, error) {
	if !stated(raw) {
		return nil, nil
	}
	var got struct {
		FixedS *float64            `json:"fixed_s"`
		Per    map[string]*float64 `json:"per"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return nil, errors.New(`it isn't written like {"fixed_s": 28, "per": {"duration_s": 0.22}}`)
	}
	switch {
	case got.FixedS == nil:
		return nil, errors.New("it has no fixed_s, the seconds every request takes (0 if none)")
	case *got.FixedS < 0 || *got.FixedS > MostSeconds:
		return nil, fmt.Errorf("fixed_s is %v; it is 0 to %d seconds", *got.FixedS, MostSeconds)
	case len(got.Per) > MostPer:
		return nil, fmt.Errorf("per names %d inputs; it takes at most %d", len(got.Per), MostPer)
	}
	t := &Time{FixedS: *got.FixedS}
	for _, name := range sortedKeys(got.Per) {
		n := got.Per[name]
		if _, ok := s.times[kind][name]; !ok {
			may := "none"
			if l := s.TimeInputs(kind); len(l) > 0 {
				may = strings.Join(l, ", ")
			}
			return nil, fmt.Errorf("per names %s; for %s it may name: %s", clipWord(name), kind, may)
		}
		if n == nil || *n <= 0 || *n > MostSeconds {
			return nil, fmt.Errorf("per gives %s a number that isn't above 0 and at most %d seconds", name, MostSeconds)
		}
		if t.Per == nil {
			t.Per = map[string]float64{}
		}
		t.Per[name] = *n
	}
	return t, nil
}

// ToolLongest reads a tool's _meta batiyao/longest_s: the longest sound or
// video it takes in each input that is one, in seconds; nil when it states
// none.
func (s *Spec) ToolLongest(kind string, raw json.RawMessage) (map[string]float64, error) {
	if !stated(raw) {
		return nil, nil
	}
	var got map[string]*float64
	if err := json.Unmarshal(raw, &got); err != nil {
		return nil, errors.New(`it isn't written like {"audio": 30}`)
	}
	var out map[string]float64
	for _, name := range sortedKeys(got) {
		n := got[name]
		if s.times[kind][name].unit != unitLength {
			may := "none"
			if l := s.LengthInputs(kind); len(l) > 0 {
				may = strings.Join(l, ", ")
			}
			return nil, fmt.Errorf("it names %s; the sounds and videos of %s are: %s", clipWord(name), kind, may)
		}
		if n == nil || *n < LeastLength {
			return nil, fmt.Errorf("it gives %s a number under %d seconds; a tool takes at least that", name, LeastLength)
		}
		if out == nil {
			out = map[string]float64{}
		}
		out[name] = *n
	}
	return out, nil
}

// clipWord keeps a name from a tool short enough for a sentence.
func clipWord(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "..."
	}
	return s
}

// Used is how many seconds of its sound or video a request uses: all of
// it, but video.motion uses only the video's first duration_s (15 when left
// out), and video.restyle and video.recast its first 30.
func (s *Spec) Used(kind, input string, length float64, inputs json.RawMessage) float64 {
	switch {
	case kind == "video.motion" && input == "video":
		most := 15.0
		var in struct {
			DurationS *float64 `json:"duration_s"`
		}
		if json.Unmarshal(inputs, &in) == nil && in.DurationS != nil {
			most = *in.DurationS
		}
		return min(length, most)
	case (kind == "video.restyle" || kind == "video.recast") && input == "video":
		return min(length, 30)
	}
	return length
}

// Expected is how many seconds a tool that takes t needs for a request's
// inputs (a JSON object). lengths are the seconds of each sound and video
// in it, by input. An error when the time needs one that lengths doesn't
// have.
func (s *Spec) Expected(kind string, t Time, inputs json.RawMessage, lengths map[string]float64) (float64, error) {
	var got map[string]json.RawMessage
	if err := json.Unmarshal(inputs, &got); err != nil {
		return 0, fmt.Errorf("the inputs aren't a JSON object: %w", err)
	}
	has := func(name string) bool { return stated(got[name]) }
	length := func(name string) (float64, error) {
		if !has(name) {
			return 0, nil
		}
		n, ok := lengths[name]
		if !ok {
			return 0, fmt.Errorf("the length of %s isn't known", name)
		}
		return s.Used(kind, name, n, inputs), nil
	}
	sum := t.FixedS
	for _, name := range sortedKeys(t.Per) {
		in, ok := s.times[kind][name]
		if !ok {
			return 0, fmt.Errorf("%s has no input %s that counts", kind, name)
		}
		units := 0.0
		var err error
		switch in.unit {
		case unitNumber:
			var n *float64
			if has(name) && json.Unmarshal(got[name], &n) != nil {
				return 0, fmt.Errorf("%s isn't a number", name)
			}
			switch {
			case n != nil:
				units = *n
			case in.def != nil:
				units = *in.def
			case name == "duration_s":
				units, err = resultLength(kind, got, length)
			}
		case unitLength:
			units, err = length(name)
		case unitText:
			units = float64(s.TextLengths(kind, inputs)[name]) / 1000
		case unitList:
			units = float64(s.Counts(kind, inputs)[name])
		}
		if err != nil {
			return 0, err
		}
		sum += t.Per[name] * units
	}
	return sum, nil
}

// resultLength is how long the result will be when duration_s is left out:
// as long as the video of video.motion, or as what is said in video.speak
// (two speakers in turn: both; at once: the longer one).
func resultLength(kind string, got map[string]json.RawMessage, length func(string) (float64, error)) (float64, error) {
	switch kind {
	case "video.motion":
		return length("video")
	case "video.speak":
		a, err := length("audio")
		if err != nil {
			return 0, err
		}
		b, err := length("second_audio")
		if err != nil {
			return 0, err
		}
		var speakers string
		_ = json.Unmarshal(got["speakers"], &speakers)
		if speakers == "together" {
			return max(a, b), nil
		}
		return a + b, nil
	}
	return 0, nil
}

// TooLong names the first sound or video, by input, that is longer than a
// tool takes (LengthSlack over still fits), or "". Only the part a request
// uses counts (Used).
func (s *Spec) TooLong(kind string, longest map[string]float64, inputs json.RawMessage, lengths map[string]float64) string {
	for _, name := range sortedKeys(longest) {
		if n, ok := lengths[name]; ok && s.Used(kind, name, n, inputs) > longest[name]+LengthSlack {
			return name
		}
	}
	return ""
}

// Times is t with every number f times as large, as Batiyao corrects what
// a tool states by what it measures.
func (t Time) Times(f float64) Time {
	round := func(n float64) float64 { return math.Round(n*f*1000) / 1000 }
	out := Time{FixedS: round(t.FixedS)}
	for name, n := range t.Per {
		if out.Per == nil {
			out.Per = map[string]float64{}
		}
		out.Per[name] = round(n)
	}
	return out
}

// WholeSeconds rounds a time up to whole seconds.
func WholeSeconds(s float64) int { return int(math.Ceil(s - 1e-6)) }

// LimitSeconds is when a job is stopped, in seconds from handing it to the
// tool: Grace after its expected time, as the tool states it or as Batiyao
// corrects it, whichever is longer.
func LimitSeconds(stated, corrected float64) int {
	return WholeSeconds(max(stated, corrected)) + Grace
}

// sampleLengths are the seconds of the sounds and videos in
// v1/samples/media.
var sampleLengths = map[string]float64{"sound.mp3": 3.03, "sound.m4a": 3, "sound.wav": 3, "clip.mp4": 2, "walk.mp4": 2.5, "voice.m4a": 4.84, "hum.m4a": 4.6, "band.m4a": 4.7}

// SampleLengths are the seconds of each sound and video a self-test's call
// carries, by input.
func (s *Spec) SampleLengths(kind string, arguments json.RawMessage) map[string]float64 {
	out := map[string]float64{}
	var got map[string]json.RawMessage
	if json.Unmarshal(arguments, &got) != nil {
		return out
	}
	for _, name := range s.LengthInputs(kind) {
		var f struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(got[name], &f) != nil || f.Data == "" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			continue
		}
		for _, file := range sortedKeys(sampleLengths) {
			if b, err := files.ReadFile("v1/samples/media/" + file); err == nil && bytes.Equal(b, data) {
				out[name] = sampleLengths[file]
			}
		}
	}
	return out
}
