package plugin

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/batiyao-app/AI-Engine/spec"
)

// A plugin is the same on a phone and on a computer: the same manifest, the
// same tools. A tool that does what one of Batiyao's capabilities asks says
// so in its _meta (batiyao/kind, batiyao/model, batiyao/host and
// batiyao/languages, as in docs/MCP-INTERFACE.md section 2); phones ignore
// that. The engine offers it with the capability's own inputs, and this file
// turns those into the tool's and its answer into the capability's.

// Tool is one of a plugin's tools, as its manifest says it.
type Tool struct {
	Name string
	Kind // what it is marked with; its Kind is "" when it isn't
	// Languages it serves, when it is limited to some.
	Languages []string
	// Unknown is the capability it is marked with when this engine doesn't
	// know it: a newer one may.
	Unknown string

	// Reads and Deletes are its readOnlyHint and destructiveHint.
	Reads, Deletes bool

	raw         json.RawMessage // as the manifest has it
	description string
	props       map[string]prop
	serves      json.RawMessage            // the inputSchema it is offered with
	says        map[string]json.RawMessage // its _meta batiyao/time, longest_s and context, as written
	kind        *capability
}

// Does says what a tool does to the person's things: "reads", "changes" or
// "deletes".
func (t *Tool) Does() string {
	switch {
	case t.Deletes:
		return "deletes"
	case t.Reads:
		return "reads"
	}
	return "changes"
}

// Description is the tool's own, for the person.
func (t *Tool) Description() string { return clip(line(t.description), 300) }

// prop is what is read of one property in a tool's inputSchema.
type prop struct {
	Type             any      `json:"type"`
	ContentEncoding  string   `json:"contentEncoding"`
	Description      string   `json:"description"`
	Enum             []any    `json:"enum"`
	Minimum          *float64 `json:"minimum"`
	Maximum          *float64 `json:"maximum"`
	ExclusiveMinimum *float64 `json:"exclusiveMinimum"`
	ExclusiveMaximum *float64 `json:"exclusiveMaximum"`
	MinLength        *int     `json:"minLength"`
	MaxLength        *int     `json:"maxLength"`
	MinItems         *int     `json:"minItems"`
	MaxItems         *int     `json:"maxItems"`
	Items            *prop    `json:"items"`
	Default          any      `json:"default"`

	Properties map[string]json.RawMessage `json:"properties"`
	Narrowable bool                       `json:"x-batiyao-narrowable"`
	Longest    int                        `json:"x-batiyao-longest"`
}

func (p prop) is(t string) bool {
	switch v := p.Type.(type) {
	case string:
		return v == t || t == "integer" && v == "number"
	case []any:
		return slices.ContainsFunc(v, func(x any) bool { return x == t || t == "integer" && x == "number" })
	}
	return false
}

// inline says whether p is a file as the engine gets it: {data, mime_type}.
func (p prop) inline() bool {
	var d prop
	return json.Unmarshal(p.Properties["data"], &d) == nil && d.ContentEncoding == "base64"
}

// fits says whether a value is one this property takes.
func (p prop) fits(v any) bool {
	if p.Enum != nil && !slices.ContainsFunc(p.Enum, func(e any) bool { return fmt.Sprint(e) == fmt.Sprint(v) }) {
		return false
	}
	switch x := v.(type) {
	case string:
		n := len([]rune(x))
		return p.is("string") && (p.MinLength == nil || n >= *p.MinLength) && (p.MaxLength == nil || n <= *p.MaxLength)
	case bool:
		return p.is("boolean")
	case float64:
		return (p.is("number") || p.is("integer") && x == float64(int64(x))) &&
			(p.Minimum == nil || x >= *p.Minimum) && (p.Maximum == nil || x <= *p.Maximum) &&
			(p.ExclusiveMinimum == nil || x > *p.ExclusiveMinimum) && (p.ExclusiveMaximum == nil || x < *p.ExclusiveMaximum)
	case []any:
		return p.is("array") && (p.MinItems == nil || len(x) >= *p.MinItems) && (p.MaxItems == nil || len(x) <= *p.MaxItems) &&
			!slices.ContainsFunc(x, func(i any) bool { return p.Items != nil && !p.Items.fits(i) })
	}
	return false
}

// input is one of a capability's inputs.
type input struct {
	prop
	file, files bool // a file, or a list of them
	required    bool
	optional    bool // sent only to tools that list it
}

// names are the properties a tool takes this input under: its own name, or
// for a list of files image, image_2, image_3 and so on.
func (i input) names(name string) []string {
	if !i.files {
		return []string{name}
	}
	one, most := strings.TrimSuffix(name, "s"), 1
	if i.MaxItems != nil {
		most = *i.MaxItems
	}
	out := []string{one}
	for n := 2; n <= most; n++ {
		out = append(out, fmt.Sprintf("%s_%d", one, n))
	}
	return out
}

// capability is one of Batiyao's kinds, as a plugin's tool meets it.
type capability struct {
	name   string
	inputs map[string]input
	order  []string
	schema map[string]any
	out    spec.Output
}

// toolSpec is the engine's Tool Spec, read once.
var toolSpec = sync.OnceValues(spec.Load)

var capabilities = sync.OnceValues(func() (map[string]*capability, error) {
	s, err := toolSpec()
	if err != nil {
		return nil, err
	}
	all := map[string]*capability{}
	for _, k := range s.Kinds() {
		if strings.HasPrefix(k.Kind, "template") {
			continue // these come from the Batiyao app, not plugins
		}
		d, err := s.MCPKind(k.Kind)
		if err != nil {
			return nil, err
		}
		var in struct {
			Properties map[string]prop `json:"properties"`
			Required   []string        `json:"required"`
		}
		c := &capability{name: k.Kind, inputs: map[string]input{}, out: d.Output}
		if err := errors.Join(json.Unmarshal(d.InputSchema, &in), json.Unmarshal(d.InputSchema, &c.schema)); err != nil {
			return nil, err
		}
		for n, p := range in.Properties {
			c.inputs[n] = input{prop: p, file: p.inline(), files: p.Items != nil && p.Items.inline(),
				required: slices.Contains(in.Required, n), optional: slices.Contains(d.OptionalInputs, n)}
			c.order = append(c.order, n)
		}
		slices.Sort(c.order)
		all[k.Kind] = c
	}
	return all, nil
})

// What a person reads about a tool before agreeing to it is only what these
// allow: nothing in it can pass for something else on the page.
var (
	toolRe    = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,128}$`)
	kindRe    = regexp.MustCompile(`^[a-z]{1,30}\.[a-z_]{1,30}$`)
	modelRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\-]{1,79}$`)
	hostingRe = regexp.MustCompile(`^(local|remote|external:[A-Za-z0-9._\-]{1,64})$`)

	// The page's tool rules 2 and 5: a property named for a kind of file, a
	// tool that makes something, and a size said in words.
	fileNameRe = regexp.MustCompile(`^(image|video|audio|file|photo|picture|document|pdf)s?$|_file$`)
	makerRe    = regexp.MustCompile(`^(create|make|generate|add|upload)_`)
	sizeRe     = regexp.MustCompile(`(?i)\d\s*(KB|MB|GB)`)
	linkRe     = regexp.MustCompile(`_(path|url|uri|link)$`)
)

// readTools checks the manifest's tools by the plugin page's rules, and the
// marked ones by the standard's too. An error is the first rule broken.
func (m *Manifest) readTools(list []json.RawMessage) error {
	for _, raw := range list {
		var t struct {
			Name        string          `json:"name"`
			Description *string         `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
			Annotations struct {
				ReadOnly    *bool `json:"readOnlyHint"`
				Destructive *bool `json:"destructiveHint"`
			} `json:"annotations"`
			OutputSchema struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"outputSchema"`
			Meta map[string]json.RawMessage `json:"_meta"`
		}
		var schema struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		_ = json.Unmarshal(raw, &t)
		switch {
		case !toolRe.MatchString(t.Name):
			return errors.New("every tool has a name of letters, digits, _ . and -")
		case slices.ContainsFunc(m.Tools, func(o Tool) bool { return o.Name == t.Name }):
			return fmt.Errorf("two tools are called %s", t.Name)
		case t.Description == nil:
			return fmt.Errorf("the tool %s has no description", t.Name)
		case json.Unmarshal(t.InputSchema, &schema) != nil || schema.Type != "object":
			return fmt.Errorf("the tool %s needs an inputSchema of type object", t.Name)
		case t.Annotations.ReadOnly == nil || t.Annotations.Destructive == nil:
			return fmt.Errorf("the tool %s needs annotations.readOnlyHint and destructiveHint", t.Name)
		}
		o := Tool{Name: t.Name, Reads: *t.Annotations.ReadOnly, Deletes: *t.Annotations.Destructive, raw: raw, description: clip(Clean(*t.Description), 2000), props: map[string]prop{}}
		for k, v := range schema.Properties {
			var p prop
			_ = json.Unmarshal(v, &p) // what can't be read takes nothing
			o.props[k] = p
		}
		if err := toolRules(o, schema.Required, t.OutputSchema.Properties); err != nil {
			return err
		}
		if err := m.mark(&o, t.Meta, schema.Required); err != nil {
			return fmt.Errorf("the tool %s %w", t.Name, err)
		}
		m.Tools = append(m.Tools, o)
	}
	return nil
}

// toolRules are the plugin page's rules 2, 3 and 5, the same on phones.
func toolRules(t Tool, required []string, makes map[string]json.RawMessage) error {
	said := func(raw json.RawMessage) bool { s := string(raw); return s != "" && s != "null" && s != "false" }
	names := make([]string, 0, len(t.props))
	for k := range t.props {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		p := t.props[k]
		file := p.ContentEncoding == "base64" || p.is("object") && said(p.Properties["download_url"]) && said(p.Properties["file_id"])
		if !file {
			if fileNameRe.MatchString(k) {
				return fmt.Errorf(`the tool %s takes %q some other way than a file: "contentEncoding": "base64", or a {download_url, file_id} object, not a link (tool rule 2)`, t.Name, k)
			}
			continue
		}
		if !sizeRe.MatchString(p.Description) {
			return fmt.Errorf(`the tool %s doesn't say the kinds %q takes and the largest size, like "at most 8 MB" (tool rule 2)`, t.Name, k)
		}
		kind := strings.TrimSuffix(strings.TrimSuffix(k, "_file"), "s")
		for _, o := range names {
			if o != k && strings.HasPrefix(o, kind) && linkRe.MatchString(o) {
				return fmt.Errorf("the tool %s has %q beside %q: what already exists is taken as %q, never by path or link (tool rule 3)", t.Name, o, k, kind+"_id")
			}
		}
		for _, r := range []string{k, kind + "_id"} {
			if slices.Contains(required, r) {
				return fmt.Errorf("the tool %s requires %q, but the file or its id is enough (tool rule 3)", t.Name, r)
			}
		}
	}
	if makerRe.MatchString(t.Name) {
		for k := range makes {
			if strings.HasSuffix(k, "_id") {
				return nil
			}
		}
		return fmt.Errorf("the tool %s makes something, so it declares an outputSchema with its <kind>_id (tool rule 5)", t.Name)
	}
	return nil
}

// mark reads what a tool is marked with, and checks that it can be asked
// for that. A person sees the same words from the engine and the simulator.
func (m *Manifest) mark(t *Tool, meta map[string]json.RawMessage, required []string) error {
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(meta["batiyao/"+k], &s)
		return strings.TrimSpace(s)
	}
	if len(meta["batiyao/kind"]) == 0 {
		return nil
	}
	k := Kind{Kind: str("kind"), Model: str("model"), Host: str("host"), Tool: t.Name}
	provider, external := strings.CutPrefix(k.Host, "external:")
	switch {
	case strings.HasPrefix(k.Kind, "template"):
		return errors.New("is marked as a template: those come from the Batiyao app, not plugins")
	case !kindRe.MatchString(k.Kind):
		return errors.New("has a _meta batiyao/kind that isn't a capability")
	case !modelRe.MatchString(k.Model):
		return errors.New("needs a _meta batiyao/model that names the model: letters, digits, . _ : / -, 2 to 80 characters")
	case k.Host == "" && len(m.Hosts) > 0:
		return fmt.Errorf("needs a _meta batiyao/host: the plugin contacts %s, so say remote or external:<provider>", bare(m.Hosts[0].Origin))
	case k.Host != "" && !hostingRe.MatchString(k.Host):
		return errors.New("has a _meta batiyao/host that isn't local, remote or external:<provider>")
	case k.Host == "local" && len(m.Hosts) > 0:
		return fmt.Errorf("says it runs on this computer (batiyao/host local), and the plugin contacts %s", bare(m.Hosts[0].Origin))
	case external && !strings.HasPrefix(k.Model, provider+"/"):
		return fmt.Errorf("needs the provider in its _meta batiyao/model too: %s/%s", provider, clip(k.Model, 60))
	}
	if k.Host == "" {
		k.Host = "local"
	}
	if raw := meta[spec.LanguagesMeta]; len(raw) > 0 {
		list, err := spec.Languages(raw)
		if err != nil {
			return errors.New("has a _meta batiyao/languages that " + err.Error())
		}
		if t.Languages = list; len(list) == 0 {
			return errors.New(`has a _meta batiyao/languages without a language in it: leave it out, or list them, like ["hi", "my"]`)
		}
	}
	all, err := capabilities()
	if err != nil {
		return err
	}
	// How long it takes, the longest sound or video it takes (Tool Spec
	// 1.19) and how much its model reads at once (1.23) go on as written:
	// Batiyao says when one can't be read.
	for _, name := range []string{spec.TimeMeta, spec.LongestMeta, spec.ContextMeta} {
		if raw := meta[name]; len(raw) > 0 && len(raw) <= 1000 {
			if t.says == nil {
				t.says = map[string]json.RawMessage{}
			}
			t.says[name] = raw
		}
	}
	c := all[k.Kind]
	if c == nil {
		t.Unknown = k.Kind
		return nil
	}
	schema, props := map[string]any{}, map[string]any{}
	for key, v := range c.schema {
		schema[key] = v
	}
	for key, v := range c.schema["properties"].(map[string]any) {
		props[key] = v
	}
	schema["properties"] = props
	always := []string{} // what every call of this tool has
	for _, name := range c.order {
		in := c.inputs[name]
		takes := in.names(name)
		p, listed := t.props[takes[0]]
		if !listed {
			switch {
			case in.required:
				return fmt.Errorf("is marked %s, so its inputSchema needs %s", k.Kind, takes[0])
			case in.optional:
				delete(props, name)
			}
			continue
		}
		edited := func() map[string]any {
			o := map[string]any{}
			for key, v := range props[name].(map[string]any) {
				o[key] = v
			}
			props[name] = o
			return o
		}
		switch {
		case in.file || in.files:
			most := 0
			for _, n := range takes {
				q, ok := t.props[n]
				if !ok {
					break
				}
				if !q.is("string") || q.ContentEncoding != "base64" {
					return fmt.Errorf(`is marked %s, so %s is a file: a string with "contentEncoding": "base64"`, k.Kind, n)
				}
				most++
			}
			if in.files && in.optional && most < len(takes) {
				edited()["maxItems"] = most
			}
			continue // never one it may require (tool rule 3)
		case in.is("array"):
			if !p.is("array") || p.Items == nil || !p.Items.is("string") {
				return fmt.Errorf("is marked %s, so %s is a list of strings", k.Kind, name)
			}
		default:
			for _, ty := range []string{"string", "boolean", "integer", "number"} {
				// A whole number may be asked of either; a fraction only of number.
				if in.Type == ty && !p.is(ty) {
					return fmt.Errorf("is marked %s, so %s is a%s %s", k.Kind, name, map[bool]string{true: "n"}[ty == "integer"], ty)
				}
			}
		}
		if in.Default != nil && !p.fits(in.Default) {
			return fmt.Errorf("is marked %s, so %s takes %v: a request without one means that", k.Kind, name, in.Default)
		}
		if in.Narrowable && p.Enum != nil {
			keep := []any{}
			for _, v := range in.Enum {
				if p.fits(v) {
					keep = append(keep, v)
				}
			}
			if len(keep) == 0 {
				return fmt.Errorf("is marked %s, and its %s takes none of the values that has", k.Kind, name)
			}
			edited()["enum"] = keep
		}
		if in.Longest > 0 && p.MaxLength != nil {
			// What it says it takes (Tool Spec 1.18), as any tool does.
			edited()["maxLength"] = min(*p.MaxLength, in.Longest)
		}
		if in.required || in.Default != nil {
			always = append(always, name)
		}
	}
	for _, r := range required {
		if !slices.Contains(always, r) {
			return fmt.Errorf("is marked %s and requires %s, which a request doesn't always have", k.Kind, clip(r, 60))
		}
	}
	if t.serves, err = json.Marshal(schema); err != nil {
		return err
	}
	s, err := toolSpec()
	if err != nil {
		return err
	}
	if err := s.CheckToolSchema(k.Kind, t.serves); err != nil {
		return fmt.Errorf("is marked %s: %w", k.Kind, err)
	}
	t.Kind, t.kind = k, c
	return nil
}

// Kinds are what the plugin offers Batiyao from a computer, by its manifest.
func (m *Manifest) Kinds() []Kind {
	out := []Kind{}
	for _, t := range m.Tools {
		if t.kind != nil {
			out = append(out, t.Kind)
		}
	}
	slices.SortFunc(out, func(a, b Kind) int {
		return strings.Compare(a.Kind+"\x00"+a.Model+"\x00"+a.Tool, b.Kind+"\x00"+b.Model+"\x00"+b.Tool)
	})
	return out
}

// Tool is the one of that name, or nil.
func (m *Manifest) Tool(name string) *Tool {
	for i := range m.Tools {
		if m.Tools[i].Name == name {
			return &m.Tools[i]
		}
	}
	return nil
}

// offer is the tool as the engine enrols it: the capability's own inputs.
func (t *Tool) offer() json.RawMessage {
	meta := map[string]any{"batiyao/kind": t.Kind.Kind, "batiyao/model": t.Model, "batiyao/host": t.Host}
	if len(t.Languages) > 0 {
		meta[spec.LanguagesMeta] = t.Languages
	}
	for k, v := range t.says {
		meta[k] = v
	}
	b, _ := json.Marshal(map[string]any{"name": t.Name, "description": t.description, "inputSchema": t.serves, "_meta": meta})
	return b
}

// refusal is why a request doesn't go to the plugin.
type refusal struct{ code, text string }

func (r *refusal) Error() string { return r.code + ": " + r.text }

// arguments turns a request's inputs into the tool's. What the tool doesn't
// list is said at the end of its prompt where words can say it (words.go).
// What it can't take is refused, never left out in silence, but for a value
// that means the same as none and what leftOut names.
func (t *Tool) arguments(raw json.RawMessage, maxFile int) (map[string]any, error) {
	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &refusal{"INVALID_INPUT", "The request isn't valid."}
	}
	args, words := map[string]any{}, []string{}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		say, err := t.take(args, name, in[name], maxFile)
		if err != nil {
			return nil, err
		}
		if say != "" {
			words = append(words, say)
		}
	}
	if len(words) > 0 {
		to := t.prompt()
		text, _ := args[to].(string)
		if text = strings.TrimSpace(strings.TrimSpace(text) + "\n\n" + strings.Join(words, " ")); !t.props[to].fits(text) {
			return nil, &refusal{"UNSUPPORTED", "This plugin doesn't take a " + to + " that long."}
		}
		args[to] = text
	}
	// A request without one means the capability's default, which needn't be
	// the tool's own.
	for name, c := range t.kind.inputs {
		if _, ok := in[name]; !ok && c.Default != nil {
			if _, listed := t.props[name]; listed {
				args[name] = c.Default
			}
		}
	}
	return args, nil
}

// prompt is the input that says in words what is wanted, or "".
func (t *Tool) prompt() string {
	for _, name := range []string{"prompt", "instruction"} {
		if _, ok := t.props[name]; ok && t.kind.inputs[name].is("string") {
			return name
		}
	}
	return ""
}

// take puts one input of a request in the tool's args, or gives the words
// for it at the end of the prompt.
func (t *Tool) take(args map[string]any, name string, raw json.RawMessage, maxFile int) (words string, err error) {
	c, ok := t.kind.inputs[name]
	if !ok {
		return "", &refusal{"INVALID_INPUT", fmt.Sprintf("%s has no input called %s.", t.Kind.Kind, clip(name, 60))}
	}
	file := func(raw json.RawMessage, to string) error {
		var f struct {
			Data string `json:"data"`
		}
		if json.Unmarshal(raw, &f) != nil || f.Data == "" {
			return &refusal{"INVALID_INPUT", "A file in the request can't be read."}
		}
		if base64.StdEncoding.DecodedLen(len(f.Data))-strings.Count(f.Data[max(0, len(f.Data)-2):], "=") > maxFile {
			return &refusal{"TOO_LARGE", fmt.Sprintf("A plugin takes files of at most %d MB.", maxFile>>20)}
		}
		args[to] = f.Data
		return nil
	}
	no := &refusal{"UNSUPPORTED", "This plugin doesn't take " + name + "."}
	takes := c.names(name)
	p, listed := t.props[takes[0]]
	switch {
	case c.files:
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil {
			return "", &refusal{"INVALID_INPUT", name + " isn't a list."}
		}
		for i, f := range list {
			if i >= len(takes) {
				return "", &refusal{"INVALID_INPUT", "Too many " + name + "."}
			}
			if _, ok := t.props[takes[i]]; !ok {
				if i > 0 {
					no.text = fmt.Sprintf("This plugin takes at most %d of %s.", i, name)
				}
				return "", no
			}
			if err := file(f, takes[i]); err != nil {
				return "", err
			}
		}
		return "", nil
	case c.file && listed:
		return "", file(raw, name)
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return "", &refusal{"INVALID_INPUT", name + " can't be read."}
	}
	switch {
	case listed && p.fits(v):
		args[name] = v
	case name == "seed", !listed && c.Default != nil && fmt.Sprint(v) == fmt.Sprint(c.Default), !listed && leftOut(t.Kind.Kind, name, v):
	case listed && c.Narrowable:
		return "", &refusal{"INVALID_INPUT", "This plugin doesn't take that " + name + "."}
	case listed:
		no.text = "This plugin doesn't take that " + name + "."
		return "", no
	default:
		if words = inWords(t.Kind.Kind, name, v); words == "" || t.prompt() == "" {
			return "", no
		}
	}
	return words, nil
}

// TooMany says which files a request has more of than this tool takes, in
// words, or "". The capability's own most is what Batiyao may send; this tool
// refuses those, and Batiyao asks another.
func (t *Tool) TooMany(raw json.RawMessage) string {
	var in map[string]json.RawMessage
	if t.kind == nil || json.Unmarshal(raw, &in) != nil {
		return ""
	}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		var list []json.RawMessage
		c := t.kind.inputs[name]
		if !c.files || json.Unmarshal(in[name], &list) != nil {
			continue
		}
		most := 0
		for _, n := range c.names(name) {
			if _, ok := t.props[n]; !ok {
				break
			}
			most++
		}
		if most > 0 && len(list) > most {
			return fmt.Sprintf("the plugin takes at most %d of %s", most, name)
		}
	}
	return ""
}

// Fit is a sample request without the inputs this tool would refuse it for,
// and their names: a test asks a tool only for what it offers.
func (t *Tool) Fit(raw json.RawMessage) (json.RawMessage, []string) {
	var in map[string]json.RawMessage
	if t.kind == nil || json.Unmarshal(raw, &in) != nil {
		return raw, nil
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(in)) {
		if c, ok := t.kind.inputs[name]; ok && !c.required {
			if _, err := t.take(map[string]any{}, name, in[name], limits().File); err != nil {
				out = append(out, name)
				delete(in, name)
			}
		}
	}
	if len(out) == 0 {
		return raw, nil
	}
	b, _ := json.Marshal(in)
	return b, out
}

// result turns the tool's finished answer into the capability's: its words,
// or its files alone. res is from finish: its items are as the plugin wrote
// them, or a map for each file it handed over, which can be a large one.
func (t *Tool) result(res map[string]any) map[string]any {
	if res["isError"] == true {
		return res // the engine's own words
	}
	part := func(k string) (m map[string]json.RawMessage) {
		raw, _ := res[k].(json.RawMessage)
		_ = json.Unmarshal(raw, &m)
		return m
	}
	failed, structured := false, part("structuredContent")
	if raw, ok := res["isError"].(json.RawMessage); ok {
		_ = json.Unmarshal(raw, &failed)
	}
	items, ok := res["content"].([]any)
	if raw, is := res["content"].(json.RawMessage); is && !ok {
		var list []json.RawMessage
		_ = json.Unmarshal(raw, &list)
		for _, x := range list {
			items = append(items, x)
		}
	}
	type item struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		MimeType string `json:"mimeType"`
		Resource struct {
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"resource"`
	}
	texts := []string{}
	files, right := []any{}, []any{}
	for _, x := range items {
		var c item
		switch v := x.(type) {
		case json.RawMessage:
			_ = json.Unmarshal(v, &c)
		case map[string]any:
			c.Type, _ = v["type"].(string)
			c.Text, _ = v["text"].(string)
			c.MimeType, _ = v["mimeType"].(string)
			if f, ok := v["resource"].(map[string]any); ok {
				c.Resource.MimeType, _ = f["mimeType"].(string)
				c.Resource.Blob, _ = f["blob"].(string)
			}
		}
		mime := c.MimeType
		switch {
		case c.Type == "text":
			texts = append(texts, c.Text)
			continue
		case c.Type == "resource" && c.Resource.Blob == "":
			if c.Resource.Text != "" {
				texts = append(texts, c.Resource.Text)
			}
			continue
		case c.Type == "resource":
			mime = c.Resource.MimeType
		case c.Type != "image" && c.Type != "audio":
			continue
		}
		files = append(files, x)
		if slices.Contains(t.kind.out.MimeTypes, mime) {
			right = append(right, x)
		}
	}
	words := strings.TrimSpace(strings.Join(texts, "\n"))
	if failed {
		var code, message string
		_ = json.Unmarshal(structured["code"], &code)
		_ = json.Unmarshal(structured["message"], &message)
		if !slices.Contains(ErrorCodes, code) {
			code = "INTERNAL"
		}
		if message == "" {
			message = words
		}
		return fail(code, clip(message, 2000))
	}
	out := map[string]any{}
	if v, ok := part("_meta")["batiyao/model"]; ok {
		out["_meta"] = map[string]any{"batiyao/model": v}
	}
	if t.kind.out.Text {
		var said string
		if json.Unmarshal(structured["text"], &said) == nil && strings.TrimSpace(said) != "" {
			words = said
		}
		if words == "" {
			return fail("INTERNAL", "The plugin answered without any text.")
		}
		out["content"] = []any{map[string]any{"type": "text", "text": words}}
		return out
	}
	if len(right) > 0 {
		files = right // not the poster of a video, say
	}
	if len(files) == 0 {
		return fail("INTERNAL", "The plugin answered before it had made anything: a tool offered to Batiyao answers when it is finished.")
	}
	out["content"] = files
	return out
}

// ErrorCodes are the ones a tool may answer with.
var ErrorCodes = []string{"INVALID_INPUT", "UNSUPPORTED", "REFUSED_CONTENT", "TOO_LARGE", "TIMEOUT", "INTERNAL"}
