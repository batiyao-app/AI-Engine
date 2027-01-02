package spec

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

func loadPlan(t *testing.T, name string) (*Spec, *Plan) {
	t.Helper()
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := files.ReadFile("v1/samples/plans/valid/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	p, problems := s.CheckPlan(raw)
	if len(problems) > 0 {
		t.Fatalf("%s: %v", name, problems)
	}
	return s, p
}

// Tool Spec 1.24 (PLATFORM_REQUIREMENTS §170.2): every good sample is a
// plan, and each bad one is refused with a sentence for its author that says
// what to change, where.
func TestPlanSamples(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := fs.ReadDir(files, "v1/samples/plans/valid")
	if len(entries) < 4 {
		t.Fatalf("%d good plans", len(entries))
	}
	for _, e := range entries {
		loadPlan(t, strings.TrimSuffix(e.Name(), ".json"))
	}

	want := map[string][]string{
		"one-step":                  {"Steps: there are 1; at least 2."},
		"nine-steps":                {"Steps: there are 9; at most 8."},
		"four-blanks":               {"Slots: there are 4; at most 3."},
		"title-too-long":            {"Title, en: it has 38 characters; at most 30."},
		"title-names-a-model":       {"The title names the model qwen4-35b; people choose a template by what it makes."},
		"title-not-in-its-language": {"The description isn't there in hi, the plan's own language.", "The label of slot photo isn't there in hi, the plan's own language.", "The label of slot topic isn't there in hi, the plan's own language.", "Step script: Its title isn't there in hi, the plan's own language.", "Step voice: Its title isn't there in hi, the plan's own language.", "Step talking: Its title isn't there in hi, the plan's own language."},
		"written-by-batiyao":        {`Leave "author" out: Batiyao writes it.`, `Leave "id" out: Batiyao writes it.`, `Leave "version" out: Batiyao writes it.`},
		"step-names-a-model":        {`Step script: A step can't name its model; "suggests" is where to say which ones you tried.`},
		"input-names-a-model":       {`Step script: A step can't name its model; "suggests" is where to say which ones you tried.`},
		"step-names-a-machine":      {`Step script: A plan has no "instance" here.`},
		"copied-voice":              {"Step voice: The kind audio.voice can't be a step: a copied voice needs the person's own word for it, which a plan can't ask for yet."},
		"unknown-kind":              {"Step voice: There is no kind audio.sing."},
		"most-missing":              {`Step script: A later step reads the result, so say how long it may be: "most": {"chars": 400}.`},
		"voice-not-in-the-list":     {"Step voice: There is no voice female-9; the voices are female-1, female-2, female-3, female-4, female-5, male-1, male-2, male-3, male-4, male-5."},
		"title-names-a-model-apart": {"The title names the model flux-2-klein-9b; people choose a template by what it makes."},
		"one-where-a-list-belongs":  {`Step scene_2: "images" is a list, so write "images": [{"step":"base"}].`},
		"list-where-one-belongs":    {`Step talking: "audio" takes one thing, not a list, so write "audio": {"step":"voice"}.`},
		"choice-for-a-sound":        {`Step parts: "audio" takes a sound, but slot mood is a Choice.`},
		"one-of-two-inputs":         {`Step band: "reference" also needs "reference_use".`},
		"nothing-to-change":         {`Step shorter: With story left empty: "text" or "files" is missing.`},
		"language-by-name":          {`Step voice: "language": "English" isn't a language's code, such as en, hi or pt-BR.`},
		"most-in-seconds-for-words": {`Step script: How long a result of text.generate may be is said in chars, not in seconds: "most": {"chars": 400}.`},
		"most-on-a-video":           {`Step talking: Leave "most" out: how long a result of video.speak is follows from its inputs.`},
		"most-nobody-reads":         {`Step read: Leave "most" out: no later step reads the result.`},
		"most-and-max-tokens":       {`Step script: Leave "max_tokens" out: Batiyao works it out from "most".`},
		"most-beyond-the-next-step": {`Step voice: "text" has 60000 characters with the text of step script; at most 5000.`},
		"reads-a-later-step":        {`Step script: "prompt" reads step voice, but a step reads only the steps before it.`},
		"reads-no-step":             {`Step voice: "text" reads step words, and there is none.`},
		"sound-as-a-picture":        {"Slot photo is asked for, but no step uses it.", `Step talking: "image" takes a picture, but step voice makes a sound.`},
		"sound-in-the-words":        {`Step talking: Step voice makes a sound, so {voice} can't stand in the words of "prompt".`},
		"step-for-nothing":          {"Step talking: It would be paid for nothing: no later step reads it, and it isn't one of the results."},
		"slot-for-nothing":          {"Slot mood is asked for, but no step uses it."},
		"look-first-at-the-end":     {`"look_first" names the last step, after which there is nothing left to decide.`},
		"result-not-a-step":         {"The results name step film, and there is none."},
		"blank-without-text":        {"Slot topic is asked for, but no step uses it.", `Step script: {topic} in "prompt" would be sent as it stands; to fill it in, write {"text": "…"}.`},
		"input-missing":             {`Step voice: The kind audio.speech needs the input "voice".`},
		"input-not-of-the-kind":     {`Step voice: The kind audio.speech has no input "mood".`},
		"needed-blank-left-out":     {`Step talking: With photo left empty: "image" is missing.`},
		"two-steps-one-name":        {"Step script: Another step has the same name.", `Step talking: "audio" reads step voice, and there is none.`},
		"step-named-like-a-slot":    {"Step topic: It has the same name as a slot."},
		"part-not-named":            {`Step clip: Step parts gives 2 parts, in an order of the machine's own, so say which: {"step": "parts", "stem": "vocals"}.`},
		"part-not-asked-for":        {"Step clip: Step parts gives no drums."},
		"file-beyond-the-last":      {"Step scene_2: Step base gives 2 files, and file counts from 0, so there is no file 2."},
		"choice-with-a-cover":       {"Choice slow of slot mood has a cover or preview; a plan's choices are words only."},
		"setting-from-a-step":       {`Step voice: "language" is a setting: give it a fixed value, or a slot that is a Choice.`},
		"two-at-once":               {"Slot photo is asked for, but no step uses it.", `Step script: A later step reads the result, so say how long it may be: "most": {"chars": 400}.`, `Step talking: "image" takes a picture, but step voice makes a sound.`},
	}
	entries, _ = fs.ReadDir(files, "v1/samples/plans/invalid")
	seen := 0
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		raw, _ := files.ReadFile("v1/samples/plans/invalid/" + e.Name())
		for range 3 { // the same words in the same order every time
			p, problems := s.CheckPlan(raw)
			var got []string
			for _, x := range problems {
				got = append(got, x.String())
			}
			if p != nil || !slices.Equal(got, want[name]) {
				t.Errorf("%s:\n got %q\nwant %q", name, got, want[name])
				break
			}
		}
		if want[name] != nil {
			seen++
		}
	}
	if seen != len(want) {
		t.Errorf("%d of %d bad plans are there", seen, len(want))
	}

	for raw, words := range map[string]string{``: "It isn't JSON", `[]`: "it has to be an object", `{}`: `"title" is missing`, `{"steps": [7]}`: "Step number 1:"} {
		if _, problems := s.CheckPlan([]byte(raw)); len(problems) == 0 || !strings.Contains(strings.Join(texts(problems), " "), words) {
			t.Errorf("%q: %v, want %q", raw, problems, words)
		}
	}
}

func texts(problems []PlanProblem) []string {
	var out []string
	for _, p := range problems {
		out = append(out, p.String())
	}
	return out
}

// What the server and the screens need to know of a plan: who reads what,
// and what is old once a step is made again.
func TestPlanSteps(t *testing.T) {
	_, p := loadPlan(t, "photo-says-it")
	steps := p.Steps()
	if len(steps) != 3 || steps[0].ID != "script" || steps[1].ID != "voice" || steps[2].ID != "talking" {
		t.Fatalf("steps %+v", steps)
	}
	script, voice, talking := steps[0], steps[1], steps[2]
	if script.MostChars != 400 || voice.MostSeconds != 30 || script.Title["en"] != "Words" || !slices.Equal(script.Suggests, []string{"qwen4-35b"}) {
		t.Errorf("%+v %+v", script, voice)
	}
	if !slices.Equal(script.Slots, []string{"topic"}) || script.Steps != nil || !slices.Equal(voice.Steps, []string{"script"}) || voice.Slots != nil {
		t.Errorf("script sees %v %v, voice %v %v", script.Slots, script.Steps, voice.Slots, voice.Steps)
	}
	if !slices.Equal(talking.Slots, []string{"photo"}) || !slices.Equal(talking.Steps, []string{"voice"}) {
		t.Errorf("talking sees %v %v", talking.Slots, talking.Steps)
	}
	if b, _ := json.Marshal(talking.From); string(b) != `{"audio":{"steps":["voice"]},"image":{"slots":["photo"]}}` {
		t.Errorf("talking is made from %s", b)
	}
	if !slices.Equal(p.Results(), []string{"talking"}) || p.LookFirst() != "script" {
		t.Errorf("results %v, look first %q", p.Results(), p.LookFirst())
	}
	if got := p.Later("script"); !slices.Equal(got, []string{"voice", "talking"}) {
		t.Errorf("after script: %v", got)
	}
	if got := p.Later("talking"); got != nil {
		t.Errorf("after talking: %v", got)
	}
	_, p = loadPlan(t, "picture-that-moves")
	if got := p.Later("base"); !slices.Equal(got, []string{"scene_2", "clip"}) {
		t.Errorf("after base: %v", got) // the music hangs on no picture
	}
}

// What isn't wrong but leaves fewer tools to make a step.
func TestPlanAdvice(t *testing.T) {
	s, p := loadPlan(t, "photo-says-it")
	if got := s.PlanAdvice(p); got != nil {
		t.Errorf("a plan every tool can make: %v", got)
	}
	raw, _ := files.ReadFile("v1/samples/plans/valid/photo-says-it.json")
	long := strings.Replace(string(raw), `"chars": 400`, `"chars": 1300`, 1)
	long = strings.Replace(long, `"kind": "video.speak",
      "inputs": {"image": {"slot": "photo"}, "audio": {"step": "voice"}, `, `"kind": "music.accompany",
      "inputs": {"track": {"step": "voice"}, "reference": {"step": "voice"}, "reference_use": "melody", "instruments": ["drums"], `, 1)
	long = strings.Replace(long, `"required": ["photo", "topic"]`, `"required": ["topic"]`, 1)
	var doc map[string]any
	_ = json.Unmarshal([]byte(long), &doc)
	delete(doc["slots"].(map[string]any)["properties"].(map[string]any), "photo")
	b, _ := json.Marshal(doc)
	p, problems := s.CheckPlan(b)
	if problems != nil {
		t.Fatal(problems)
	}
	if got, want := texts(s.PlanAdvice(p)), []string{
		`Step voice: "text" may get 1300 characters. Every tool takes 1200; only those that say they take more can make it.`,
		`Step talking: Only some tools take "reference", so fewer can make it.`,
		`Step talking: Only some tools take "reference_use", so fewer can make it.`,
	}; !slices.Equal(got, want) {
		t.Errorf("advice %q", got)
	}
}

func inputsOf(t *testing.T, req *StepRequest) map[string]any {
	t.Helper()
	var in map[string]any
	if err := json.Unmarshal(req.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

const planPhoto = `{"url": "https://api.batiyao.com/u/1", "mime_type": "image/jpeg"}`

// A step's request before anything is made: for choosing and pricing its
// maker, with the earlier results at their longest.
func TestPlanRequestBeforehand(t *testing.T) {
	s, p := loadPlan(t, "photo-says-it")
	in := PlanInput{Slots: json.RawMessage(`{"topic": "our new {bakery}", "photo": ` + planPhoto + `}`)}
	script, err := s.PlanRequest(p, in, "script")
	if err != nil {
		t.Fatal(err)
	}
	if got := inputsOf(t, script); got["prompt"] != "Write what one person says to the camera about: our new {bakery}. At most 60 words. Only the spoken words." || got["max_tokens"] != 400.0 || got["language"] != "en" || script.Assumed != nil {
		t.Errorf("script: %s, assumed %v", script.Inputs, script.Assumed)
	}
	voice, err := s.PlanRequest(p, in, "voice")
	if err != nil {
		t.Fatal(err)
	}
	if n := s.TextLengths("audio.speech", voice.Inputs)["text"]; n != 400 || !slices.Equal(voice.Assumed, []string{"script"}) {
		t.Errorf("voice: %d characters, assumed %v", n, voice.Assumed)
	}
	talking, err := s.PlanRequest(p, in, "talking")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(talking.Lengths, map[string]float64{"audio": 30}) || !slices.Equal(talking.Assumed, []string{"voice"}) {
		t.Errorf("talking: %v, assumed %v", talking.Lengths, talking.Assumed)
	}
	// The time and the limits of a tool are worked out from it as ever.
	if sec, err := s.Expected("video.speak", Time{FixedS: 20, Per: map[string]float64{"duration_s": 8}}, talking.Inputs, talking.Lengths); err != nil || sec != 260 {
		t.Errorf("expected %v, %v", sec, err)
	}
	if name := s.TooLong("video.speak", map[string]float64{"audio": 20}, talking.Inputs, talking.Lengths); name != "audio" {
		t.Errorf("too long: %q", name)
	}

	// How long a result will be follows from the request that makes it.
	s, p = loadPlan(t, "song-from-an-idea")
	in = PlanInput{Slots: json.RawMessage(`{"idea": "rain", "mood": "dance"}`)}
	parts, err := s.PlanRequest(p, in, "parts")
	if err != nil || parts.Lengths["audio"] != 120 || !slices.Equal(parts.Assumed, []string{"song"}) {
		t.Errorf("parts: %+v, %v", parts, err)
	}
	song, err := s.PlanRequest(p, in, "song")
	if err != nil || inputsOf(t, song)["prompt"] != "fast dance pop, drums and bass, one clear voice" {
		t.Errorf("song: %+v, %v", song, err)
	}
	// A recording's length is known only when it was measured.
	s, p = loadPlan(t, "retell-a-recording")
	sound := json.RawMessage(`{"story": {"url": "https://api.batiyao.com/u/2", "mime_type": "audio/mp4"}}`)
	if req, err := s.PlanRequest(p, PlanInput{Slots: sound}, "written"); err != nil || len(req.Lengths) != 0 {
		t.Errorf("not measured: %+v, %v", req, err)
	}
	if req, err := s.PlanRequest(p, PlanInput{Slots: sound, Seconds: map[string]float64{"story": 90}}, "written"); err != nil || req.Lengths["audio"] != 90 {
		t.Errorf("measured: %+v, %v", req, err)
	}
	if req, err := s.PlanRequest(p, PlanInput{Slots: sound}, "shorter"); err != nil || inputsOf(t, req)["max_tokens"] != 900.0 || s.TextLengths("text.transform", req.Inputs)["text"] != 9000 {
		t.Errorf("shorter: %v", err)
	}
	// A token for each character, but no more than a tool may be asked for.
	raw, _ := files.ReadFile("v1/samples/plans/valid/retell-a-recording.json")
	long := strings.Replace(string(raw), `"chars": 900}`, `"chars": 9500}`, 1)
	long = strings.Replace(long, `"audio.speech", "inputs": {"text": {"step": "shorter"}, "voice": "male-2", "language": "en"}`, `"text.transform", "inputs": {"instruction": "Make it rhyme.", "text": {"step": "shorter"}}`, 1)
	p, problems := s.CheckPlan([]byte(long))
	if problems != nil {
		t.Fatal(problems)
	}
	if req, err := s.PlanRequest(p, PlanInput{Slots: sound}, "shorter"); err != nil || inputsOf(t, req)["max_tokens"] != 8192.0 {
		t.Errorf("a long text: %v, %v", req, err)
	}
}

// A step's request from the results so far: what is really sent.
func TestPlanRequestFromResults(t *testing.T) {
	s, p := loadPlan(t, "photo-says-it")
	in := PlanInput{Slots: json.RawMessage(`{"topic": "bread", "photo": ` + planPhoto + `}`), Results: map[string]PlanResult{
		"script": {Text: "Good morning! {topic} is here."},
		"voice":  {Files: []PlanFile{{URL: "https://api.batiyao.com/r/v", MimeType: "audio/mpeg", Name: "voice.mp3", Seconds: 24}}},
	}}
	voice, err := s.PlanRequest(p, in, "voice")
	if err != nil || voice.Assumed != nil || inputsOf(t, voice)["text"] != "Good morning! {topic} is here." {
		t.Errorf("voice: %+v, %v", voice, err)
	}
	talking, err := s.PlanRequest(p, in, "talking")
	if err != nil || talking.Assumed != nil || talking.Lengths["audio"] != 24 {
		t.Fatalf("talking: %+v, %v", talking, err)
	}
	if got, want := string(talking.Inputs), `{"audio":{"mime_type":"audio/mpeg","name":"voice.mp3","url":"https://api.batiyao.com/r/v"},"image":{"mime_type":"image/jpeg","url":"https://api.batiyao.com/u/1"},"prompt":"A person talks to the camera, calm and friendly."}`; got != want {
		t.Errorf("talking:\n%s\n%s", got, want)
	}
	// A length that couldn't be measured counts as the longest it may be.
	in.Results["voice"].Files[0].Seconds = 0
	if req, err := s.PlanRequest(p, in, "talking"); err != nil || req.Lengths["audio"] != 30 {
		t.Errorf("not measured: %+v, %v", req, err)
	}

	// Too long for any tool: nothing is cut, and the step it came from is named.
	in.Results["script"] = PlanResult{Text: strings.Repeat("क", 5001)}
	_, err = s.PlanRequest(p, in, "voice")
	var long *PlanTooLong
	if !errors.As(err, &long) || *long != (PlanTooLong{Input: "text", From: "script", Length: 5001, Longest: 5000, Unit: "chars"}) {
		t.Errorf("too long: %v", err)
	}

	// What was filled in has to fit, by slot.
	for slots, slot := range map[string]string{
		`{"photo": ` + planPhoto + `}`: "topic",
		`{"topic": "bread"}`:           "photo",
		`{"topic": "bread", "photo": ` + planPhoto + `, "mood": "calm"}`:                         "mood",
		`{"topic": "` + strings.Repeat("a", 301) + `", "photo": ` + planPhoto + `}`:              "topic",
		`{"topic": "bread", "photo": {"url": "https://x.example/a", "mime_type": "image/jpeg"}}`: "photo",
	} {
		_, err := s.PlanRequest(p, PlanInput{Slots: json.RawMessage(slots)}, "script")
		var se *SlotError
		if !errors.As(err, &se) || se.Slot != slot {
			t.Errorf("%.80s: %v, want a SlotError for %s", slots, err, slot)
		}
	}
	if _, err := s.PlanRequest(p, in, "film"); err == nil {
		t.Error("a step that isn't there made a request")
	}
}

// Several files, and a blank that may be left empty.
func TestPlanRequestFiles(t *testing.T) {
	s, p := loadPlan(t, "picture-that-moves")
	two := PlanResult{Files: []PlanFile{{URL: "https://api.batiyao.com/r/0", MimeType: "image/png"}, {URL: "https://api.batiyao.com/r/1", MimeType: "image/png"}}}
	in := PlanInput{Slots: json.RawMessage(`{"scene": "a harbour"}`), Results: map[string]PlanResult{"base": two}}
	urls := func(req *StepRequest) []string {
		var got struct {
			Images []struct{ URL string }
		}
		_ = json.Unmarshal(req.Inputs, &got)
		var out []string
		for _, i := range got.Images {
			out = append(out, i.URL)
		}
		return out
	}
	req, err := s.PlanRequest(p, in, "scene_2")
	if err != nil || !slices.Equal(urls(req), []string{"https://api.batiyao.com/r/1"}) {
		t.Errorf("without a picture of their own: %v, %v", req, err)
	}
	in.Slots = json.RawMessage(`{"scene": "a harbour", "extra": ` + planPhoto + `}`)
	if req, err = s.PlanRequest(p, in, "scene_2"); err != nil || !slices.Equal(urls(req), []string{"https://api.batiyao.com/r/1", "https://api.batiyao.com/u/1"}) {
		t.Errorf("with one: %v, %v", req, err)
	}
	in.Results["base"] = PlanResult{Files: two.Files[:1]}
	if _, err = s.PlanRequest(p, in, "scene_2"); err == nil || !strings.Contains(err.Error(), "step base gives 1 file,") {
		t.Errorf("a file that isn't there: %v", err)
	}

	// A part of a song goes by its name, in whatever order they come.
	raw, _ := files.ReadFile("v1/samples/plans/invalid/part-not-asked-for.json")
	raw = []byte(strings.Replace(string(raw), `"vocals"`, `"vocals", "drums"`, 1))
	p, problems := s.CheckPlan(raw)
	if problems != nil {
		t.Fatal(problems)
	}
	in = PlanInput{Slots: json.RawMessage(`{"idea": "rain"}`), Results: map[string]PlanResult{"parts": {Files: []PlanFile{
		{URL: "https://api.batiyao.com/r/d", MimeType: "audio/mpeg", Stem: "drums", Seconds: 9},
		{URL: "https://api.batiyao.com/r/v", MimeType: "audio/mpeg", Stem: "vocals", Seconds: 9},
	}}}}
	if req, err = s.PlanRequest(p, in, "clip"); err != nil || !strings.Contains(string(req.Inputs), "/r/d") {
		t.Errorf("the drums: %v, %v", req, err)
	}
}

// A plan comes from anybody: whatever it says, the checker answers, soon
// and without filling the memory.
func TestCheckPlanTakesAnything(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// 600 blanks of 100,000 characters each.
	raw, _ := files.ReadFile("v1/samples/plans/valid/retell-a-recording.json")
	huge := strings.Replace(string(raw), `"chars": 9000`, `"chars": 100000`, 1)
	huge = strings.Replace(huge, `"Tell this story again in at most 130 words, in its own language. Only the story."`, `{"text": "`+strings.Repeat("{written}", 200)+`"}`, 1)
	if _, problems := s.CheckPlan([]byte(huge)); len(problems) != 1 || !strings.Contains(problems[0].Problem, "far longer than any tool takes") {
		t.Errorf("huge: %v", problems)
	}

	// Pieces of good plans put anywhere into good plans.
	var docs []any
	entries, _ := fs.ReadDir(files, "v1/samples/plans/valid")
	for _, e := range entries {
		raw, _ := files.ReadFile("v1/samples/plans/valid/" + e.Name())
		var d any
		_ = json.Unmarshal(raw, &d)
		docs = append(docs, d)
	}
	again := func(v any) any { // a copy of its own
		b, _ := json.Marshal(v)
		var out any
		_ = json.Unmarshal(b, &out)
		return out
	}
	r := rand.New(rand.NewSource(170))
	var pieces []any
	var places func(v any, set func(any), do func(v any, set func(any)))
	places = func(v any, set func(any), do func(any, func(any))) {
		do(v, set)
		switch x := v.(type) {
		case map[string]any:
			for _, k := range sortedKeys(x) {
				places(x[k], func(n any) { x[k] = n }, do)
			}
		case []any:
			for i := range x {
				places(x[i], func(n any) { x[i] = n }, do)
			}
		}
	}
	for _, d := range docs {
		places(d, nil, func(v any, _ func(any)) { pieces = append(pieces, again(v)) })
	}
	good := 0
	for range 5000 {
		d := again(docs[r.Intn(len(docs))])
		for range 1 + r.Intn(4)/3 {
			var spots []func(any)
			places(d, nil, func(_ any, set func(any)) {
				if set != nil {
					spots = append(spots, set)
				}
			})
			spots[r.Intn(len(spots))](again(pieces[r.Intn(len(pieces))]))
		}
		b, _ := json.Marshal(d)
		p, problems := s.CheckPlan(b)
		if (p == nil) != (len(problems) > 0) {
			t.Fatalf("plan %v, problems %v: %s", p, problems, b)
		}
		for _, x := range problems {
			if len(x.Problem) < 8 || len(x.Problem) > 400 || !strings.HasSuffix(x.Problem, ".") {
				t.Errorf("not a sentence: %q", x.Problem)
			}
		}
		if p == nil {
			continue
		}
		good++
		// A plan that passes makes a request for every step.
		slots := map[string]any{}
		for _, k := range p.c.Slots.Required {
			if d := p.c.Slots.Properties[k]; d.Slot.Type != "Choice" {
				slots[k], _, _ = sampler{c: p.c, longest: true}.value(k, d)
			}
		}
		in, _ := json.Marshal(slots)
		for _, st := range p.Steps() {
			var se *SlotError // a slot nobody could fill in, as its pattern is random
			if _, err := s.PlanRequest(p, PlanInput{Slots: in}, st.ID); err != nil && !errors.As(err, &se) {
				t.Errorf("step %s of a plan that passed: %v\n%s", st.ID, err, b)
			}
		}
	}
	if good < 50 {
		t.Errorf("only %d changed plans still passed, too few to say anything", good)
	}
}
