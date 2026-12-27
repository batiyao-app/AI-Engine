package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // picture sizes in CheckTemplateOutput
	_ "image/png"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Templates (since 1.7). One card (template.json) describes a template
// Batiyao hosts and a supplier's template tool alike: the slots the person
// fills in, the engine steps that run (Batiyao-hosted only), the output,
// and a cover and preview anyone may see for free. A Batiyao-hosted
// template is drawn on the phone from a layout (layout.json,
// batiyao-layout/1) with Batiyao's shared fonts (font.json). A supplier
// offers a template as one MCP tool of kind template: its inputSchema is
// the card's slots, the card rides in its _meta as batiyao/template, and
// its batiyao/model is the card's id.

// TemplateKind is the kind of a supplier's template tool.
const TemplateKind = "template"

// LayoutFormat is the layout format this package reads.
const LayoutFormat = "batiyao-layout/1"

// Size caps on a template's files, as the card schema's x-batiyao gives them.
const (
	MaxCoverBytes   = 102400
	MaxPreviewBytes = 409600
	MaxExampleBytes = 2097152 // a supplier's finished sample (1.11)
	MaxPosterBytes  = 204800  // its poster
	MaxPackageBytes = 10485760
)

// SampleName is the name a template's sample makes use, in every language.
const SampleName = "Asha"

type card struct {
	raw    []byte // the card as sent
	ID     string `json:"id"`
	Author struct {
		Type     string `json:"type"`
		Instance string `json:"instance"`
	} `json:"author"`
	Language string                     `json:"language"`
	Title    map[string]string          `json:"title"`
	Sentence map[string]string          `json:"sentence"` // a look (1.15)
	Chips    []string                   `json:"chips"`
	Tiles    string                     `json:"tiles"`
	MadeFrom map[string]json.RawMessage `json:"made_from"`
	Slots    struct {
		Required   []string           `json:"required"`
		Properties map[string]slotDef `json:"properties"`
	} `json:"slots"`
	Steps  []step `json:"steps"`
	Output struct {
		MimeTypes  []string `json:"mime_types"`
		Width      int      `json:"width"`
		Height     int      `json:"height"`
		MaxSeconds int      `json:"max_seconds"`
	} `json:"output"`
	Cover     plate    `json:"cover"`
	Preview   plate    `json:"preview"`
	Example   *example `json:"example"`
	Overlay   *overlay `json:"overlay"`
	FeeMillis *int64   `json:"fee_millis"`
	Music     struct {
		Source string `json:"source"`
		Credit string `json:"credit"`
	} `json:"music"`
	Audience string            `json:"audience"`
	Variants map[string]string `json:"variants"`
	Layout   *struct {
		File string `json:"file"`
	} `json:"layout"`
	Package []plate `json:"package"` // a supplier's layout package (1.12)
}

// plate is a cover or preview: a file the supplier's tool serves (1.10),
// or Batiyao's own URL for a template it hosts.
type plate struct {
	URL      string `json:"url"`
	File     string `json:"file"`
	MimeType string `json:"mime_type"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
}

// example is a finished sample: a file the supplier's tool serves, with an
// optional poster (1.11), or Batiyao's URL for a template it hosts (poster
// then a URL too).
type example struct {
	plate
	Poster json.RawMessage `json:"poster"`
}

// posterFile is a supplier's sample's poster, when it has one.
func (x *example) posterFile() *plate {
	var p plate
	if x == nil || json.Unmarshal(x.Poster, &p) != nil || p.File == "" {
		return nil
	}
	return &p
}

// overlay is where a supplier's tool draws the person's photo and words
// (1.9), in PreviewOverlay's shape.
type overlay struct {
	AtMS   int     `json:"at_ms"`
	Layers []layer `json:"layers"`
}

// NamedFile is a file a card names, which the supplier's tool serves as
// an MCP resource and Batiyao fetches through the engine (Tool Spec 1.10).
type NamedFile struct {
	Name     string // the card's file, e.g. cover.jpg
	Role     string // what it is on the card: cover or preview
	MimeType string
	Bytes    int
	SHA256   string
}

// FileURI is the MCP resource a tool serves a named file at:
// batiyao-file://<tool>/<file>, tool being its MCP tool name.
func FileURI(tool, name string) string { return "batiyao-file://" + tool + "/" + name }

// CardFiles lists the files a supplier's card names, for the engine to
// serve when Batiyao asks for one and for selftest to read.
func (s *Spec) CardFiles(cardRaw []byte) ([]NamedFile, error) {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return nil, err
	}
	return c.files(), nil
}

// files is every file the card names, with its role.
func (c *card) files() []NamedFile {
	type named struct {
		role string
		p    plate
	}
	all := []named{{"cover", c.Cover}, {"preview", c.Preview}}
	if c.Example != nil {
		all = append(all, named{"example", c.Example.plate})
		if p := c.Example.posterFile(); p != nil {
			all = append(all, named{"example_poster", *p})
		}
	}
	for _, p := range c.Package {
		role := "package"
		if c.Layout != nil && p.File == c.Layout.File {
			role = "layout"
		}
		all = append(all, named{role, p})
	}
	for _, p := range c.lookPlates() {
		all = append(all, named{p.role, p.p})
	}
	var out []NamedFile
	for _, n := range all {
		if n.p.File != "" {
			out = append(out, NamedFile{Name: n.p.File, Role: n.role, MimeType: n.p.MimeType, Bytes: n.p.Bytes, SHA256: n.p.SHA256})
		}
	}
	return out
}

// CheckNamedFile checks a named file's bytes against what its card says:
// the size, the hash and the type the bytes really are.
func CheckNamedFile(f NamedFile, data []byte) error {
	sum := sha256.Sum256(data)
	switch {
	case len(data) != f.Bytes:
		return fmt.Errorf("the %s %s is %d bytes; the card says %d", f.Role, f.Name, len(data), f.Bytes)
	case hex.EncodeToString(sum[:]) != f.SHA256:
		return fmt.Errorf("the %s %s doesn't match the card's sha256", f.Role, f.Name)
	}
	if f.MimeType == "application/json" {
		if !json.Valid(data) {
			return fmt.Errorf("the %s %s isn't JSON", f.Role, f.Name)
		}
		return nil
	}
	if err := CheckFileType(f.MimeType, data); err != nil {
		return fmt.Errorf("the %s %s: %v", f.Role, f.Name, err)
	}
	return nil
}

// checkPackage checks a supplier's layout package as the card lists it
// (1.12): a layout comes with its package, which holds the layout as JSON
// and is at most MaxPackageBytes in all. CheckTemplatePackage checks the
// layout itself, once its file is read.
func (c *card) checkPackage() error {
	total := 0
	var layout *plate
	for i, p := range c.Package {
		total += p.Bytes
		if c.Layout != nil && p.File == c.Layout.File {
			layout = &c.Package[i]
		}
	}
	switch {
	case c.Layout == nil && c.Package != nil:
		return errors.New("a package comes with a layout")
	case c.Layout == nil:
		return nil
	case layout == nil:
		return fmt.Errorf("the package lists no %s, the layout", c.Layout.File)
	case layout.MimeType != "application/json":
		return fmt.Errorf("the layout %s is application/json", c.Layout.File)
	case total > MaxPackageBytes:
		return fmt.Errorf("the package is %d bytes; at most %d", total, MaxPackageBytes)
	}
	return nil
}

// CheckTemplatePackage checks a supplier's layout (1.12), read from its
// tool, against its card: the layout can be drawn for the card
// (CheckLayout), it draws no video layers (the apps don't yet), and the
// package lists exactly the layout and the files it names.
func (s *Spec) CheckTemplatePackage(cardRaw, layoutRaw []byte) error {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return err
	}
	if c.Layout == nil {
		return errors.New("the card has no layout")
	}
	if err := s.CheckLayout(layoutRaw, cardRaw); err != nil {
		return fmt.Errorf("layout %s: %v", c.Layout.File, err)
	}
	l, _ := s.parseLayout(layoutRaw)
	for i, ly := range l.Layers {
		if ly.Type == "video" {
			return fmt.Errorf("layout %s: layer %d is a video layer, which the apps don't draw yet", c.Layout.File, i+1)
		}
	}
	names, _, _ := s.LayoutFiles(layoutRaw)
	listed := map[string]bool{}
	for _, p := range c.Package {
		listed[p.File] = true
	}
	for _, n := range names {
		if !listed[n] {
			return fmt.Errorf("the layout draws %s, which the package doesn't list", n)
		}
		delete(listed, n)
	}
	delete(listed, c.Layout.File)
	for n := range listed {
		return fmt.Errorf("the package lists %s, which the layout doesn't use", n)
	}
	return nil
}

// checkOverlay checks a supplier card's overlay against its slots: every
// layer draws a slot it can show, inside the frame, at a moment of the
// output.
func (s *Spec) checkOverlay(c *card) error {
	o := c.Overlay
	video := slices.Contains(c.Output.MimeTypes, "video/mp4")
	switch {
	case !video && o.AtMS != 0:
		return errors.New("overlay.at_ms is 0 for a picture template")
	case video && o.AtMS >= c.Output.MaxSeconds*1000:
		return fmt.Errorf("overlay.at_ms is %d; the video is at most %d s", o.AtMS, c.Output.MaxSeconds)
	}
	for i, ly := range o.Layers {
		n := i + 1
		var slots []string
		for _, k := range ly.draws() {
			if _, ok := c.Slots.Properties[k]; !ok {
				return fmt.Errorf("overlay layer %d draws %s, which isn't one of the card's slots", n, k)
			}
			if err := s.drawable(c, nil, ly.Type, k); err != nil {
				return fmt.Errorf("overlay layer %d: %v", n, err)
			}
			slots = append(slots, k)
		}
		switch {
		case len(slots) == 0:
			return fmt.Errorf("overlay layer %d draws no slot: an overlay says where the person's photo and words go", n)
		case !ly.Box.fits():
			return fmt.Errorf("overlay layer %d runs off the frame", n)
		case ly.Type == "text" && ly.MinPX > ly.MaxPX:
			return fmt.Errorf("overlay layer %d: min_px is above max_px", n)
		case ly.Type == "photo" && ly.Cutout != "never" && ly.FallbackFrame == "":
			return fmt.Errorf("overlay layer %d: a cut-out photo needs fallback_frame, for when no cut-out is possible", n)
		}
	}
	return nil
}

type slotDef struct {
	Type  string `json:"type"`
	Items *struct {
		Type string `json:"type"`
	} `json:"items"`
	MinItems  *int  `json:"minItems"`
	MaxItems  *int  `json:"maxItems"`
	MaxLength *int  `json:"maxLength"`
	Enum      []any `json:"enum"`
	Slot      struct {
		Type    string            `json:"type"`
		Label   map[string]string `json:"label"`
		Default json.RawMessage   `json:"default"`
		Choices []choice          `json:"choices"` // a Choice slot's (1.15)
	} `json:"x-batiyao-slot"`
}

func (d slotDef) list() bool { return d.Type == "array" }

// profile is "profile_photo", "profile_name" or "" (words per language, or none).
func (d slotDef) profile() string {
	var s string
	_ = json.Unmarshal(d.Slot.Default, &s)
	return s
}

// person says whether the slot is the person's photo or name.
func (d slotDef) person() bool {
	return (d.Slot.Type == "ImageRef" && !d.list()) || d.profile() == "profile_name"
}

type step struct {
	ID     string                     `json:"id"`
	Kind   string                     `json:"kind"`
	Model  string                     `json:"model"`
	Inputs map[string]json.RawMessage `json:"inputs"`
}

func (s *Spec) parseCard(raw []byte) (*card, error) {
	if err := validate(s.template, raw); err != nil {
		return nil, fmt.Errorf("card: %v", err)
	}
	var c card
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	c.raw = raw
	return &c, nil
}

// CheckTemplate says whether a card, as its author sends it, can be listed:
// the schema, then the rules it can't say. The slots use only the common
// types, each as its x-batiyao-slot says; in a zero-step template Batiyao
// hosts the photo and the name are never required (a supplier's card may
// require any slot: it's their tool). A supplier's card has no fee (its
// tool's price is its price), may carry a layout with its package (1.12),
// and steps only with a layout; its music is Batiyao's library's or its own
// with a credit. Steps are engine kinds whose inputs
// come from slots, earlier steps or literals, and make valid requests. A
// video is 720 by 1280. audience is Batiyao's to write (TemplateAudience).
// A look (a card with sentence, 1.15) is checked as checkLook says: its
// sentence, chips, tiles, Choice slots, words with blanks and made_from.
func (s *Spec) CheckTemplate(raw []byte) error {
	c, err := s.parseCard(raw)
	if err != nil {
		return err
	}
	if c.Audience != "" {
		return errors.New("audience is written by Batiyao, never by the author")
	}
	return s.checkCard(c)
}

func (s *Spec) checkCard(c *card) error {
	for _, key := range sortedSlotKeys(c) {
		if err := checkSlot(key, c.Slots.Properties[key]); err != nil {
			return err
		}
	}
	for _, r := range c.Slots.Required {
		if _, ok := c.Slots.Properties[r]; !ok {
			return fmt.Errorf("slots require %s, which isn't a slot", r)
		}
	}
	if err := s.checkLook(c); err != nil {
		return err
	}
	switch c.Author.Type {
	case "engine":
		if err := c.checkPackage(); err != nil {
			return err
		}
		switch {
		case len(c.Steps) > 0 && c.Layout == nil:
			return errors.New("steps in a supplier's template need a layout: the phone runs the steps, then draws the layout; without one the template is one tool on the supplier's machine")
		case c.FeeMillis != nil:
			return errors.New("a supplier's template is priced by its tool's price, not fee_millis")
		case c.Music.Source == "author_owned" && c.Music.Credit == "":
			return errors.New("music in a supplier's template is Batiyao's library's, or its own with a credit")
		}
	case "batiyao":
		switch {
		case c.FeeMillis == nil:
			return errors.New("fee_millis is required (0 is free)")
		case c.Author.Instance != "":
			return errors.New("author.instance is for a supplier's template")
		case c.Package != nil:
			return errors.New("package is for a supplier's template: Batiyao keeps a hosted template's package itself")
		case len(c.Steps) == 0 && c.Layout == nil:
			return errors.New("a template without steps needs a layout")
		}
		if len(c.Steps) == 0 {
			for _, r := range c.Slots.Required {
				if c.Slots.Properties[r].person() {
					return fmt.Errorf("slot %s can't be required in a template without steps: a name-only make and a photo-hidden make always work", r)
				}
			}
		}
	}
	if err := s.checkSteps(c); err != nil {
		return err
	}
	video := slices.Contains(c.Output.MimeTypes, "video/mp4")
	// A look with a step and no layout has the shape and length asked for.
	asked := c.look() && len(c.Steps) > 0 && c.Layout == nil
	switch {
	case !asked && (c.Output.Width == 0 || c.Output.Height == 0):
		return errors.New("output needs width and height (only a look with a step and no layout may leave them out)")
	case asked && (c.Output.Width == 0) != (c.Output.Height == 0):
		return errors.New("output gives both width and height, or neither")
	case video && !asked && (c.Output.Width != 720 || c.Output.Height != 1280):
		return errors.New("a video template is 720 by 1280")
	case video && !asked && c.Output.MaxSeconds == 0:
		return errors.New("a video template needs max_seconds")
	case !video && c.Output.MaxSeconds != 0:
		return errors.New("max_seconds is for a video template")
	case !slices.Contains(pictureTypes, c.Cover.MimeType):
		return errors.New("the cover is a picture")
	case c.Cover.Bytes > MaxCoverBytes:
		return fmt.Errorf("the cover is %d bytes; at most %d", c.Cover.Bytes, MaxCoverBytes)
	case c.Overlay != nil && c.Author.Type != "engine":
		return errors.New("overlay is for a supplier's template: Batiyao derives a hosted template's from its layout")
	case c.Author.Type == "engine" && (c.Cover.URL != "" || c.Preview.URL != ""):
		return errors.New("a supplier's template names its cover and preview as files its tool serves (file, sha256), not URLs: Batiyao fetches them through the engine")
	case c.Author.Type == "engine" && c.Example != nil && c.Example.URL != "":
		return errors.New("a supplier's template names its example as a file its tool serves (file, sha256), not a URL: Batiyao fetches it through the engine")
	case c.Author.Type != "engine" && (c.Cover.File != "" || c.Preview.File != "" || (c.Example != nil && c.Example.File != "")):
		return errors.New("a template Batiyao hosts gives its cover, preview and example at Batiyao's URLs; file is for a supplier's template")
	case c.Example.posterFile() != nil && c.Example.MimeType != "video/mp4":
		return errors.New("a poster is for a video example")
	}
	seen := map[string]string{}
	for _, f := range c.files() {
		if role, ok := seen[f.Name]; ok {
			return fmt.Errorf("the %s and the %s are different files", role, f.Role)
		}
		seen[f.Name] = f.Role
	}
	if c.Overlay != nil {
		if err := s.checkOverlay(c); err != nil {
			return err
		}
	}
	for _, v := range c.Variants {
		if v == c.ID {
			return errors.New("a template isn't its own variant")
		}
	}
	if n := len(c.Steps); n > 0 && c.Layout == nil {
		d, err := s.MCPKind(c.Steps[n-1].Kind)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(d.Output.MimeTypes, func(m string) bool { return slices.Contains(c.Output.MimeTypes, m) }) {
			return fmt.Errorf("without a layout the result is step %s's, which is %v, not %v", c.Steps[n-1].ID, d.Output.MimeTypes, c.Output.MimeTypes)
		}
	}
	if c.look() && c.Author.Type == "batiyao" {
		if err := s.checkMadeFromRequest(c); err != nil {
			return err
		}
	}
	return nil
}

var pictureTypes = []string{"image/jpeg", "image/png", "image/webp"}

func sortedSlotKeys(c *card) []string {
	keys := make([]string, 0, len(c.Slots.Properties))
	for k := range c.Slots.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func checkSlot(key string, d slotDef) error {
	if key == "model" {
		return errors.New("model can't be a slot: it is the template's id")
	}
	if d.Slot.Type == "Choice" {
		return checkChoiceSlot(key, d)
	}
	if d.Slot.Choices != nil {
		return fmt.Errorf("slot %s: choices are for a Choice slot", key)
	}
	want := "object"
	if d.Slot.Type == "Prompt" {
		want = "string"
	}
	if d.list() {
		switch {
		case d.Items == nil || d.Items.Type != want:
			return fmt.Errorf("slot %s is a list of %s, so its items are of type %s", key, d.Slot.Type, want)
		case d.MaxItems == nil:
			return fmt.Errorf("slot %s is a list, so it needs maxItems", key)
		case d.MinItems != nil && *d.MinItems > *d.MaxItems:
			return fmt.Errorf("slot %s: minItems is above maxItems", key)
		}
	} else if d.Type != want {
		return fmt.Errorf("slot %s is a %s, so its type is %s", key, d.Slot.Type, want)
	} else if d.MinItems != nil || d.MaxItems != nil {
		return fmt.Errorf("slot %s: minItems and maxItems are for lists", key)
	}
	switch p := d.profile(); {
	case p == "profile_photo" && (d.Slot.Type != "ImageRef" || d.list()):
		return fmt.Errorf("slot %s: profile_photo is the default of one ImageRef", key)
	case p == "profile_name" && (d.Slot.Type != "Prompt" || d.list()):
		return fmt.Errorf("slot %s: profile_name is the default of one Prompt", key)
	case p == "" && len(d.Slot.Default) > 0 && (d.Slot.Type != "Prompt" || d.list()):
		return fmt.Errorf("slot %s: words per language are the default of one Prompt", key)
	case p != "" && p != "profile_photo" && p != "profile_name":
		return fmt.Errorf("slot %s: a default that is one choice's id is for a Choice slot", key)
	}
	return nil
}

// sampleFile is a Batiyao link of a type, for checking requests.
func sampleFile(mt string) map[string]any {
	return map[string]any{"url": "https://api.batiyao.com/api/v1/supplier-tasks/inputs/00000000-0000-4000-8000-000000000001?exp=1&sig=x", "mime_type": mt, "name": "sample"}
}

var slotSampleType = map[string]string{"ImageRef": "image/png", "AudioRef": "audio/mpeg", "VideoRef": "video/mp4"}

func slotSample(d slotDef) any {
	var one any = "words"
	if mt, ok := slotSampleType[d.Slot.Type]; ok {
		one = sampleFile(mt)
	}
	if !d.list() {
		return one
	}
	n := 1
	if d.MinItems != nil {
		n = *d.MinItems
	}
	out := make([]any, n)
	for i := range out {
		out[i] = one
	}
	return out
}

// checkSteps checks each step's references, then the request it makes,
// with sample values for slots and earlier steps' results. A look's steps
// are also checked with each choice of each Choice slot, one at a time,
// and with every blank of its words at its longest.
func (s *Spec) checkSteps(c *card) error {
	if err := s.checkStepsWith(c, sampler{c: c}); err != nil || !c.look() {
		return err
	}
	for _, key := range sortedSlotKeys(c) {
		d := c.Slots.Properties[key]
		if d.Slot.Type != "Choice" || !c.stepsUse(key) {
			continue
		}
		for i, ch := range d.Slot.Choices {
			if err := s.checkStepsWith(c, sampler{c: c, pick: map[string]int{key: i}}); err != nil {
				return fmt.Errorf("with choice %s of slot %s: %v", ch.ID, key, err)
			}
		}
	}
	if err := s.checkStepsWith(c, sampler{c: c, longest: true}); err != nil {
		return fmt.Errorf("with every blank at its longest: %v", err)
	}
	return nil
}

func (s *Spec) checkStepsWith(c *card, src sampler) error {
	results := map[string]any{} // earlier steps' sample results
	for _, st := range c.Steps {
		if _, clash := c.Slots.Properties[st.ID]; clash {
			return fmt.Errorf("step %s has a slot's name", st.ID)
		}
		if _, dup := results[st.ID]; dup {
			return fmt.Errorf("two steps are called %s", st.ID)
		}
		if _, ok := s.kinds[st.Kind]; !ok || st.Kind == TemplateKind {
			return fmt.Errorf("step %s: %s is not an engine kind", st.ID, st.Kind)
		}
		d, err := s.MCPKind(st.Kind)
		if err != nil {
			return err
		}
		var kind struct {
			Required []string `json:"required"`
		}
		_ = json.Unmarshal(d.InputSchema, &kind)
		inputs := map[string]any{}
		for name, v := range st.Inputs {
			val, optional, _, err := c.resolve(v, src, results)
			if err != nil {
				return fmt.Errorf("step %s, %s: %v", st.ID, name, err)
			}
			if optional != "" && slices.Contains(kind.Required, name) {
				return fmt.Errorf("step %s needs %s, but slot %s may be left out: make it required", st.ID, name, optional)
			}
			inputs[name] = val
		}
		if st.Model != "" {
			inputs["model"] = st.Model
		}
		req, _ := json.Marshal(map[string]any{"kind": st.Kind, "spec": Version, "inputs": inputs})
		if err := s.CheckRequest(req); err != nil {
			return fmt.Errorf("step %s: %v", st.ID, err)
		}
		if err := s.checkUsualTexts(st.Kind, inputs); err != nil {
			return fmt.Errorf("step %s: %v", st.ID, err)
		}
		var res any = "words"
		if len(d.Output.MimeTypes) > 0 {
			res = sampleFile(d.Output.MimeTypes[0])
		}
		results[st.ID] = res
	}
	return nil
}

// source gives a step the values of the card's slots: samples when a card
// is checked, the person's when a look's request is made (LookRequest).
type source interface {
	// value is a slot's value for {"slot": key}; ok false when it is left
	// out (an optional slot the person didn't fill in).
	value(key string, d slotDef) (v any, ok bool, err error)
	// words is a slot's words for a {key} blank in {"text": ...}.
	words(key string, d slotDef) (string, error)
}

// resolve works out one step input: its value, the optional slot it comes
// from (if any), and whether it is there at all.
func (c *card) resolve(v json.RawMessage, src source, results map[string]any) (any, string, bool, error) {
	var ref struct {
		Slot *string `json:"slot"`
		Step *string `json:"step"`
		Text *string `json:"text"`
	}
	var list []json.RawMessage
	switch {
	case json.Unmarshal(v, &list) == nil:
		out := make([]any, 0, len(list))
		optional := ""
		for _, e := range list {
			val, o, ok, err := c.resolve(e, src, results)
			if err != nil {
				return nil, "", false, err
			}
			if optional == "" {
				optional = o
			}
			if !ok {
				continue
			}
			if items, ok := val.([]any); ok {
				out = append(out, items...)
			} else {
				out = append(out, val)
			}
		}
		return out, optional, len(out) > 0, nil
	case json.Unmarshal(v, &ref) == nil && ref.Slot != nil:
		d, ok := c.Slots.Properties[*ref.Slot]
		if !ok {
			return nil, "", false, fmt.Errorf("there is no slot %s", *ref.Slot)
		}
		optional := ""
		if !slices.Contains(c.Slots.Required, *ref.Slot) && d.Slot.Type != "Choice" { // a choice is never missing
			optional = *ref.Slot
		}
		val, ok, err := src.value(*ref.Slot, d)
		return val, optional, ok, err
	case json.Unmarshal(v, &ref) == nil && ref.Step != nil:
		r, ok := results[*ref.Step]
		if !ok {
			return nil, "", false, fmt.Errorf("there is no earlier step %s", *ref.Step)
		}
		return r, "", true, nil
	case json.Unmarshal(v, &ref) == nil && ref.Text != nil:
		if !c.look() {
			return nil, "", false, errors.New(`words with blanks ({"text": …}) are for a look (a card with sentence)`)
		}
		text, err := c.fill(*ref.Text, src)
		return text, "", err == nil, err
	}
	var lit any
	err := json.Unmarshal(v, &lit)
	return lit, "", true, err
}

// fill puts each blank's words into a look's fixed words, in one pass:
// braces in the person's own words stay as they typed them.
func (c *card) fill(text string, src source) (string, error) {
	var ferr error
	out := placeholder.ReplaceAllStringFunc(text, func(m string) string {
		key := m[1 : len(m)-1]
		d, ok := c.Slots.Properties[key]
		if !ok {
			if ferr == nil {
				ferr = fmt.Errorf("there is no slot %s", key)
			}
			return m
		}
		w, err := src.words(key, d)
		if err != nil && ferr == nil {
			ferr = err
		}
		return w
	})
	return out, ferr
}

// sampler gives sample slot values for checking a card's steps: a Choice
// slot's picked choice (its default, else the first), and with longest
// every Prompt at its longest and every Choice at its longest words.
type sampler struct {
	c       *card
	pick    map[string]int
	longest bool
}

func (sm sampler) value(key string, d slotDef) (any, bool, error) {
	if d.Slot.Type == "Choice" {
		ch := d.choice(sm.pick, key)
		if sm.longest {
			ch = d.longestChoice()
		}
		v, err := ch.machineValue(key)
		return v, true, err
	}
	if d.Slot.Type == "Prompt" && !d.list() && sm.longest {
		return strings.Repeat("a", d.longestWords()), true, nil
	}
	return slotSample(d), true, nil
}

func (sm sampler) words(key string, d slotDef) (string, error) {
	switch {
	case d.Slot.Type == "Prompt" && !d.list():
		if !slices.Contains(sm.c.Slots.Required, key) && len(d.Slot.Default) == 0 {
			return "", fmt.Errorf("slot %s may be left out, so it can't be a blank in the words: make it required or give it a default", key)
		}
		if sm.longest {
			return strings.Repeat("a", d.longestWords()), nil
		}
		return "words", nil
	case d.Slot.Type == "Choice":
		ch := d.choice(sm.pick, key)
		if sm.longest {
			ch = d.longestChoice()
		}
		return ch.words(key, d)
	}
	return "", fmt.Errorf("slot %s is a %s: a blank in the words is a Prompt, or a Choice of words", key, d.Slot.Type)
}

// TemplateAudience is who may be shown a template, which Batiyao writes:
// "adults" when any step is an engine kind or for a supplier's template,
// otherwise "all".
func (s *Spec) TemplateAudience(raw []byte) (string, error) {
	c, err := s.parseCard(raw)
	if err != nil {
		return "", err
	}
	if c.Author.Type == "engine" || len(c.Steps) > 0 {
		return "adults", nil
	}
	return "all", nil
}

// CheckFont checks one of Batiyao's shared fonts.
func (s *Spec) CheckFont(raw []byte) error { return validate(s.font, raw) }

type box struct{ X, Y, W, H float64 }

func (b box) fits() bool { return b.X+b.W <= 1+1e-9 && b.Y+b.H <= 1+1e-9 }

func (b box) overlaps(o box) bool {
	return b.X < o.X+o.W && o.X < b.X+b.W && b.Y < o.Y+o.H && o.Y < b.Y+b.H
}

type layout struct {
	Canvas struct {
		Width      int  `json:"width"`
		Height     int  `json:"height"`
		FPS        int  `json:"fps"`
		DurationMS *int `json:"duration_ms"`
		StillAtMS  *int `json:"still_at_ms"`
		AILabelBox *box `json:"ai_label_box"`
	} `json:"canvas"`
	Background *struct {
		File string `json:"file"`
		Type string `json:"type"`
	} `json:"background"`
	Music *struct {
		File    string `json:"file"`
		StartMS int    `json:"start_ms"`
		EndMS   *int   `json:"end_ms"`
	} `json:"music"`
	Layers    []layer           `json:"layers"`
	TextPlain map[string]string `json:"text_plain"`
	raw       []json.RawMessage
}

type layer struct {
	Type     string `json:"type"`
	Box      box    `json:"box"`
	StartMS  int    `json:"start_ms"`
	LengthMS *int   `json:"length_ms"`
	In       string `json:"in"`
	Source   *struct {
		Slot string `json:"slot"`
		Step string `json:"step"`
		File string `json:"file"`
	} `json:"source"`
	Cutout        string `json:"cutout"`
	FallbackFrame string `json:"fallback_frame"`
	Text          string `json:"text"`
	Font          string `json:"font"`
	MinPX         int    `json:"min_px"`
	MaxPX         int    `json:"max_px"`
	WhenMissing   string `json:"when_missing"`
	Replacement   *struct {
		File string `json:"file"`
		Text string `json:"text"`
	} `json:"replacement"`
}

// placeholder is {key} in a text layer or text_plain.
var placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]{0,31})\}`)

func keysIn(text string) []string {
	var out []string
	for _, m := range placeholder.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

// draws is the slots and steps a layer shows.
func (l layer) draws() []string {
	if l.Source != nil && l.Source.Slot != "" {
		return []string{l.Source.Slot}
	}
	if l.Type == "text" {
		return keysIn(l.Text)
	}
	return nil
}

func (s *Spec) parseLayout(raw []byte) (*layout, error) {
	if err := validate(s.layout, raw); err != nil {
		return nil, fmt.Errorf("layout: %v", err)
	}
	var l layout
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, err
	}
	var all struct {
		Layers []json.RawMessage `json:"layers"`
	}
	_ = json.Unmarshal(raw, &all)
	l.raw = all.Layers
	return &l, nil
}

// CheckLayout says whether a layout can be drawn for its card. A video canvas is 720 by 1280 with
// still_at_ms (its picture version); a picture is at most 2048 on its long
// side. Boxes stay on the canvas; no text layer overlaps ai_label_box; a
// layer that draws a slot says what happens when it is missing; fonts are
// ids (Batiyao checks each is one of its fonts). The slots and steps it
// draws exist and fit the layer, the canvas is the card's output, and a
// template with steps keeps a box for the AI label.
func (s *Spec) CheckLayout(raw, cardRaw []byte) error {
	l, err := s.parseLayout(raw)
	if err != nil {
		return err
	}
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return err
	}
	cv := l.Canvas
	video := cv.DurationMS != nil
	switch {
	case video && (cv.Width != 720 || cv.Height != 1280):
		return errors.New("a video canvas is 720 by 1280")
	case video && cv.FPS == 0:
		return errors.New("a video canvas needs fps")
	case video && cv.StillAtMS == nil:
		return errors.New("a video canvas needs still_at_ms: the frame of its picture version")
	case video && *cv.StillAtMS >= *cv.DurationMS:
		return errors.New("still_at_ms is past the end")
	case !video && (cv.FPS != 0 || cv.StillAtMS != nil):
		return errors.New("fps and still_at_ms are for a video canvas (one with duration_ms)")
	case !video && l.Background != nil && l.Background.Type == "video":
		return errors.New("a video background needs a video canvas")
	case !video && l.Music != nil:
		return errors.New("music needs a video canvas")
	case l.Music != nil && l.Music.EndMS != nil && *l.Music.EndMS <= l.Music.StartMS:
		return errors.New("the music ends before it starts")
	case cv.AILabelBox != nil && !cv.AILabelBox.fits():
		return errors.New("ai_label_box runs off the canvas")
	}
	for i, ly := range l.Layers {
		n := i + 1
		var slots []string
		for _, k := range ly.draws() {
			if _, ok := c.Slots.Properties[k]; ok {
				slots = append(slots, k)
			}
		}
		switch {
		case !ly.Box.fits():
			return fmt.Errorf("layer %d runs off the canvas", n)
		case ly.Type == "text" && cv.AILabelBox != nil && ly.Box.overlaps(*cv.AILabelBox):
			return fmt.Errorf("text layer %d overlaps ai_label_box", n)
		case len(slots) > 0 && ly.WhenMissing == "":
			return fmt.Errorf("layer %d draws %s, so it needs when_missing: hide or replace", n, strings.Join(slots, ", "))
		case ly.WhenMissing == "replace" && ly.Replacement == nil:
			return fmt.Errorf("layer %d: replace needs a replacement", n)
		case ly.Replacement != nil && ly.WhenMissing != "replace":
			return fmt.Errorf("layer %d: a replacement is drawn only with when_missing replace", n)
		case ly.In == "typewriter" && ly.Type != "text":
			return fmt.Errorf("layer %d: typewriter is for text", n)
		case ly.Type == "text" && ly.MinPX > ly.MaxPX:
			return fmt.Errorf("layer %d: min_px is above max_px", n)
		case ly.Type == "photo" && ly.Cutout != "never" && ly.FallbackFrame == "":
			return fmt.Errorf("layer %d: a cut-out photo needs fallback_frame, for when no cut-out is possible", n)
		case video && ly.StartMS >= *cv.DurationMS:
			return fmt.Errorf("layer %d starts after the end", n)
		case video && ly.LengthMS != nil && ly.StartMS+*ly.LengthMS > *cv.DurationMS:
			return fmt.Errorf("layer %d runs past the end", n)
		}
	}
	cardVideo := slices.Contains(c.Output.MimeTypes, "video/mp4")
	switch {
	case video != cardVideo:
		return errors.New("the canvas and the card's output aren't both a video, or both a picture")
	case cv.Width != c.Output.Width || cv.Height != c.Output.Height:
		return fmt.Errorf("the canvas is %d by %d; the card's output is %d by %d", cv.Width, cv.Height, c.Output.Width, c.Output.Height)
	case video && *cv.DurationMS > c.Output.MaxSeconds*1000:
		return fmt.Errorf("the canvas is %d ms; the card's max_seconds is %d", *cv.DurationMS, c.Output.MaxSeconds)
	case len(c.Steps) > 0 && cv.AILabelBox == nil:
		return errors.New("a template with steps keeps canvas.ai_label_box free for the AI label")
	case l.TextPlain[c.Language] == "":
		return fmt.Errorf("text_plain has no %s, the template's language", c.Language)
	}
	if c.look() {
		if err := s.checkLookLayout(c, l); err != nil {
			return err
		}
	}
	steps := map[string]string{}
	for _, st := range c.Steps {
		steps[st.ID] = st.Kind
	}
	for lang, t := range l.TextPlain {
		for _, k := range keysIn(t) {
			if err := s.drawable(c, steps, "text", k); err != nil {
				return fmt.Errorf("text_plain %s: %v", lang, err)
			}
		}
	}
	for i, ly := range l.Layers {
		if ly.Source != nil && ly.Source.Step != "" {
			if err := s.drawable(c, steps, ly.Type, ly.Source.Step); err != nil {
				return fmt.Errorf("layer %d: %v", i+1, err)
			}
		}
		for _, k := range ly.draws() {
			if err := s.drawable(c, steps, ly.Type, k); err != nil {
				return fmt.Errorf("layer %d: %v", i+1, err)
			}
		}
	}
	return nil
}

// layerTypes are the slot types and result families each layer draws.
var layerTypes = map[string]struct{ slot, family string }{
	"photo": {"ImageRef", "image"}, "picture": {"ImageRef", "image"}, "video": {"VideoRef", "video"}, "text": {"Prompt", "text"},
}

func (s *Spec) drawable(c *card, steps map[string]string, layerType, key string) error {
	want := layerTypes[layerType]
	if d, ok := c.Slots.Properties[key]; ok {
		if d.Slot.Type != want.slot || d.list() {
			return fmt.Errorf("slot %s is a %s; a %s layer draws one %s", key, d.Slot.Type, layerType, want.slot)
		}
		return nil
	}
	kind, ok := steps[key]
	if !ok {
		return fmt.Errorf("%s is neither a slot nor a step", key)
	}
	d, err := s.MCPKind(kind)
	if err != nil {
		return err
	}
	if layerType == "text" {
		if !d.Output.Text {
			return fmt.Errorf("step %s (%s) doesn't return text", key, kind)
		}
		return nil
	}
	if !slices.ContainsFunc(d.Output.MimeTypes, func(m string) bool { return strings.HasPrefix(m, want.family+"/") }) {
		return fmt.Errorf("step %s (%s) doesn't return a %s", key, kind, want.family)
	}
	return nil
}

// LayoutFiles lists the files a layout names (the package) and the fonts it
// uses, each sorted, once.
func (s *Spec) LayoutFiles(raw []byte) (files, fonts []string, err error) {
	l, err := s.parseLayout(raw)
	if err != nil {
		return nil, nil, err
	}
	if l.Background != nil {
		files = append(files, l.Background.File)
	}
	if l.Music != nil {
		files = append(files, l.Music.File)
	}
	for _, ly := range l.Layers {
		if ly.Source != nil && ly.Source.File != "" {
			files = append(files, ly.Source.File)
		}
		if ly.Replacement != nil && ly.Replacement.File != "" {
			files = append(files, ly.Replacement.File)
		}
		if ly.Font != "" {
			fonts = append(fonts, ly.Font)
		}
	}
	sort.Strings(files)
	sort.Strings(fonts)
	return slices.Compact(files), slices.Compact(fonts), nil
}

// PreviewOverlay is what a listing draws over a template's cover: the
// layers that show the person's photo or words (a slot) at the cover's
// frame (the canvas's still_at_ms; a picture's only frame), in order, each
// as the layout has it without its timing. Answers {"at_ms", "layers"}.
func (s *Spec) PreviewOverlay(cardRaw, raw []byte) (json.RawMessage, error) {
	if err := s.CheckLayout(raw, cardRaw); err != nil {
		return nil, err
	}
	c, _ := s.parseCard(cardRaw)
	l, _ := s.parseLayout(raw)
	at := 0
	if l.Canvas.StillAtMS != nil {
		at = *l.Canvas.StillAtMS
	}
	out := []json.RawMessage{}
	for i, ly := range l.Layers {
		if ly.Type != "photo" && ly.Type != "text" {
			continue
		}
		slot := slices.ContainsFunc(ly.draws(), func(k string) bool { _, ok := c.Slots.Properties[k]; return ok })
		if !slot || ly.StartMS > at || (ly.LengthMS != nil && at >= ly.StartMS+*ly.LengthMS) {
			continue
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(l.raw[i], &m)
		for _, k := range []string{"start_ms", "length_ms", "in", "out", "recolor"} {
			delete(m, k)
		}
		b, _ := json.Marshal(m)
		out = append(out, b)
	}
	return json.Marshal(map[string]any{"at_ms": at, "layers": out})
}

// CheckTemplateInputs says whether a template request's inputs (files as
// Batiyao links) fit its card: only its slots, each of its common type (a
// list within its counts), every required slot, and model, if given, the
// card's id. A Prompt slot keeps the author's own limits, such as maxLength.
func (s *Spec) CheckTemplateInputs(cardRaw, inputs []byte) error {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return err
	}
	sch, err := s.inputsSchema(c, cardRaw, c.Slots.Required)
	if err != nil {
		return err
	}
	return validate(sch, inputs)
}

// inputsSchema is the schema of a template request's inputs: each slot as
// its common type (a Choice as one of its choices' ids), with required
// the slots that must be there.
func (s *Spec) inputsSchema(c *card, cardRaw []byte, required []string) (*jsonschema.Schema, error) {
	var author struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	var slots struct {
		Slots json.RawMessage `json:"slots"`
	}
	_ = json.Unmarshal(cardRaw, &slots)
	_ = json.Unmarshal(slots.Slots, &author)
	props := map[string]any{"model": map[string]any{"const": c.ID}}
	for k, d := range c.Slots.Properties {
		var one any = map[string]any{"$ref": Base + "common.json#/$defs/" + d.Slot.Type}
		if d.Slot.Type == "Choice" {
			one = map[string]any{"type": "string", "enum": d.Enum}
		}
		if d.Slot.Type == "Prompt" && !d.list() {
			own := map[string]any{}
			for kw, v := range author.Properties[k] {
				if kw == "minLength" || kw == "maxLength" || kw == "pattern" {
					own[kw] = v
				}
			}
			one = map[string]any{"allOf": []any{one, own}}
		}
		if d.list() {
			l := map[string]any{"type": "array", "items": one, "maxItems": *d.MaxItems}
			if d.MinItems != nil {
				l["minItems"] = *d.MinItems
			}
			one = l
		}
		props[k] = one
	}
	if required == nil {
		required = []string{}
	}
	return compileWithCommon(map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props})
}

func compileWithCommon(schema map[string]any) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	raw, err := files.ReadFile("v1/common.json")
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if err := c.AddResource(Base+"common.json", doc); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(schema)
	own, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if err := c.AddResource(Base+"template-inputs.json", own); err != nil {
		return nil, err
	}
	return c.Compile(Base + "template-inputs.json")
}

// TemplateInputSchema is the MCP inputSchema of a supplier's template tool
// for its card: each slot as its common type, files inline, with its label.
// A card's slots are written in this form.
func (s *Spec) TemplateInputSchema(cardRaw []byte) (json.RawMessage, error) {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return nil, err
	}
	defs, err := commonDefs()
	if err != nil {
		return nil, err
	}
	var author struct {
		Slots struct {
			Properties map[string]map[string]any `json:"properties"`
		} `json:"slots"`
	}
	_ = json.Unmarshal(cardRaw, &author)
	props := map[string]any{}
	for k, d := range c.Slots.Properties {
		own := author.Slots.Properties[k]
		if d.Slot.Type == "Choice" {
			props[k] = map[string]any{"type": "string", "enum": d.Enum, "x-batiyao-slot": own["x-batiyao-slot"]}
			continue
		}
		one := resolve(map[string]any{"$ref": "#/$defs/" + d.Slot.Type}, defs, true).(map[string]any)
		if d.list() {
			l := map[string]any{"type": "array", "items": one}
			for _, kw := range []string{"minItems", "maxItems"} {
				if v, ok := own[kw]; ok {
					l[kw] = v
				}
			}
			one = l
		} else {
			for _, kw := range []string{"minLength", "maxLength", "pattern", "description"} {
				if v, ok := own[kw]; ok {
					one[kw] = v
				}
			}
		}
		one["x-batiyao-slot"] = own["x-batiyao-slot"]
		props[k] = one
	}
	required := c.Slots.Required
	if required == nil {
		required = []string{}
	}
	return json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "required": required, "properties": props})
}

// CheckTemplateTool says whether a supplier's template tool fits its card:
// the card (an engine's, checked), the tool's model is the card's id, and
// its inputSchema is the card's slots: the same inputs, the same required
// ones, the same list caps.
func (s *Spec) CheckTemplateTool(cardRaw []byte, model string, toolSchema json.RawMessage) error {
	if err := s.CheckTemplate(cardRaw); err != nil {
		return err
	}
	c, _ := s.parseCard(cardRaw)
	if c.Author.Type != "engine" {
		return fmt.Errorf(`a template tool's card says author.type "engine" (a supplier's template); this one says %q`, c.Author.Type)
	}
	if model != c.ID {
		return fmt.Errorf("batiyao/model is %q; a template tool's model is its card's id, %s", model, c.ID)
	}
	var got, want struct {
		Properties map[string]map[string]json.RawMessage `json:"properties"`
		Required   []string                              `json:"required"`
	}
	if err := json.Unmarshal(toolSchema, &got); err != nil {
		return fmt.Errorf("inputSchema is not a JSON object: %v", err)
	}
	var whole struct {
		Slots json.RawMessage `json:"slots"`
	}
	_ = json.Unmarshal(cardRaw, &whole)
	_ = json.Unmarshal(whole.Slots, &want)
	for _, k := range sortedSlotKeys(c) {
		p, ok := got.Properties[k]
		if !ok {
			return fmt.Errorf("inputSchema lacks slot %s", k)
		}
		// The constraints are the card's; descriptions may differ.
		for _, kw := range []string{"minLength", "maxLength", "minItems", "maxItems", "enum"} {
			if !sameJSON(p[kw], want.Properties[k][kw]) {
				return fmt.Errorf("inputSchema's %s has %s %s; the card's slot has %s", k, kw, orNone(p[kw]), orNone(want.Properties[k][kw]))
			}
		}
	}
	for k := range got.Properties {
		if _, ok := c.Slots.Properties[k]; !ok && k != "model" {
			return fmt.Errorf("inputSchema has %s, which isn't one of the card's slots", k)
		}
	}
	a, b := slices.Clone(got.Required), slices.Clone(c.Slots.Required)
	sort.Strings(a)
	sort.Strings(b)
	if !slices.Equal(a, b) {
		return fmt.Errorf("inputSchema requires %v; the card's slots require %v", a, b)
	}
	return nil
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(b, &y)
	xb, _ := json.Marshal(x)
	yb, _ := json.Marshal(y)
	return bytes.Equal(xb, yb)
}

func orNone(v json.RawMessage) string {
	if len(v) == 0 {
		return "none"
	}
	return string(v)
}

// TemplateCases are the calls selftest makes to a template tool: with no
// optional slot, with each alone and with all of them (a name-only make
// and a photo-hidden make among them), each list at its fewest and its
// most items, as MCP arguments with sample files inline. Words slots get
// their default in the template's language, a name slot SampleName.
func (s *Spec) TemplateCases(cardRaw []byte) ([]Case, error) {
	if err := s.CheckTemplate(cardRaw); err != nil {
		return nil, err
	}
	c, _ := s.parseCard(cardRaw)
	var optional []string
	for _, k := range sortedSlotKeys(c) {
		if !slices.Contains(c.Slots.Required, k) {
			optional = append(optional, k)
		}
	}
	sets := [][]string{nil}
	for _, o := range optional {
		sets = append(sets, []string{o})
	}
	if len(optional) > 1 {
		sets = append(sets, optional)
	}
	var out []Case
	seen := map[string]bool{}
	for _, set := range sets {
		for _, most := range []bool{false, true} {
			inputs := map[string]any{}
			var lists []string
			for _, k := range sortedSlotKeys(c) {
				if !slices.Contains(c.Slots.Required, k) && !slices.Contains(set, k) {
					continue
				}
				d := c.Slots.Properties[k]
				inputs[k] = c.sampleValue(k, d, most)
				if d.list() {
					lists = append(lists, fmt.Sprintf("%d %s", len(inputs[k].([]any)), k))
				}
			}
			links, _ := json.Marshal(inputs)
			if err := s.CheckTemplateInputs(cardRaw, links); err != nil {
				return nil, fmt.Errorf("sample: %v", err)
			}
			args, err := inlineArgs(inputs, "")
			if err != nil {
				return nil, err
			}
			if seen[string(args)] {
				continue
			}
			seen[string(args)] = true
			name := "no optional slots"
			if len(set) > 0 {
				name = "with " + strings.Join(set, ", ")
			}
			if len(lists) > 0 {
				name += ", " + strings.Join(lists, ", ")
			}
			out = append(out, Case{Name: name, Arguments: args})
		}
	}
	// A look's Choice slots: once more with each other choice (§162.13).
	for _, k := range sortedSlotKeys(c) {
		d := c.Slots.Properties[k]
		for _, ch := range d.Slot.Choices {
			if ch.ID == d.choice(nil, k).ID {
				continue
			}
			inputs := map[string]any{k: ch.ID}
			for _, r := range c.Slots.Required {
				if r != k {
					inputs[r] = c.sampleValue(r, c.Slots.Properties[r], false)
				}
			}
			links, _ := json.Marshal(inputs)
			if err := s.CheckTemplateInputs(cardRaw, links); err != nil {
				return nil, fmt.Errorf("sample: %v", err)
			}
			args, err := inlineArgs(inputs, "")
			if err != nil {
				return nil, err
			}
			out = append(out, Case{Name: "with " + k + " " + ch.ID, Arguments: args})
		}
	}
	return out, nil
}

func (c *card) sampleValue(key string, d slotDef, most bool) any {
	if d.Slot.Type == "Choice" {
		return d.choice(nil, key).ID
	}
	if d.Slot.Type == "Prompt" && !d.list() {
		var words map[string]string
		switch {
		case d.profile() == "profile_name":
			return SampleName
		case json.Unmarshal(d.Slot.Default, &words) == nil && words[c.Language] != "":
			return words[c.Language]
		}
		return "words"
	}
	v := slotSample(d)
	if items, ok := v.([]any); ok {
		n := len(items)
		if most {
			n = *d.MaxItems
		}
		out := make([]any, n)
		for i := range out {
			f := sampleFile(slotSampleType[d.Slot.Type])
			f["name"] = fmt.Sprintf("%s-%d", key, i+1)
			out[i] = f
		}
		return out
	}
	if f, ok := v.(map[string]any); ok {
		f["name"] = key
	}
	return v
}

// CheckTemplateOutput says whether a template tool's converted result is
// what its card promises: one file, of one of the card's types, really of
// that type, and a picture of the card's size. (A video's size and length
// are checked by the engine's selftest, with ffprobe.)
func (s *Spec) CheckTemplateOutput(cardRaw []byte, result json.RawMessage, fs []ResultFile) error {
	if err := s.CheckOutput(TemplateKind, result, fs, nil); err != nil {
		return err
	}
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return err
	}
	var r struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(result, &r) == nil && r.Text != "" {
		return errors.New("a template's result is one file and no text items")
	}
	f := fs[0]
	if !slices.Contains(c.Output.MimeTypes, f.MimeType) {
		return fmt.Errorf("the result is %s; the card's output is %v", f.MimeType, c.Output.MimeTypes)
	}
	if (f.MimeType == "image/png" || f.MimeType == "image/jpeg") && c.Output.Width > 0 {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(f.Data))
		if err != nil {
			return fmt.Errorf("the picture can't be read: %v", err)
		}
		if cfg.Width != c.Output.Width || cfg.Height != c.Output.Height {
			return fmt.Errorf("the picture is %d by %d; the card's output is %d by %d", cfg.Width, cfg.Height, c.Output.Width, c.Output.Height)
		}
	}
	return nil
}

// TemplateMusic is a card's music source: batiyao_library, author_owned
// or none (no sound track at all).
func (s *Spec) TemplateMusic(cardRaw []byte) string {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return ""
	}
	return c.Music.Source
}

// TemplateOutput is a card's promised output: its types, size and, for a
// video, longest length. A look with a step and no layout may give no size
// or length (0): its result has the shape and length that were asked for.
func (s *Spec) TemplateOutput(cardRaw []byte) (mimeTypes []string, width, height, maxSeconds int, err error) {
	c, err := s.parseCard(cardRaw)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	return c.Output.MimeTypes, c.Output.Width, c.Output.Height, c.Output.MaxSeconds, nil
}
