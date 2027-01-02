package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Looks (since 1.15, PLATFORM_REQUIREMENTS §162). A look is a template
// card with one sentence and one AI step: the person picks a finished
// example, fills the blanks of its sentence ("Turn {photo} into {style}")
// and it is made. It is the same card, checker and publishing as any
// template; new are only the sentence (with chips and tiles), Choice
// slots, words mixed with blanks in a step ({"text": "…{slot}…"}) and
// made_from. A look never names a machine or a model: what it needs
// follows from its step's request (Fits).

// Limits on a look's sentence.
const (
	// MaxDrawnChars is the most a Prompt slot a look's layout draws may
	// hold: what a template.render tool takes.
	MaxDrawnChars     = 300
	MaxSentenceChars  = 120 // without the blanks, in Unicode code points
	MaxSentenceBlanks = 4
)

// choice is one choice of a Choice slot.
type choice struct {
	ID      string            `json:"id"`
	Label   map[string]string `json:"label"`
	Phrase  map[string]string `json:"phrase"`
	Value   json.RawMessage   `json:"value"`
	Cover   *plate            `json:"cover"`
	Preview *plate            `json:"preview"`
}

// look says whether a card is a look: it has a sentence.
func (c *card) look() bool { return c.Sentence != nil }

// stepsUse says whether any step takes a slot, directly or as a blank.
func (c *card) stepsUse(key string) bool {
	for _, st := range c.Steps {
		for _, v := range st.Inputs {
			if slices.Contains(slotsIn(v), key) {
				return true
			}
		}
	}
	return false
}

// slotsIn lists the slots a step value takes: {"slot": key}, the blanks of
// {"text": ...}, and those of a list's items.
func slotsIn(v json.RawMessage) []string {
	var list []json.RawMessage
	if json.Unmarshal(v, &list) == nil {
		var out []string
		for _, e := range list {
			out = append(out, slotsIn(e)...)
		}
		return out
	}
	var ref struct {
		Slot string `json:"slot"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(v, &ref)
	if ref.Slot != "" {
		return []string{ref.Slot}
	}
	return keysIn(ref.Text)
}

// textOf is the words of a {"text": ...} step value, else "".
func textOf(v json.RawMessage) string {
	var t struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(v, &t)
	return t.Text
}

// choice is a Choice slot's choice by place in pick, else its default,
// else its first: a choice is never missing.
func (d slotDef) choice(pick map[string]int, key string) choice {
	if i, ok := pick[key]; ok && i < len(d.Slot.Choices) {
		return d.Slot.Choices[i]
	}
	if ch, ok := d.choiceByID(d.defaultChoice()); ok {
		return ch
	}
	return d.Slot.Choices[0]
}

func (d slotDef) choiceByID(id string) (choice, bool) {
	for _, ch := range d.Slot.Choices {
		if ch.ID == id {
			return ch, true
		}
	}
	return choice{}, false
}

// defaultChoice is a Choice slot's default's id, or "".
func (d slotDef) defaultChoice() string {
	var id string
	_ = json.Unmarshal(d.Slot.Default, &id)
	return id
}

// longestChoice is the choice with the longest words for a value.
func (d slotDef) longestChoice() choice {
	best, n := d.Slot.Choices[0], -1
	for _, ch := range d.Slot.Choices {
		var w string
		if json.Unmarshal(ch.Value, &w) == nil && utf8.RuneCountInString(w) > n {
			best, n = ch, utf8.RuneCountInString(w)
		}
	}
	return best
}

// longestWords is the most code points a Prompt slot takes.
func (d slotDef) longestWords() int {
	if d.MaxLength != nil {
		return *d.MaxLength
	}
	return 2000 // common.json's Prompt
}

// machineValue is what a choice sends a step that takes its slot.
func (ch choice) machineValue(key string) (any, error) {
	if len(ch.Value) == 0 {
		return nil, fmt.Errorf("choice %s of slot %s has no value, and a step takes the slot", ch.ID, key)
	}
	var v any
	err := json.Unmarshal(ch.Value, &v)
	return v, err
}

// words is a choice's value inside a step's words.
func (ch choice) words(key string, d slotDef) (string, error) {
	for _, o := range d.Slot.Choices {
		var w string
		if len(o.Value) == 0 || json.Unmarshal(o.Value, &w) != nil {
			return "", fmt.Errorf("slot %s is a blank in the words, so every choice's value is words; %s's isn't", key, o.ID)
		}
	}
	var w string
	_ = json.Unmarshal(ch.Value, &w)
	return w, nil
}

func checkChoiceSlot(key string, d slotDef) error {
	switch {
	case d.list() || d.Type != "string":
		return fmt.Errorf("slot %s is a Choice, so its type is string (one choice's id)", key)
	case len(d.Slot.Choices) < 2:
		return fmt.Errorf("slot %s is a Choice, so it has 2 to 12 choices", key)
	}
	ids := make([]any, len(d.Slot.Choices))
	seen := map[string]bool{}
	for i, ch := range d.Slot.Choices {
		if seen[ch.ID] {
			return fmt.Errorf("slot %s has two choices called %s", key, ch.ID)
		}
		seen[ch.ID] = true
		ids[i] = ch.ID
	}
	if !slices.Equal(d.Enum, ids) {
		list, _ := json.Marshal(ids)
		return fmt.Errorf("slot %s is a Choice, so its enum is its choices' ids in order: %s", key, list)
	}
	if len(d.Slot.Default) > 0 && !seen[d.defaultChoice()] {
		return fmt.Errorf("slot %s: its default is one of its choices' ids", key)
	}
	return nil
}

// checkLook checks what 1.15 adds: only a look has a sentence's company
// (chips, tiles, made_from, Choice slots), and a look's sentence, tiles
// and made_from fit its slots. A look Batiyao offers has one step and no
// fee; a supplier's look is its tool (§162.13).
func (s *Spec) checkLook(c *card) error {
	if !c.look() {
		switch {
		case c.Chips != nil:
			return errors.New("chips are for a look (a card with sentence)")
		case c.Tiles != "":
			return errors.New("tiles are for a look (a card with sentence)")
		case c.MadeFrom != nil:
			return errors.New("made_from is for a look (a card with sentence)")
		}
		for _, key := range sortedSlotKeys(c) {
			if c.Slots.Properties[key].Slot.Type == "Choice" {
				return fmt.Errorf("slot %s: a Choice slot is for a look (a card with sentence)", key)
			}
		}
		return nil
	}
	if c.Author.Type == "batiyao" {
		switch {
		case len(c.Steps) != 1:
			return errors.New(`a look Batiyao offers has one step: "Make it move" after it is another look`)
		case c.FeeMillis != nil && *c.FeeMillis != 0:
			return errors.New("a look Batiyao offers has no fee: people pay the machine's price only")
		}
	}
	chips := map[string]bool{}
	for _, k := range c.Chips {
		if _, ok := c.Slots.Properties[k]; !ok {
			return fmt.Errorf("chips name %s, which isn't a slot", k)
		}
		chips[k] = true
	}
	langs := make([]string, 0, len(c.Sentence))
	for l := range c.Sentence {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, lang := range langs {
		if err := c.checkSentence(lang, chips); err != nil {
			return fmt.Errorf("sentence %s: %v", lang, err)
		}
	}
	if c.Tiles != "" {
		d, ok := c.Slots.Properties[c.Tiles]
		if !ok || d.Slot.Type != "Choice" {
			return fmt.Errorf("tiles names %s, which isn't a Choice slot", c.Tiles)
		}
		for _, ch := range d.Slot.Choices {
			if ch.Cover == nil {
				return fmt.Errorf("slot %s is the tiles, so every choice has a cover; %s has none", c.Tiles, ch.ID)
			}
		}
	}
	keys := make([]string, 0, len(c.MadeFrom))
	for k := range c.MadeFrom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		d, ok := c.Slots.Properties[k]
		if !ok {
			return fmt.Errorf("made_from gives %s, which isn't a slot", k)
		}
		if err := madeFromFits(k, d, c.MadeFrom[k]); err != nil {
			return fmt.Errorf("made_from: %v", err)
		}
	}
	for _, r := range c.Slots.Required {
		d := c.Slots.Properties[r]
		if _, ok := c.MadeFrom[r]; ok || d.Slot.Type == "Choice" || d.hasWordsDefault() {
			continue
		}
		if len(d.Slot.Default) > 0 {
			return fmt.Errorf("made_from has no %s: its default is the person's own (%s), which only the app knows, and Batiyao's test runs make the look from made_from", r, d.Slot.Default)
		}
		return fmt.Errorf("made_from has no %s: Batiyao's test runs make the look from made_from, and the slot is required", r)
	}
	for _, p := range c.lookPlates() {
		switch {
		case c.Author.Type == "engine" && p.p.URL != "":
			return fmt.Errorf("a supplier's look names its %s as a file its tool serves (file, sha256), not a URL", p.role)
		case c.Author.Type != "engine" && p.p.File != "":
			return fmt.Errorf("a look Batiyao hosts gives its %s at Batiyao's URL; file is for a supplier's look", p.role)
		}
	}
	return nil
}

// checkSentence checks one language's sentence: its blanks are slots,
// every slot is a blank exactly once unless it is a chip, no more than
// MaxSentenceBlanks blanks and MaxSentenceChars characters without them,
// and the title, slot labels and choices have this language too, so no
// screen mixes languages.
func (c *card) checkSentence(lang string, chips map[string]bool) error {
	text := c.Sentence[lang]
	blanks := keysIn(text)
	count := map[string]int{}
	for _, k := range blanks {
		if _, ok := c.Slots.Properties[k]; !ok {
			return fmt.Errorf("{%s} isn't a slot", k)
		}
		if chips[k] {
			return fmt.Errorf("%s is a chip, so it isn't in the sentence", k)
		}
		count[k]++
	}
	for _, k := range sortedSlotKeys(c) {
		switch n := count[k]; {
		case n == 0 && !chips[k]:
			return fmt.Errorf("slot %s is neither in it nor in chips", k)
		case n > 1:
			return fmt.Errorf("slot %s is in it %d times; once", k, n)
		}
	}
	if len(blanks) > MaxSentenceBlanks {
		return fmt.Errorf("it has %d blanks; at most %d", len(blanks), MaxSentenceBlanks)
	}
	if n := utf8.RuneCountInString(placeholder.ReplaceAllString(text, "")); n > MaxSentenceChars {
		return fmt.Errorf("it is %d characters without its blanks; at most %d", n, MaxSentenceChars)
	}
	if lang == "en" {
		return nil
	}
	if c.Title[lang] == "" {
		return fmt.Errorf("the title has no %s", lang)
	}
	for _, k := range sortedSlotKeys(c) {
		d := c.Slots.Properties[k]
		if d.Slot.Label[lang] == "" {
			return fmt.Errorf("slot %s's label has no %s", k, lang)
		}
		for _, ch := range d.Slot.Choices {
			if ch.Label[lang] == "" || (ch.Phrase != nil && ch.Phrase[lang] == "") {
				return fmt.Errorf("choice %s of slot %s has no %s", ch.ID, k, lang)
			}
		}
	}
	return nil
}

// madeFromFits checks one made_from value against its slot: a file for a
// file slot (of the slot's kind of file), files for a list of them, words
// for a Prompt, a choice's id for a Choice.
func madeFromFits(key string, d slotDef, raw json.RawMessage) error {
	var words string
	var files []plate
	var one plate
	switch {
	case json.Unmarshal(raw, &words) == nil:
		switch {
		case d.Slot.Type == "Prompt" && !d.list():
			if d.MaxLength != nil && utf8.RuneCountInString(words) > *d.MaxLength {
				return fmt.Errorf("%s's words are longer than the slot's maxLength", key)
			}
			return nil
		case d.Slot.Type == "Choice":
			if _, ok := d.choiceByID(words); !ok {
				return fmt.Errorf("%s is %q, which isn't one of its choices", key, words)
			}
			return nil
		}
		return fmt.Errorf("%s is a %s, so made_from gives a file, not words", key, d.Slot.Type)
	case json.Unmarshal(raw, &files) == nil:
		if !d.list() {
			return fmt.Errorf("%s is one %s, not a list", key, d.Slot.Type)
		}
		if (d.MinItems != nil && len(files) < *d.MinItems) || len(files) > *d.MaxItems {
			return fmt.Errorf("%s has %d files; the slot takes %d to %d", key, len(files), ptrOr(d.MinItems, 1), *d.MaxItems)
		}
	case json.Unmarshal(raw, &one) == nil:
		if d.list() {
			return fmt.Errorf("%s is a list, so made_from gives a list of files", key)
		}
		files = []plate{one}
	}
	family := map[string]string{"ImageRef": "image/", "VideoRef": "video/", "AudioRef": "audio/"}[d.Slot.Type]
	for _, f := range files {
		if family == "" || !strings.HasPrefix(f.MimeType, family) {
			return fmt.Errorf("%s is a %s; made_from gives a %s", key, d.Slot.Type, f.MimeType)
		}
	}
	return nil
}

func ptrOr(p *int, v int) int {
	if p != nil {
		return *p
	}
	return v
}

type rolePlate struct {
	role string
	p    plate
}

// lookPlates are the files a look adds: each choice's cover and preview,
// and the files of made_from, in a fixed order.
func (c *card) lookPlates() []rolePlate {
	var out []rolePlate
	for _, key := range sortedSlotKeys(c) {
		for _, ch := range c.Slots.Properties[key].Slot.Choices {
			if ch.Cover != nil {
				out = append(out, rolePlate{"cover of choice " + key + "/" + ch.ID, *ch.Cover})
			}
			if ch.Preview != nil {
				out = append(out, rolePlate{"preview of choice " + key + "/" + ch.ID, *ch.Preview})
			}
		}
	}
	keys := make([]string, 0, len(c.MadeFrom))
	for k := range c.MadeFrom {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var list []plate
		var one plate
		if json.Unmarshal(c.MadeFrom[k], &list) == nil {
			for i, p := range list {
				out = append(out, rolePlate{fmt.Sprintf("made_from %s %d", k, i+1), p})
			}
		} else if json.Unmarshal(c.MadeFrom[k], &one) == nil && one.MimeType != "" {
			out = append(out, rolePlate{"made_from " + k, one})
		}
	}
	return out
}

// checkLookLayout checks a look's layout (162.9): words are drawn over the
// step's result. A video look draws its step's video as exactly one video
// layer: the lowest, over the whole canvas, with no background. The canvas
// is 720 by 1280 like every video, so the step asks for 9:16 and a fixed
// length, which is the canvas's.
func (s *Spec) checkLookLayout(c *card, l *layout) error {
	var videos []int
	for i, ly := range l.Layers {
		if ly.Type == "video" {
			videos = append(videos, i)
		}
		if ly.Type != "text" {
			continue
		}
		text := ly.Text
		if ly.Replacement != nil {
			text += " " + ly.Replacement.Text
		}
		for _, k := range keysIn(text) {
			d, ok := c.Slots.Properties[k]
			if !ok || d.Slot.Type != "Prompt" {
				continue
			}
			if d.MaxLength == nil || *d.MaxLength > MaxDrawnChars {
				return fmt.Errorf("layer %d draws slot %s, so the slot's maxLength is at most %d: a renderer takes words up to that", i+1, k, MaxDrawnChars)
			}
		}
	}
	if len(videos) == 0 {
		return nil
	}
	ly := l.Layers[videos[0]]
	switch {
	case len(videos) > 1:
		return errors.New("a look's layout has one video layer: its step's video")
	case videos[0] != 0:
		return errors.New("a look's video layer is the lowest layer (the first)")
	case l.Background != nil:
		return errors.New("a look with a video layer has no background: the video is the whole canvas")
	case ly.Source == nil || ly.Source.Step == "" || len(c.Steps) == 0 || ly.Source.Step != c.Steps[0].ID:
		return errors.New("a look's video layer shows its step's result")
	case ly.Box != box{0, 0, 1, 1}:
		return errors.New("a look's video layer covers the whole canvas")
	case l.Canvas.DurationMS == nil:
		return errors.New("a look's video layer needs a video canvas")
	}
	st := c.Steps[0]
	d, err := s.MCPKind(st.Kind)
	if err != nil {
		return err
	}
	var kind struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(d.InputSchema, &kind)
	if _, has := kind.Properties["aspect_ratio"]; has {
		var ratio string
		if json.Unmarshal(st.Inputs["aspect_ratio"], &ratio) != nil || ratio != "9:16" {
			return fmt.Errorf("the canvas is 720 by 1280, so step %s asks for aspect_ratio \"9:16\"", st.ID)
		}
	}
	var secs int
	if json.Unmarshal(st.Inputs["duration_s"], &secs) != nil || secs*1000 != *l.Canvas.DurationMS {
		return fmt.Errorf("step %s asks for a fixed duration_s, the canvas's duration_ms (%d ms)", st.ID, *l.Canvas.DurationMS)
	}
	return nil
}

// SlotError is a look's filled-in slot that doesn't fit its card.
type SlotError struct {
	Slot    string
	Problem string
}

func (e *SlotError) Error() string { return "slot " + e.Slot + ": " + e.Problem }

// LookPrompt is a look's prompt with its blanks, for "See or change the
// full words": its step's prompt input, as fixed words with blanks or
// plain words; "" if the step takes its prompt straight from a slot.
func (s *Spec) LookPrompt(cardRaw []byte) (string, error) {
	c, err := s.parseLook(cardRaw)
	if err != nil {
		return "", err
	}
	v := c.Steps[0].Inputs["prompt"]
	if t := textOf(v); t != "" {
		return t, nil
	}
	var plain string
	_ = json.Unmarshal(v, &plain)
	return plain, nil
}

// LookRequest turns a look, its filled-in slots (a JSON object; files as
// Batiyao links, a Choice as its choice's id) and the person's changed
// words, if any, into its step's request ({"kind", "spec", "inputs"}):
// what Batiyao sends for make, works out for ready and runs for its test
// runs. A Choice slot left out is its default (else its first); words
// with blanks are filled in one pass. words, when not "", replaces the
// filled-in prompt and nothing else, as the person wrote it. A slot that
// doesn't fit is a *SlotError naming it.
func (s *Spec) LookRequest(cardRaw []byte, slots json.RawMessage, words string) (json.RawMessage, error) {
	c, err := s.parseLook(cardRaw)
	if err != nil {
		return nil, err
	}
	return s.lookRequest(c, slots, words)
}

// checkMadeFromRequest makes a look's request from its made_from, as
// Batiyao's test runs do, each file as its url and mime_type: a look that
// passes the checker makes a valid request from its own example.
func (s *Spec) checkMadeFromRequest(c *card) error {
	if len(c.Steps) != 1 {
		return nil
	}
	slots := map[string]any{}
	for k, raw := range c.MadeFrom {
		var one plate
		var list []plate
		var words string
		switch {
		case json.Unmarshal(raw, &list) == nil:
			files := make([]map[string]string, len(list))
			for i, p := range list {
				files[i] = map[string]string{"url": p.URL, "mime_type": p.MimeType}
			}
			slots[k] = files
		case json.Unmarshal(raw, &words) == nil:
			slots[k] = words
		case json.Unmarshal(raw, &one) == nil:
			slots[k] = map[string]string{"url": one.URL, "mime_type": one.MimeType}
		}
	}
	b, _ := json.Marshal(slots)
	if _, err := s.lookRequest(c, b, ""); err != nil {
		return fmt.Errorf("made_from doesn't make a request, as Batiyao's test runs would: %v", err)
	}
	return nil
}

func (s *Spec) lookRequest(c *card, slots json.RawMessage, words string) (json.RawMessage, error) {
	sch, err := s.inputsSchema(c, c.raw, []string{})
	if err != nil {
		return nil, err
	}
	given, err := givenSlots(c, sch, slots, "look")
	if err != nil {
		return nil, err
	}
	st := c.Steps[0]
	src := filler{c: c, given: given}
	inputs := map[string]any{}
	for name, v := range st.Inputs {
		val, _, ok, err := c.resolve(v, src, nil)
		if err != nil {
			return nil, err
		}
		if ok {
			inputs[name] = val
		}
	}
	if words != "" {
		if _, ok := st.Inputs["prompt"]; !ok {
			return nil, fmt.Errorf("step %s takes no prompt to change", st.ID)
		}
		inputs["prompt"] = words
	}
	if st.Model != "" {
		inputs["model"] = st.Model
	}
	req, _ := json.Marshal(map[string]any{"kind": st.Kind, "spec": Version, "inputs": inputs})
	if err := s.CheckRequest(req); err != nil {
		return nil, fmt.Errorf("the request: %v", err)
	}
	if err := s.checkUsualTexts(st.Kind, inputs); err != nil {
		return nil, fmt.Errorf("the request: %v", err)
	}
	return req, nil
}

// givenSlots reads what the person filled in and checks each slot of it
// against the card (sch: inputsSchema with nothing required). what is the
// card's name in the errors: a look, or a plan (1.24).
func givenSlots(c *card, sch *jsonschema.Schema, slots json.RawMessage, what string) (map[string]json.RawMessage, error) {
	var given map[string]json.RawMessage
	if len(slots) > 0 {
		if err := json.Unmarshal(slots, &given); err != nil {
			return nil, fmt.Errorf("slots aren't a JSON object: %v", err)
		}
	}
	for _, k := range sortedKeys(given) {
		if _, ok := c.Slots.Properties[k]; !ok {
			return nil, &SlotError{k, "isn't one of the " + what + "'s slots"}
		}
	}
	for _, k := range sortedSlotKeys(c) {
		raw, ok := given[k]
		if !ok || string(raw) == "null" {
			d := c.Slots.Properties[k]
			if slices.Contains(c.Slots.Required, k) && d.Slot.Type != "Choice" && !d.hasWordsDefault() {
				return nil, &SlotError{k, "is required"}
			}
			continue
		}
		one, _ := json.Marshal(map[string]json.RawMessage{k: raw})
		if err := validate(sch, one); err != nil {
			return nil, &SlotError{k, err.Error()}
		}
	}
	return given, nil
}

// parseLook reads a card that is a look with a step, checked.
func (s *Spec) parseLook(cardRaw []byte) (*card, error) {
	if err := s.CheckTemplate(cardRaw); err != nil {
		return nil, err
	}
	c, _ := s.parseCard(cardRaw)
	switch {
	case !c.look():
		return nil, errors.New("the card isn't a look (it has no sentence)")
	case len(c.Steps) != 1:
		return nil, errors.New("the look has no step of Batiyao's: a supplier's look is its own tool")
	}
	return c, nil
}

// hasWordsDefault says whether a Prompt slot has words of its own for a
// default (profile_name is the person's, which only the app knows).
func (d slotDef) hasWordsDefault() bool {
	var words map[string]string
	return d.Slot.Type == "Prompt" && json.Unmarshal(d.Slot.Default, &words) == nil && len(words) > 0
}

// filler gives a look's step the person's slot values (LookRequest).
type filler struct {
	c     *card
	given map[string]json.RawMessage
}

func (f filler) chosen(key string, d slotDef) choice {
	var id string
	if raw, ok := f.given[key]; ok {
		_ = json.Unmarshal(raw, &id)
	}
	if ch, ok := d.choiceByID(id); ok {
		return ch
	}
	return d.choice(nil, key)
}

// defaultWords is a Prompt slot's own default in the look's language,
// else in English, else in any.
func (f filler) defaultWords(d slotDef) string {
	var words map[string]string
	_ = json.Unmarshal(d.Slot.Default, &words)
	for _, l := range []string{f.c.Language, "en"} {
		if w := words[l]; w != "" {
			return w
		}
	}
	keys := make([]string, 0, len(words))
	for l := range words {
		keys = append(keys, l)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return words[keys[0]]
	}
	return ""
}

func (f filler) value(key string, d slotDef) (any, bool, error) {
	if d.Slot.Type == "Choice" {
		v, err := f.chosen(key, d).machineValue(key)
		return v, err == nil, err
	}
	raw, ok := f.given[key]
	if !ok || string(raw) == "null" {
		if d.hasWordsDefault() {
			return f.defaultWords(d), true, nil
		}
		return nil, false, nil
	}
	var v any
	err := json.Unmarshal(raw, &v)
	return v, err == nil, err
}

func (f filler) words(key string, d slotDef) (string, error) {
	if d.Slot.Type == "Choice" {
		return f.chosen(key, d).words(key, d)
	}
	var w string
	if raw, ok := f.given[key]; ok && json.Unmarshal(raw, &w) == nil {
		return w, nil
	}
	if d.hasWordsDefault() {
		return f.defaultWords(d), nil
	}
	return "", &SlotError{key, "is a blank in the words, so it is needed"}
}
