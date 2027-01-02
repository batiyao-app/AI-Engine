package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// Plans (since 1.24, PLATFORM_REQUIREMENTS §170): what a provider publishes
// as an AI Template. A plan has 1 to 3 blanks to fill in and 2 to 8 steps,
// each one request of one kind, whose inputs come from the blanks, from
// earlier steps' results, or are fixed. Batiyao makes the steps one after
// the other, each with a maker the person agreed to, and to that machine a
// step is a request like any other. A plan names kinds and, as advice,
// models; it has no field for a machine or a provider. CheckPlan reads one;
// PlanRequest is the one copy of "plan, what is filled in and the results so
// far make the next step's request".

// MaxStepTokens is the most max_tokens Batiyao asks a text step for.
const MaxStepTokens = 8192

// notSteps are the kinds that can't be a plan's step, and why.
var notSteps = map[string]string{
	TemplateKind:      "a template can't be a step of another",
	"template.render": "a layout can't be drawn in a plan",
	"audio.voice":     "a copied voice needs the person's own word for it, which a plan can't ask for yet",
	"video.recast":    "a person put into a video needs the person's own word for it, which a plan can't ask for yet",
}

// unknownLength are the kinds whose result is as long as it turns out: a
// later step that reads one needs a most, in characters or in seconds.
var unknownLength = map[string]string{
	"text.generate":    "chars",
	"text.transform":   "chars",
	"audio.transcribe": "chars",
	"audio.speech":     "seconds",
}

// PlanProblem is one thing that keeps a plan from being published, as a
// sentence for its author.
type PlanProblem struct {
	Step    string `json:"step,omitempty"` // the step's id; empty: about the plan itself
	Problem string `json:"problem"`
}

func (p PlanProblem) String() string {
	if p.Step == "" {
		return p.Problem
	}
	return "Step " + p.Step + ": " + p.Problem
}

// Plan is a checked plan. It is only read, so it may be kept and shared.
type Plan struct {
	c         *card // its blanks and language, as the functions for looks read them
	steps     []planStep
	results   []string
	lookFirst string
	slots     *jsonschema.Schema // one filled-in blank at a time
}

type planStep struct {
	ID    string            `json:"id"`
	Title map[string]string `json:"title"`
	Kind  string            `json:"kind"`
	Most  struct {
		Chars   int     `json:"chars"`
		Seconds float64 `json:"seconds"`
	} `json:"most"`
	Suggests []string                   `json:"suggests"`
	Inputs   map[string]json.RawMessage `json:"inputs"`
}

// PlanStep is one step of a plan.
type PlanStep struct {
	ID, Kind    string
	Title       map[string]string
	Suggests    []string
	MostChars   int // the longest text a later step is chosen for; 0 when none is stated
	MostSeconds float64
	Slots       []string            // the blanks it reads, sorted
	Steps       []string            // the earlier steps it reads, in the plan's order
	From        map[string]PlanFrom // by input; one that is fixed isn't in it
}

// PlanFrom is where one input of a step comes from.
type PlanFrom struct {
	Slots []string `json:"slots,omitempty"`
	Steps []string `json:"steps,omitempty"`
}

// Steps lists the plan's steps, in the order they are made.
func (p *Plan) Steps() []PlanStep {
	out := make([]PlanStep, len(p.steps))
	for i, st := range p.steps {
		o := PlanStep{ID: st.ID, Kind: st.Kind, Title: map[string]string{}, Suggests: slices.Clone(st.Suggests), MostChars: st.Most.Chars, MostSeconds: st.Most.Seconds, From: map[string]PlanFrom{}}
		for l, t := range st.Title {
			o.Title[l] = t
		}
		for name := range st.Inputs {
			if f := p.from(st, name); len(f.Slots)+len(f.Steps) > 0 {
				o.From[name] = f
				o.Slots, o.Steps = append(o.Slots, f.Slots...), append(o.Steps, f.Steps...)
			}
		}
		o.Slots, o.Steps = p.inOrder(o.Slots, false), p.inOrder(o.Steps, true)
		out[i] = o
	}
	return out
}

// Results lists the steps whose results are the point of the plan.
func (p *Plan) Results() []string { return slices.Clone(p.results) }

// LookFirst is the step whose result the person may look at before the
// steps after it are made, or "".
func (p *Plan) LookFirst() string { return p.lookFirst }

// Later lists the steps that hang on a step, directly or through another,
// in the plan's order: those that are old once it is made again.
func (p *Plan) Later(step string) []string {
	hangs := map[string]bool{step: true}
	var out []string
	for _, st := range p.Steps() {
		if st.ID != step && slices.ContainsFunc(st.Steps, func(s string) bool { return hangs[s] }) {
			hangs[st.ID] = true
			out = append(out, st.ID)
		}
	}
	return out
}

func (p *Plan) step(id string) (planStep, int) {
	for i, st := range p.steps {
		if st.ID == id {
			return st, i
		}
	}
	return planStep{}, -1
}

// inOrder is a list of blanks (sorted) or steps (in the plan's order)
// without repeats.
func (p *Plan) inOrder(ids []string, steps bool) []string {
	var out []string
	if steps {
		for _, st := range p.steps {
			if slices.Contains(ids, st.ID) {
				out = append(out, st.ID)
			}
		}
		return out
	}
	for _, k := range sortedSlotKeys(p.c) {
		if slices.Contains(ids, k) {
			out = append(out, k)
		}
	}
	return out
}

func (p *Plan) from(st planStep, input string) PlanFrom {
	var slots, steps []string
	for _, r := range planRefs(st.Inputs[input]) {
		switch _, isSlot := p.c.Slots.Properties[r.name]; {
		case r.step || !isSlot:
			steps = append(steps, r.name)
		default:
			slots = append(slots, r.name)
		}
	}
	return PlanFrom{Slots: p.inOrder(slots, false), Steps: p.inOrder(steps, true)}
}

// planRef is one thing a step's input reads.
type planRef struct {
	name  string
	step  bool // {"step": name}
	blank bool // {name} in words: a blank to fill in, or an earlier step's text
	file  *int
	stem  string
}

// planRefs lists what an input reads: nothing when it is fixed.
func planRefs(v json.RawMessage) []planRef {
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		var out []planRef
		for _, e := range list {
			out = append(out, planRefs(e)...)
		}
		return out
	}
	var ref struct {
		Slot string `json:"slot"`
		Step string `json:"step"`
		File *int   `json:"file"`
		Stem string `json:"stem"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(v, &ref)
	switch {
	case ref.Slot != "":
		return []planRef{{name: ref.Slot}}
	case ref.Step != "":
		return []planRef{{name: ref.Step, step: true, file: ref.File, stem: ref.Stem}}
	}
	var out []planRef
	for _, k := range keysIn(ref.Text) {
		out = append(out, planRef{name: k, blank: true})
	}
	return out
}

// PlanInput is what a step's request is made from.
type PlanInput struct {
	// Slots is what the person filled in, as for LookRequest: a JSON object,
	// files as Batiyao links, a Choice as its choice's id.
	Slots json.RawMessage
	// Seconds is how long each filled-in sound or video is, by blank, as far
	// as that is known.
	Seconds map[string]float64
	// Results are the steps made so far, by id: for each the one in use.
	Results map[string]PlanResult
}

// PlanResult is what a step made: a text, or files.
type PlanResult struct {
	Text  string
	Files []PlanFile
}

// PlanFile is one file of a step's result, as a Batiyao link.
type PlanFile struct {
	URL, MimeType, Name string
	Stem                string  // the part of a song (audio.separate)
	Seconds             float64 // how long a sound or a video is; 0 when that isn't known
}

// StepRequest is one step's request.
type StepRequest struct {
	Kind   string
	Inputs json.RawMessage // valid for the kind: what Fits, TextLengths, Expected and TooLong read
	// Lengths are the seconds of each sound and video in it, by input, as far
	// as they are known.
	Lengths map[string]float64
	// Assumed are the earlier steps it reads that aren't made yet. Then the
	// request is only for choosing and pricing makers and is never sent: a
	// text counts at most.chars, a sound at most.seconds, and files are
	// placeholders.
	Assumed []string
}

// PlanTooLong says that an earlier step's text is longer than any tool of
// the next step's kind may take. Nothing is ever cut.
type PlanTooLong struct {
	Input   string `json:"input"`
	From    string `json:"from"` // the step the text came from
	Length  int    `json:"length"`
	Longest int    `json:"longest"`
	Unit    string `json:"unit"` // chars
}

func (e *PlanTooLong) Error() string {
	return fmt.Sprintf("%q has %d characters with the text of step %s; at most %d", e.Input, e.Length, e.From, e.Longest)
}

// PlanRequest is a step's request, made from what the person filled in and
// the results so far. It works before the earlier steps are made too, for
// choosing and pricing makers (StepRequest.Assumed). A blank that doesn't
// fit is a *SlotError naming it, a text that is too long a *PlanTooLong.
func (s *Spec) PlanRequest(p *Plan, in PlanInput, step string) (*StepRequest, error) {
	st, i := p.step(step)
	if i < 0 {
		return nil, fmt.Errorf("the plan has no step %s", step)
	}
	given, err := givenSlots(p.c, p.slots, in.Slots, "plan")
	if err != nil {
		return nil, err
	}
	return s.planFiller(p, filler{c: p.c, given: given}, in).request(st)
}

// planFiller makes the requests of a plan's steps.
type planFiller struct {
	s       *Spec
	p       *Plan
	src     source
	seconds map[string]float64
	results map[string]PlanResult // as made
	guessed map[string]PlanResult // as they will be at their longest
	lengths map[string]float64    // of made ones whose length isn't known, by step
}

func (s *Spec) planFiller(p *Plan, src source, in PlanInput) *planFiller {
	return &planFiller{s: s, p: p, src: src, seconds: in.Seconds, results: in.Results, guessed: map[string]PlanResult{}, lengths: map[string]float64{}}
}

// result is an earlier step's result, as made or, before that, as long as
// it may be.
func (f *planFiller) result(id string) (r PlanResult, made bool, err error) {
	if r, ok := f.results[id]; ok {
		return r, true, nil
	}
	if r, ok := f.guessed[id]; ok {
		return r, false, nil
	}
	st, _ := f.p.step(id)
	req, err := f.request(st)
	if err != nil {
		return r, false, err
	}
	if r, err = f.s.guess(st, req); err == nil {
		f.guessed[id] = r
	}
	return r, false, err
}

// longest is how long a file of an earlier step may be, for one that was
// made but whose length isn't known; 0 when that can't be said either.
func (f *planFiller) longest(r planRef) float64 {
	n, ok := f.lengths[r.name]
	if !ok {
		st, _ := f.p.step(r.name)
		if req, err := f.request(st); err == nil {
			n = f.s.resultSeconds(st, req)
		}
		f.lengths[r.name] = n
	}
	return n
}

func (f *planFiller) request(st planStep) (*StepRequest, error) {
	req := &StepRequest{Kind: st.Kind, Lengths: map[string]float64{}}
	inputs := map[string]any{}
	for _, name := range sortedKeys(st.Inputs) {
		v, err := f.value(st.Inputs[name])
		if err != nil {
			return nil, err
		}
		if v.ok {
			inputs[name] = v.value
			if v.seconds > 0 && slices.Contains(f.s.LengthInputs(st.Kind), name) {
				req.Lengths[name] = v.seconds
			}
		}
	}
	props, err := inputProps(f.s.kinds[st.Kind].Schema)
	if err != nil {
		return nil, err
	}
	if _, takes := props["max_tokens"]; takes && st.Most.Chars > 0 {
		// A token for each character: enough for any script.
		inputs["max_tokens"] = min(st.Most.Chars, MaxStepTokens)
	}
	for _, name := range sortedKeys(inputs) {
		if err := f.tooLong(st, name, inputs[name], props[name]); err != nil {
			return nil, err
		}
	}
	for _, id := range f.p.inOrder(stepsRead(f.p, st), true) {
		if _, made := f.results[id]; !made {
			req.Assumed = append(req.Assumed, id)
		}
	}
	raw, err := json.Marshal(map[string]any{"kind": st.Kind, "spec": Version, "inputs": inputs})
	if err != nil {
		return nil, err
	}
	if err := f.s.CheckRequest(raw); err != nil {
		return nil, fmt.Errorf("step %s: %w", st.ID, err)
	}
	req.Inputs, err = json.Marshal(inputs)
	return req, err
}

func stepsRead(p *Plan, st planStep) []string {
	var out []string
	for name := range st.Inputs {
		out = append(out, p.from(st, name).Steps...)
	}
	return out
}

// tooLong says so when an input has more characters than any tool may take
// because of an earlier step's text. (What the person filled in fits: the
// plan was checked with every blank at its longest.)
func (f *planFiller) tooLong(st planStep, name string, v any, prop map[string]any) error {
	text, ok := v.(string)
	if !ok {
		return nil
	}
	longest, _ := prop["maxLength"].(float64)
	if n, ok := prop[Longest].(float64); ok {
		longest = n
	}
	n := utf8.RuneCountInString(text)
	if longest == 0 || n <= int(longest) {
		return nil
	}
	from, most := "", -1
	for _, id := range f.p.from(st, name).Steps {
		if r, _, err := f.result(id); err == nil && utf8.RuneCountInString(r.Text) > most {
			from, most = id, utf8.RuneCountInString(r.Text)
		}
	}
	if from == "" {
		return nil // CheckRequest says it
	}
	return &PlanTooLong{Input: name, From: from, Length: n, Longest: int(longest), Unit: "chars"}
}

type planValue struct {
	value   any
	seconds float64 // of one sound or video, when known
	ok      bool    // false: an optional blank that was left empty
}

func (f *planFiller) value(v json.RawMessage) (planValue, error) {
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		out := []any{}
		for _, e := range list {
			one, err := f.value(e)
			if err != nil {
				return one, err
			}
			if items, ok := one.value.([]any); ok {
				out = append(out, items...)
			} else if one.ok {
				out = append(out, one.value)
			}
		}
		return planValue{value: out, ok: len(out) > 0}, nil
	}
	if text := textOf(v); text != "" {
		words, err := f.fill(text)
		return planValue{value: words, ok: true}, err
	}
	refs := planRefs(v)
	if len(refs) == 0 {
		var fixed any
		err := json.Unmarshal(v, &fixed)
		return planValue{value: fixed, ok: true}, err
	}
	r := refs[0]
	if r.step {
		got, made, err := f.result(r.name)
		if err != nil {
			return planValue{}, err
		}
		if _, text := f.makes(r.name); text {
			return planValue{value: got.Text, ok: true}, nil
		}
		file, err := f.pick(r, got)
		if err != nil {
			return planValue{}, err
		}
		one := map[string]any{"url": file.URL, "mime_type": file.MimeType}
		if file.Name != "" {
			one["name"] = file.Name
		}
		if made && file.Seconds == 0 {
			file.Seconds = f.longest(r)
		}
		return planValue{value: one, seconds: file.Seconds, ok: true}, nil
	}
	val, ok, err := f.src.value(r.name, f.p.c.Slots.Properties[r.name])
	return planValue{value: val, seconds: f.seconds[r.name], ok: ok}, err
}

// maxFilled is the most bytes of words the blanks of one input may bring:
// far more than any tool takes, so that no plan can fill the memory.
const maxFilled = 4 << 20

// fill puts the person's words and earlier steps' texts into the blanks, in
// one pass: braces in either stay as they are.
func (f *planFiller) fill(text string) (string, error) {
	var ferr error
	filled := 0
	out := placeholder.ReplaceAllStringFunc(text, func(m string) string {
		key := m[1 : len(m)-1]
		var w string
		var err error
		if d, ok := f.p.c.Slots.Properties[key]; ok {
			w, err = f.src.words(key, d)
		} else {
			var r PlanResult
			r, _, err = f.result(key)
			w = r.Text
		}
		if filled += len(w); err == nil && filled > maxFilled {
			err = errors.New("the words with their blanks filled in are far longer than any tool takes")
		}
		if err != nil && ferr == nil {
			ferr = err
		}
		if ferr != nil {
			return ""
		}
		return w
	})
	return out, ferr
}

// makes is the sort of thing a step makes, and whether it is a text.
func (f *planFiller) makes(id string) (sort string, text bool) {
	st, _ := f.p.step(id)
	sort = f.s.makes(st.Kind)
	return sort, sort == "text"
}

// pick is the file of a result that a step reads.
func (f *planFiller) pick(r planRef, got PlanResult) (PlanFile, error) {
	n := 0
	switch {
	case r.stem != "":
		n = slices.IndexFunc(got.Files, func(x PlanFile) bool { return x.Stem == r.stem })
		if n < 0 {
			return PlanFile{}, fmt.Errorf("step %s gives no %s", r.name, r.stem)
		}
	case len(got.Files) > 1 && slices.ContainsFunc(got.Files, func(x PlanFile) bool { return x.Stem != "" }):
		return PlanFile{}, fmt.Errorf(`step %s gives %d parts, in an order of the machine's own, so say which: {"step": "%s", "stem": "%s"}`, r.name, len(got.Files), r.name, got.Files[0].Stem)
	case r.file != nil:
		n = *r.file
	}
	if n >= len(got.Files) {
		return PlanFile{}, fmt.Errorf("step %s gives %s, and file counts from 0, so there is no file %d", r.name, count(len(got.Files), "file"), n)
	}
	return got.Files[n], nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// makes is the sort of thing a kind makes: text, picture, sound or video.
func (s *Spec) makes(kind string) string {
	d, err := s.MCPKind(kind)
	if err != nil {
		return ""
	}
	if d.Output.Text || len(d.Output.MimeTypes) == 0 {
		return "text"
	}
	return sortOfType(d.Output.MimeTypes[0])
}

func sortOfType(mime string) string {
	switch kind, _, _ := strings.Cut(mime, "/"); kind {
	case "image":
		return "picture"
	case "audio":
		return "sound"
	case "video":
		return "video"
	}
	return ""
}

// guess is a step's result before it is made: its text or sound as long as
// most says, any other sound or video as long as its request makes it, and
// as many files as it asks for.
func (s *Spec) guess(st planStep, req *StepRequest) (PlanResult, error) {
	d, err := s.MCPKind(st.Kind)
	if err != nil {
		return PlanResult{}, err
	}
	if s.makes(st.Kind) == "text" {
		// A digit counts as a token of its own (EstimateTokens), as a letter
		// does in many scripts.
		return PlanResult{Text: strings.Repeat("0", max(st.Most.Chars, 1))}, nil
	}
	file := sampleFile(d.Output.MimeTypes[0])
	one := PlanFile{URL: file["url"].(string), MimeType: file["mime_type"].(string), Seconds: s.resultSeconds(st, req)}
	var in struct {
		Count *int     `json:"count"`
		Stems []string `json:"stems"`
	}
	_ = json.Unmarshal(req.Inputs, &in)
	var out PlanResult
	switch {
	case len(in.Stems) > 0:
		for _, stem := range in.Stems {
			part := one
			part.Stem = stem
			out.Files = append(out.Files, part)
		}
	case in.Count != nil:
		for range *in.Count {
			out.Files = append(out.Files, one)
		}
	default:
		out.Files = []PlanFile{one}
	}
	return out, nil
}

// resultSeconds is how long a step's sound or video will be at most; 0 when
// that isn't known, or for a picture.
func (s *Spec) resultSeconds(st planStep, req *StepRequest) float64 {
	var got map[string]json.RawMessage
	_ = json.Unmarshal(req.Inputs, &got)
	var asked float64
	_ = json.Unmarshal(got["duration_s"], &asked)
	length := func(name string) (float64, error) {
		return s.Used(st.Kind, name, req.Lengths[name], req.Inputs), nil
	}
	of := func(name string) float64 { n, _ := length(name); return n }
	switch st.Kind {
	case "audio.speech":
		return st.Most.Seconds
	case "music.generate", "video.generate", "video.animate":
		return asked
	case "music.extend":
		if of("track") == 0 {
			return 0
		}
		return of("track") + asked
	case "music.restyle", "music.repaint", "music.layer", "music.accompany":
		return of("track")
	case "audio.separate":
		return of("audio")
	case "video.restyle", "video.motion":
		return of("video")
	case "video.speak":
		said, _ := resultLength(st.Kind, got, length)
		if asked > 0 && (said == 0 || asked < said) {
			return asked
		}
		return said
	}
	return 0
}

// CheckPlan reads a plan as its author sends it. Everything that is wrong
// with it comes at once, each a sentence; the plan only when nothing is.
func (s *Spec) CheckPlan(raw []byte) (*Plan, []PlanProblem) {
	if problems := s.planShape(raw); len(problems) > 0 {
		return nil, problems
	}
	var doc struct {
		Steps []planStep `json:"steps"`
		Plan  struct {
			Results   []string `json:"results"`
			LookFirst string   `json:"look_first"`
		} `json:"plan"`
		Description map[string]string `json:"description"`
	}
	c := &card{}
	if err := errors.Join(json.Unmarshal(raw, &doc), json.Unmarshal(raw, c)); err != nil {
		return nil, []PlanProblem{{Problem: "It can't be read: " + err.Error() + "."}}
	}
	c.raw = raw
	p := &Plan{c: c, steps: doc.Steps, results: doc.Plan.Results, lookFirst: doc.Plan.LookFirst}
	ck := &planChecker{s: s, p: p, bad: map[string]bool{}}
	ck.slots()
	ck.languages(doc.Description)
	ck.titles()
	ck.names()
	for i := range p.steps {
		ck.step(i)
	}
	ck.ends()
	if !ck.badSlots {
		ck.requests()
	}
	if len(ck.problems) > 0 {
		return nil, ck.problems
	}
	sch, err := s.inputsSchema(c, raw, []string{})
	if err != nil {
		return nil, []PlanProblem{{Problem: "Its slots can't be read: " + err.Error() + "."}}
	}
	p.slots = sch
	return p, nil
}

type planChecker struct {
	s        *Spec
	p        *Plan
	problems []PlanProblem
	bad      map[string]bool // steps with a problem: their request isn't tried
	badSlots bool
	lost     bool // something names a step that isn't there, perhaps misspelt
}

func (ck *planChecker) say(step, format string, args ...any) {
	p := PlanProblem{Step: step, Problem: sentence(fmt.Sprintf(format, args...))}
	if step != "" {
		ck.bad[step] = true
	}
	if !slices.Contains(ck.problems, p) {
		ck.problems = append(ck.problems, p)
	}
}

// sentence gives words a capital letter and a full stop. A name in them
// that begins the sentence (an input, a slot) is quoted, so it stays as
// written.
func sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	s = string(unicode.ToUpper(r)) + s[n:]
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

func (ck *planChecker) slots() {
	c := ck.p.c
	for _, key := range sortedSlotKeys(c) {
		d := c.Slots.Properties[key]
		if err := checkSlot(key, d); err != nil {
			ck.badSlots = true
			ck.say("", "%v", err)
			continue
		}
		for _, ch := range d.Slot.Choices {
			if ch.Cover != nil || ch.Preview != nil {
				ck.say("", "choice %s of slot %s has a cover or preview; a plan's choices are words only", ch.ID, key)
			}
		}
		used := slices.ContainsFunc(ck.p.steps, func(st planStep) bool {
			for name := range st.Inputs {
				if slices.Contains(ck.p.from(st, name).Slots, key) {
					return true
				}
			}
			return false
		})
		if !used {
			ck.say("", "slot %s is asked for, but no step uses it", key)
		}
	}
	for _, r := range c.Slots.Required {
		if _, ok := c.Slots.Properties[r]; !ok {
			ck.badSlots = true
			ck.say("", "the slots require %s, which isn't one of them", r)
		}
	}
}

// languages: everything people read is there in the plan's own language,
// which is shown to those whose own the author left out.
func (ck *planChecker) languages(description map[string]string) {
	c := ck.p.c
	needs := func(step, what string, in map[string]string) {
		if in[c.Language] == "" {
			ck.say(step, "%s isn't there in %s, the plan's own language", what, c.Language)
		}
	}
	needs("", "the title", c.Title)
	needs("", "the description", description)
	for _, key := range sortedSlotKeys(c) {
		d := c.Slots.Properties[key]
		needs("", "the label of slot "+key, d.Slot.Label)
		for _, ch := range d.Slot.Choices {
			needs("", "the label of choice "+ch.ID+" of slot "+key, ch.Label)
		}
	}
	for _, st := range ck.p.steps {
		if st.Title[c.Language] == "" {
			ck.problems = append(ck.problems, PlanProblem{st.ID, sentence("its title isn't there in " + c.Language + ", the plan's own language")})
		}
	}
}

// titles: no model of the plan's own suggestions is named in the title.
// Others are for Batiyao's check of the plan to see.
func (ck *planChecker) titles() {
	for _, lang := range sortedKeys(ck.p.c.Title) {
		title := strings.ToLower(ck.p.c.Title[lang])
		words := strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' })
		squeezed := squeeze(title)
		for _, st := range ck.p.steps {
			for _, m := range st.Suggests {
				whole := squeeze(m)
				if len(whole) >= 4 && strings.Contains(squeezed, whole) || slices.ContainsFunc(modelWords(m), func(w string) bool { return slices.Contains(words, w) }) {
					ck.say("", "the title names the model %s; people choose a template by what it makes", m)
				}
			}
		}
	}
}

// squeeze leaves only the letters and digits, in lower case: "FLUX.2 klein"
// and flux-2-klein are the same name.
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// modelWords are the parts of a model's name that name only it: letters with
// a number (qwen4, wan2.2), never a word such as "talking".
func modelWords(model string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(model), func(r rune) bool { return strings.ContainsRune("-_/: ", r) }) {
		if len(w) >= 4 && strings.ContainsFunc(w, unicode.IsLetter) && strings.ContainsFunc(w, unicode.IsDigit) {
			out = append(out, w)
		}
	}
	return out
}

// names sees whether every step that is named is there. While one isn't, no
// step is called unused: it may be the one that was meant.
func (ck *planChecker) names() {
	for _, id := range ck.p.results {
		_, i := ck.p.step(id)
		ck.lost = ck.lost || i < 0
	}
	for _, st := range ck.p.steps {
		for _, v := range st.Inputs {
			for _, r := range planRefs(v) {
				_, i := ck.p.step(r.name)
				_, slot := ck.p.c.Slots.Properties[r.name]
				ck.lost = ck.lost || i < 0 && (r.step || !slot)
			}
		}
	}
}

// step checks what one step says of itself and reads.
func (ck *planChecker) step(i int) {
	s, p, st := ck.s, ck.p, ck.p.steps[i]
	if _, clash := p.c.Slots.Properties[st.ID]; clash {
		ck.say(st.ID, "it has the same name as a slot")
	}
	if _, first := p.step(st.ID); first < i {
		ck.say(st.ID, "another step has the same name")
		return
	}
	if why, ok := notSteps[st.Kind]; ok {
		ck.say(st.ID, "the kind %s can't be a step: %s", st.Kind, why)
		return
	}
	k, ok := s.kinds[st.Kind]
	if !ok {
		ck.say(st.ID, "there is no kind %s", st.Kind)
		return
	}
	props, err := inputProps(k.Schema)
	if err != nil {
		ck.say(st.ID, "%v", err)
		return
	}
	d, err := s.MCPKind(st.Kind)
	if err != nil {
		ck.say(st.ID, "%v", err)
		return
	}
	var needs struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(d.InputSchema, &needs)
	for _, name := range needs.Required {
		if _, ok := st.Inputs[name]; !ok {
			ck.say(st.ID, "the kind %s needs the input %q", st.Kind, name)
		}
	}
	for _, name := range sortedKeys(st.Inputs) {
		switch {
		case name == "model":
			ck.say(st.ID, `a step can't name its model; "suggests" is where to say which ones you tried`)
		case props[name] == nil:
			ck.say(st.ID, "the kind %s has no input %q", st.Kind, name)
		case name == "max_tokens" && st.Most.Chars > 0:
			ck.say(st.ID, `leave "max_tokens" out: Batiyao works it out from "most"`)
		default:
			ck.input(i, name, inputSort(props[name]), props[name]["type"] == "array")
		}
	}
	ck.most(st)
}

// most: a later step that reads a result of unknown length needs to know
// how long it may be.
func (ck *planChecker) most(st planStep) {
	read := slices.ContainsFunc(ck.p.steps, func(o planStep) bool { return slices.Contains(stepsRead(ck.p, o), st.ID) })
	unit := unknownLength[st.Kind]
	has := ""
	if st.Most.Chars > 0 {
		has = "chars"
	} else if st.Most.Seconds > 0 {
		has = "seconds"
	}
	switch {
	case has == unit && (unit == "" || read), has == "" && !read:
	case unit == "":
		ck.say(st.ID, `leave "most" out: how long a result of %s is follows from its inputs`, st.Kind)
	case !read:
		if !ck.lost {
			ck.say(st.ID, `leave "most" out: no later step reads the result`)
		}
	default:
		example := map[string]string{"chars": "400", "seconds": "30"}[unit]
		if has != "" {
			ck.say(st.ID, `how long a result of %s may be is said in %s, not in %s: "most": {"%s": %s}`, st.Kind, unit, has, unit, example)
			return
		}
		ck.say(st.ID, `a later step reads the result, so say how long it may be: "most": {"%s": %s}`, unit, example)
	}
}

// input checks what one input reads. takes is the sort of thing it is, or
// "" when it may be several; many says that it is a list.
func (ck *planChecker) input(i int, name, takes string, many bool) {
	p, st := ck.p, ck.p.steps[i]
	var fixed string
	if json.Unmarshal(st.Inputs[name], &fixed) == nil {
		for _, key := range keysIn(fixed) {
			if _, slot := p.c.Slots.Properties[key]; slot || slices.ContainsFunc(p.steps, func(o planStep) bool { return o.ID == key }) {
				ck.say(st.ID, `{%s} in %q would be sent as it stands; to fill it in, write {"text": "…"}`, key, name)
			}
		}
		return
	}
	refs := planRefs(st.Inputs[name])
	if len(refs) > 0 && !refs[0].blank {
		r := refs[0]
		written, _ := json.Marshal(map[string]string{map[bool]string{true: "step", false: "slot"}[r.step]: r.name})
		one := bytes.HasPrefix(bytes.TrimSpace(st.Inputs[name]), []byte("{"))
		switch {
		case one && many && !p.c.Slots.Properties[r.name].list():
			ck.say(st.ID, "%q is a list, so write %q: [%s]", name, name, written)
			return
		case !one && !many:
			ck.say(st.ID, "%q takes one thing, not a list, so write %q: %s", name, name, written)
			return
		}
	}
	for _, r := range refs {
		d, isSlot := p.c.Slots.Properties[r.name]
		if isSlot && !r.step {
			switch got := slotSort(d); {
			case !r.blank && d.Slot.Type == "Choice" && (takes == "picture" || takes == "sound" || takes == "video"):
				ck.say(st.ID, "%q takes a %s, but slot %s is a Choice", name, takes, r.name)
			case r.blank || takes == "" || got == "" || got == takes:
			case takes == "setting":
				ck.say(st.ID, "%q is a setting: give it a fixed value, or a slot that is a Choice", name)
			default:
				ck.say(st.ID, "%q takes a %s, but slot %s is a %s", name, takes, r.name, got)
			}
			continue
		}
		from, at := p.step(r.name)
		switch {
		case at < 0 && r.step:
			ck.say(st.ID, "%q reads step %s, and there is none", name, r.name)
			continue
		case at < 0 && r.blank:
			ck.say(st.ID, "there is no slot or earlier step for {%s} in %q", r.name, name)
			continue
		case at < 0:
			ck.say(st.ID, "%q reads slot %s, and there is none", name, r.name)
			continue
		case !r.step && !r.blank:
			ck.say(st.ID, `%s is a step, so %q reads it with {"step": "%s"}`, r.name, name, r.name)
			continue
		case at >= i:
			ck.say(st.ID, "%q reads step %s, but a step reads only the steps before it", name, r.name)
			continue
		}
		makes := ck.s.makes(from.Kind)
		switch {
		case ck.bad[r.name] && makes == "":
		case makes == "text" && (r.file != nil || r.stem != ""):
			ck.say(st.ID, `step %s makes a text, so %q reads it with {"step": "%s"} alone`, r.name, name, r.name)
		case r.blank && makes != "text":
			ck.say(st.ID, "step %s makes a %s, so {%s} can't stand in the words of %q", r.name, makes, r.name, name)
		case r.stem != "" && from.Kind != "audio.separate":
			ck.say(st.ID, `"stem" is for the parts of audio.separate; step %s is %s`, r.name, from.Kind)
		case !r.blank && takes == "setting":
			ck.say(st.ID, "%q is a setting: give it a fixed value, or a slot that is a Choice", name)
		case !r.blank && takes != "" && makes != takes:
			ck.say(st.ID, "%q takes a %s, but step %s makes a %s", name, takes, r.name, makes)
		}
	}
}

// inputSort is the sort of thing an input takes: text, picture, sound or
// video; setting for a number, a choice or a code; "" when it may be several.
func inputSort(prop map[string]any) string {
	if items, ok := prop["items"].(map[string]any); ok {
		return inputSort(items)
	}
	all, _ := prop["allOf"].([]any)
	for _, a := range all {
		m, _ := a.(map[string]any)
		props, _ := m["properties"].(map[string]any)
		mime, _ := props["mime_type"].(map[string]any)
		types, _ := mime["enum"].([]any)
		sorts := map[string]bool{}
		for _, t := range types {
			name, _ := t.(string)
			sorts[sortOfType(name)] = true
		}
		if len(sorts) == 1 {
			for sort := range sorts {
				return sort
			}
		}
	}
	switch prop["type"] {
	case "string":
		if prop["enum"] == nil && prop["pattern"] == nil {
			return "text"
		}
		return "setting"
	case "number", "integer", "boolean":
		return "setting"
	}
	if prop["enum"] != nil {
		return "setting"
	}
	return ""
}

// slotSort is the sort of thing a blank is filled in with; "" for a Choice,
// whose values may be anything.
func slotSort(d slotDef) string {
	switch d.Slot.Type {
	case "Prompt":
		return "text"
	case "ImageRef":
		return "picture"
	case "AudioRef":
		return "sound"
	case "VideoRef":
		return "video"
	}
	return ""
}

// ends: the results and the step to look at first are steps, and no step is
// made for nothing.
func (ck *planChecker) ends() {
	p := ck.p
	for _, id := range p.results {
		if _, i := p.step(id); i < 0 {
			ck.say("", "the results name step %s, and there is none", id)
		}
	}
	if p.lookFirst != "" {
		switch _, i := p.step(p.lookFirst); {
		case i < 0:
			ck.say("", `"look_first" names step %s, and there is none`, p.lookFirst)
		case i == len(p.steps)-1:
			ck.say("", `"look_first" names the last step, after which there is nothing left to decide`)
		}
	}
	for _, st := range p.steps {
		read := slices.ContainsFunc(p.steps, func(o planStep) bool { return slices.Contains(stepsRead(p, o), st.ID) })
		if !read && !ck.lost && !slices.Contains(p.results, st.ID) {
			ck.say(st.ID, "it would be paid for nothing: no later step reads it, and it isn't one of the results")
		}
	}
}

// emptied is a sampler with every blank that may be left empty left so.
type emptied struct{ sampler }

func (e emptied) leaves(key string, d slotDef) bool {
	return !slices.Contains(e.c.Slots.Required, key) && d.Slot.Type != "Choice" && !d.hasWordsDefault()
}

func (e emptied) value(key string, d slotDef) (any, bool, error) {
	if e.leaves(key, d) {
		return nil, false, nil
	}
	return e.sampler.value(key, d)
}

// requests tries the request of every step that has no problem yet: with
// the blanks filled in, with those left empty that may be, with each choice,
// and with every blank and text at its longest.
func (ck *planChecker) requests() {
	c := ck.p.c
	type try struct {
		when string
		src  source
	}
	tries := []try{{"", sampler{c: c}}}
	var empty []string
	for _, key := range sortedSlotKeys(c) {
		if (emptied{sampler{c: c}}).leaves(key, c.Slots.Properties[key]) {
			empty = append(empty, key)
		}
	}
	if len(empty) > 0 {
		tries = append(tries, try{"with " + strings.Join(empty, " and ") + " left empty: ", emptied{sampler{c: c}}})
	}
	for _, key := range sortedSlotKeys(c) {
		d := c.Slots.Properties[key]
		for i, ch := range d.Slot.Choices {
			tries = append(tries, try{"with choice " + ch.ID + " of slot " + key + ": ", sampler{c: c, pick: map[string]int{key: i}}})
		}
	}
	tries = append(tries, try{"with every blank at its longest: ", sampler{c: c, longest: true}})
	for _, t := range tries {
		f := ck.s.planFiller(ck.p, t.src, PlanInput{})
		// A step that hangs on one with a problem isn't tried: its own
		// would only be the other's again.
		stuck := map[string]bool{}
		for _, st := range ck.p.steps {
			if ck.bad[st.ID] || slices.ContainsFunc(stepsRead(ck.p, st), func(id string) bool { return stuck[id] }) {
				stuck[st.ID] = true
				continue
			}
			req, err := f.request(st)
			if err == nil {
				if err = knownVoice(req); err == nil {
					if _, err = ck.s.guess(st, req); err == nil {
						continue
					}
				}
			}
			stuck[st.ID] = true
			for _, words := range requestWords(err) {
				ck.say(st.ID, "%s%s", t.when, words)
			}
		}
	}
}

// knownVoice: a voice is one of Batiyao's list. A request for another is
// valid, as the list grows, but no machine could make it.
func knownVoice(req *StepRequest) error {
	var in struct {
		Voice string `json:"voice"`
	}
	if req.Kind != "audio.speech" || json.Unmarshal(req.Inputs, &in) != nil {
		return nil
	}
	raw, err := files.ReadFile("v1/voices.json")
	if err != nil {
		return err
	}
	var list struct {
		Voices []struct {
			ID string `json:"id"`
		} `json:"voices"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	var ids []string
	for _, v := range list.Voices {
		if v.ID == in.Voice {
			return nil
		}
		ids = append(ids, v.ID)
	}
	return fmt.Errorf("there is no voice %s; the voices are %s", clipWord(in.Voice), strings.Join(ids, ", "))
}

// PlanAdvice is what narrows who can make a checked plan's steps, without
// being wrong: optional inputs, which only some tools take, and more
// characters than every tool takes. It is in the same form as problems.
func (s *Spec) PlanAdvice(p *Plan) []PlanProblem {
	f := s.planFiller(p, sampler{c: p.c, longest: true}, PlanInput{})
	var out []PlanProblem
	for _, st := range p.steps {
		req, err := f.request(st)
		if err != nil {
			continue
		}
		for _, name := range s.Needs(st.Kind, req.Inputs) {
			out = append(out, PlanProblem{st.ID, fmt.Sprintf("Only some tools take %q, so fewer can make it.", name)})
		}
		usual, got := s.UsualTexts(st.Kind), s.TextLengths(st.Kind, req.Inputs)
		for _, name := range sortedKeys(got) {
			if got[name] > usual[name] {
				out = append(out, PlanProblem{st.ID, fmt.Sprintf("%q may get %d characters. Every tool takes %d; only those that say they take more can make it.", name, got[name], usual[name])})
			}
		}
	}
	return out
}

// requestWords is a request's error in words an author can act on.
func requestWords(err error) []string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []string{err.Error()}
	}
	var out []string
	for _, l := range leaves(ve) {
		at := l.at
		if len(at) > 0 && at[0] == "inputs" {
			at = at[1:]
		}
		name := ""
		if len(at) > 0 {
			name = fmt.Sprintf("%q: ", at[0])
		}
		out = append(out, name+strings.Join(l.words, "; "))
	}
	return out
}

// planShape checks a plan against its schema, in sentences.
func (s *Spec) planShape(raw []byte) []PlanProblem {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return []PlanProblem{{Problem: "It isn't JSON: " + err.Error() + "."}}
	}
	err = s.plan.Validate(doc)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []PlanProblem{{Problem: sentence(err.Error())}}
	}
	var out []PlanProblem
	for _, l := range leaves(ve) {
		step, where := planPlace(doc, l.at)
		for _, words := range l.words {
			if where != "" {
				words = where + ": " + words
			}
			if p := (PlanProblem{step, sentence(words)}); !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// planPlace turns a place in a plan into the step it is in and the rest of
// the way, in words.
func planPlace(doc any, at []string) (step, where string) {
	if len(at) >= 2 && at[0] == "steps" {
		step = "number " + at[1]
		top, _ := doc.(map[string]any)
		steps, _ := top["steps"].([]any)
		for i, one := range steps {
			if fmt.Sprint(i) != at[1] {
				continue
			}
			step = fmt.Sprintf("number %d", i+1)
			if m, ok := one.(map[string]any); ok {
				if id, ok := m["id"].(string); ok && id != "" {
					step = id
				}
			}
		}
		at = at[2:]
	}
	if len(at) >= 3 && at[0] == "slots" && at[1] == "properties" {
		at = append([]string{"slot " + at[2]}, at[3:]...)
	}
	var words []string
	for _, w := range at {
		if w != "properties" && w != "x-batiyao-slot" {
			words = append(words, w)
		}
	}
	return step, strings.Join(words, ", ")
}

// shapeError is what is wrong at one place.
type shapeError struct {
	at    []string
	words []string
}

// leaves are the errors at the ends of a validation error's tree: what is
// really wrong.
func leaves(e *jsonschema.ValidationError) []shapeError {
	if len(e.Causes) == 0 {
		return []shapeError{{e.InstanceLocation, shapeWords(e)}}
	}
	if _, any := e.ErrorKind.(*kind.AnyOf); any {
		var names []string
		for _, c := range e.Causes {
			if k, ok := c.ErrorKind.(*kind.Required); ok {
				names = append(names, fmt.Sprintf("%q", strings.Join(k.Missing, " and ")))
			}
		}
		if len(names) == len(e.Causes) { // one of them is enough
			return []shapeError{{e.InstanceLocation, []string{strings.Join(names, " or ") + " is missing"}}}
		}
	}
	var out []shapeError
	for _, c := range e.Causes {
		out = append(out, leaves(c)...)
	}
	return out
}

// writtenByBatiyao are a published plan's keys that its author doesn't send.
var writtenByBatiyao = []string{"id", "version", "author", "audience", "example", "cover"}

// shapeWords says what is wrong at one place, without saying where.
func shapeWords(e *jsonschema.ValidationError) []string {
	switch k := e.ErrorKind.(type) {
	case *kind.Required:
		var out []string
		for _, m := range k.Missing {
			out = append(out, fmt.Sprintf("%q is missing", m))
		}
		return out
	case *kind.AdditionalProperties:
		var out []string
		names := slices.Sorted(slices.Values(k.Properties))
		for _, name := range names {
			switch {
			case len(e.InstanceLocation) == 0 && name == "cover":
				out = append(out, `leave "cover" out: the cover is added on the author's page`)
			case len(e.InstanceLocation) == 0 && slices.Contains(writtenByBatiyao, name):
				out = append(out, fmt.Sprintf("leave %q out: Batiyao writes it", name))
			case name == "model":
				out = append(out, `a step can't name its model; "suggests" is where to say which ones you tried`)
			default:
				out = append(out, fmt.Sprintf("a plan has no %q here", name))
			}
		}
		return out
	case *kind.MaxLength:
		return []string{fmt.Sprintf("it has %d characters; at most %d", k.Got, k.Want)}
	case *kind.MinLength:
		return []string{"it is empty"}
	case *kind.MaxItems:
		return []string{fmt.Sprintf("there are %d; at most %d", k.Got, k.Want)}
	case *kind.MinItems:
		return []string{fmt.Sprintf("there are %d; at least %d", k.Got, k.Want)}
	case *kind.MaxProperties:
		return []string{fmt.Sprintf("there are %d; at most %d", k.Got, k.Want)}
	case *kind.MinProperties:
		return []string{fmt.Sprintf("there are %d; at least %d", k.Got, k.Want)}
	case *kind.Not:
		return []string{`say "file" or "stem", not both`}
	case *kind.UniqueItems:
		return []string{"the same one is there twice"}
	case *kind.Pattern:
		if n := len(e.InstanceLocation); n > 0 && e.InstanceLocation[n-1] == "language" {
			return []string{fmt.Sprintf("%q isn't a language's code, such as en, hi or pt-BR", clipWord(k.Got))}
		}
		return []string{fmt.Sprintf("%q isn't written the way this has to be", clipWord(k.Got))}
	case *kind.DependentRequired:
		return []string{fmt.Sprintf("%q also needs %q", k.Prop, strings.Join(k.Missing, " and "))}
	case *kind.Type:
		names := map[string]string{"object": "an object", "array": "a list", "string": "words", "number": "a number", "integer": "a whole number", "boolean": "true or false", "null": "null"}
		want := make([]string, len(k.Want))
		for i, w := range k.Want {
			want[i] = names[w]
		}
		return []string{fmt.Sprintf("this is %s; it has to be %s", names[k.Got], strings.Join(want, " or "))}
	}
	words := e.ErrorKind.LocalizedString(message.NewPrinter(language.English))
	if r := []rune(words); len(r) > 300 {
		words = string(r[:300]) + "…"
	}
	return []string{words}
}
