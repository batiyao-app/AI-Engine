// Package spec is Batiyao AI Engine Tool Spec v1: the tool kinds every
// instance speaks, with the same inputs and outputs on every host. The JSON
// schemas under v1/ are the spec; this package loads them and checks
// requests, results and offers against them.
package spec

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Version is the newest Tool Spec version this package reads. 1.1 added an
// optional "model" to every kind; 1.2 added video.speak and video.motion;
// 1.3 added music.repaint, music.layer, music.accompany and music details;
// 1.4 added optional inputs (x-batiyao-optional), first video.animate's
// end_image; 1.5 added per-tool limits on optional lists (maxItems), first
// video.generate's reference_images; 1.6 prices every kind per request
// (price_unit "request"), as Batiyao always charged; 1.7 adds templates:
// the card (template.json), the layout (layout.json, batiyao-layout/1),
// shared fonts (font.json) and the supplier's template kind; 1.8 lets a
// tool narrow duration_s and aspect_ratio to the values it can do
// (x-batiyao-narrowable, Choices); 1.9 lets a supplier's template card
// say where its tool draws the person (overlay); 1.10 names a supplier's
// cover and preview as files its tool serves, which Batiyao fetches
// through the engine (CardFiles, the file frame); 1.11 does the same for
// its example and the example's poster; 1.12 lets a supplier's card carry
// a layout and its package, so the phone makes the template itself
// (CheckTemplatePackage); 1.13 adds template.render, which renders any
// layout for "Make it for me" (RenderCases); 1.14 lets a layout's text
// layer say people using the template may change its colour (recolor);
// 1.15 adds looks (a card's sentence, chips, tiles and made_from, Choice
// slots, a step's words with blanks: LookRequest) and other names for
// optional inputs (x-batiyao-other-names: ListingNotes); 1.16 lets a
// video.animate tool narrow frame to first (a narrowable input with a
// default keeps it: a request that leaves the input out means it); 1.17
// adds video.recast, a person in a video replaced by the person in a
// picture, with an optional who; 1.18 lets a tool state how many
// characters it takes (maxLength) in a text input a kind marks
// x-batiyao-longest: TextLimits; 1.19 lets a tool say in its _meta how
// long it usually takes and the longest sound or video it takes
// (batiyao/time, batiyao/longest_s): ToolTime, Expected, ToolLongest;
// 1.20 lets a tool say it knows any language (["*"] in its _meta
// batiyao/languages) and says what that list is about: Languages; 1.21
// lets audio.voice take a voice from a recording the person made or
// attached, with an optional sample_text, the words spoken in it; 1.22
// lets music.accompany take a second sound for the band to use, reference,
// with what it is for, reference_use: two optional inputs that always come
// together (dependentRequired: Partners); 1.23 lets a text tool say how
// many tokens its model reads at once (batiyao/context: ToolContext) and
// take a prompt of up to 400,000 characters; 1.24 adds plans (plan.json),
// the AI Templates with several steps: CheckPlan, PlanRequest. Nothing
// changes for a tool.
const Version = "1.24"

// Optional marks an input a tool may leave out of its inputSchema. A tool
// that lists it takes it; Batiyao sends it only to tools that list it.
const Optional = "x-batiyao-optional"

// OtherNames (since 1.15), next to an optional input, lists names a tool
// often gives the same thing (end_image: last_image, last_frame...).
// Batiyao never treats one as the input; it only tells the provider
// (ListingNotes).
const OtherNames = "x-batiyao-other-names"

//go:embed v1
var files embed.FS

// Base is where the v1 schemas live by id.
const Base = "https://batiyao.com/spec/ai-engine/v1/"

// Kind is one tool kind as the index lists it.
type Kind struct {
	Kind      string `json:"kind"`
	Family    string `json:"family"`
	Reference bool   `json:"reference"`
	PriceUnit string `json:"price_unit"`
	Schema    string `json:"schema"`
}

// Spec is the loaded, compiled v1 spec.
type Spec struct {
	Version  string
	kinds    map[string]Kind
	optional map[string][]string             // kind: its optional inputs, sorted
	others   map[string]map[string][]string  // kind: an optional input's other names
	partners map[string]map[string][]string  // kind: the optional inputs another is never sent without
	lists    map[string]map[string]list      // kind: its list inputs and bounds
	texts    map[string]map[string]text      // kind: its text inputs whose length a tool states
	times    map[string]map[string]timeInput // kind: the inputs a tool's time may name
	choices  map[string]map[string][]any     // kind: its narrowable inputs and their values
	defaults map[string]map[string]any       // kind: the default of each narrowable input that has one
	request  map[string]*jsonschema.Schema
	result   *jsonschema.Schema
	offer    *jsonschema.Schema
	errSch   *jsonschema.Schema
	template *jsonschema.Schema
	plan     *jsonschema.Schema
	layout   *jsonschema.Schema
	font     *jsonschema.Schema
}

// Load compiles every schema in v1.
func Load() (*Spec, error) {
	c := jsonschema.NewCompiler()
	err := fs.WalkDir(files, "v1", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") || strings.HasPrefix(path, "v1/samples/") {
			return err
		}
		raw, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(path, "v1/kinds/") {
			if raw, err = longestTexts(raw); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return c.AddResource(Base+strings.TrimPrefix(path, "v1/"), doc)
	})
	if err != nil {
		return nil, err
	}
	var index struct {
		Spec  string `json:"spec"`
		Kinds []Kind `json:"kinds"`
	}
	raw, err := files.ReadFile("v1/index.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, err
	}
	s := &Spec{Version: index.Spec, kinds: map[string]Kind{}, optional: map[string][]string{}, others: map[string]map[string][]string{}, partners: map[string]map[string][]string{}, lists: map[string]map[string]list{}, texts: map[string]map[string]text{}, times: map[string]map[string]timeInput{}, choices: map[string]map[string][]any{}, defaults: map[string]map[string]any{}, request: map[string]*jsonschema.Schema{}}
	for _, k := range index.Kinds {
		sch, err := c.Compile(Base + k.Schema)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		s.kinds[k.Kind], s.request[k.Kind] = k, sch
		if s.optional[k.Kind], s.others[k.Kind], err = optionalInputs(k.Schema); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		if s.partners[k.Kind], err = partnerInputs(k.Schema, s.optional[k.Kind]); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		if s.lists[k.Kind], err = listInputs(k.Schema); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		if s.texts[k.Kind], err = textInputs(k.Schema); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		if s.times[k.Kind], err = timeInputs(k.Schema, s.texts[k.Kind]); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		if s.choices[k.Kind], s.defaults[k.Kind], err = choiceInputs(k.Schema); err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
	}
	for name, dst := range map[string]**jsonschema.Schema{"result.json": &s.result, "offer.json": &s.offer, "error.json": &s.errSch, "template.json": &s.template, "plan.json": &s.plan, "layout.json": &s.layout, "font.json": &s.font} {
		if *dst, err = c.Compile(Base + name); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return s, nil
}

// Kinds lists the tool kinds, sorted.
func (s *Spec) Kinds() []Kind {
	out := make([]Kind, 0, len(s.kinds))
	for _, k := range s.kinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// optionalInputs reads the inputs a kind marks optional for tools, and
// each one's other names. An optional input can't also be required: a tool
// that leaves it out could never be sent the request. Other names belong
// only to an optional input, and are none of the kind's own inputs.
func optionalInputs(schema string) ([]string, map[string][]string, error) {
	raw, err := files.ReadFile("v1/" + schema)
	if err != nil {
		return nil, nil, err
	}
	var doc struct {
		Properties struct {
			Inputs struct {
				Required   []string                   `json:"required"`
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"inputs"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, err
	}
	in := doc.Properties.Inputs
	var out []string
	others := map[string][]string{}
	for name, p := range in.Properties {
		var mark struct {
			Optional bool     `json:"x-batiyao-optional"`
			Others   []string `json:"x-batiyao-other-names"`
		}
		if err := json.Unmarshal(p, &mark); err != nil {
			return nil, nil, fmt.Errorf("input %s: %v", name, err)
		}
		if mark.Optional {
			out = append(out, name)
		}
		if len(mark.Others) > 0 {
			if !mark.Optional {
				return nil, nil, fmt.Errorf("input %s has %s but isn't optional", name, OtherNames)
			}
			for _, o := range mark.Others {
				if _, own := in.Properties[o]; own {
					return nil, nil, fmt.Errorf("input %s: %s is one of the kind's own inputs", name, o)
				}
			}
			others[name] = mark.Others
		}
	}
	sort.Strings(out)
	for _, name := range out {
		for _, r := range in.Required {
			if r == name {
				return nil, nil, fmt.Errorf("input %s is both required and %s", name, Optional)
			}
		}
	}
	return out, others, nil
}

func (s *Spec) otherNamesOf(kind string) map[string][]string {
	if len(s.others[kind]) == 0 {
		return nil
	}
	out := map[string][]string{}
	for k, v := range s.others[kind] {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// OtherNamesOf lists the names a tool often gives a kind's optional input
// (since 1.15); none for an input without any.
func (s *Spec) OtherNamesOf(kind, input string) []string {
	return append([]string(nil), s.others[kind][input]...)
}

// OptionalInputs lists the inputs of a kind that a tool may leave out of
// its inputSchema, sorted; none for an unknown kind.
func (s *Spec) OptionalInputs(kind string) []string {
	return append([]string(nil), s.optional[kind]...)
}

// Takes lists the optional inputs of a kind that a tool's inputSchema
// lists: the ones Batiyao may send it. Sorted; none if the schema isn't a
// JSON object.
func (s *Spec) Takes(kind string, toolSchema json.RawMessage) []string {
	var got struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(toolSchema, &got) != nil {
		return nil
	}
	var out []string
	for _, name := range s.optional[kind] {
		if _, ok := got.Properties[name]; ok {
			out = append(out, name)
		}
	}
	return out
}

// Needs lists the optional inputs a request's inputs carry (a JSON object,
// the request's "inputs"), sorted. Only a tool that takes all of them can
// be sent the request.
func (s *Spec) Needs(kind string, inputs json.RawMessage) []string {
	var got map[string]json.RawMessage
	if json.Unmarshal(inputs, &got) != nil {
		return nil
	}
	var out []string
	for _, name := range s.optional[kind] {
		if v, ok := got[name]; ok && string(v) != "null" {
			out = append(out, name)
		}
	}
	return out
}

// CheckRequest validates a request ({"kind", "spec", "inputs"}) against its
// kind. A text input may be as long as any tool of the kind may take
// (x-batiyao-longest); whether one tool takes it is for Fits.
func (s *Spec) CheckRequest(raw []byte) error {
	var head struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	sch, ok := s.request[head.Kind]
	if !ok {
		return fmt.Errorf("unknown tool kind %q", head.Kind)
	}
	return validate(sch, raw)
}

// CheckResult validates a result an instance returned.
func (s *Spec) CheckResult(raw []byte) error { return validate(s.result, raw) }

// CheckOffer validates an offer an instance publishes.
func (s *Spec) CheckOffer(raw []byte) error { return validate(s.offer, raw) }

// CheckError validates an error an instance returned.
func (s *Spec) CheckError(raw []byte) error { return validate(s.errSch, raw) }

func validate(sch *jsonschema.Schema, raw []byte) error {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	return sch.Validate(doc)
}
