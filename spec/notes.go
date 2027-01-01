package spec

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Notes to providers about their tools (PLATFORM_REQUIREMENTS §161, part
// A: the listing). Batiyao works them out each time an engine connects,
// and the engine's add and selftest work them out on the machine itself,
// with this same function, so most listing problems are found before a
// tool is offered. A note is advice only: it never changes how a tool is
// listed or chosen.

// Note codes for the listing, and their levels.
const (
	NoteToolNotListed  = "TOOL_NOT_LISTED"
	NoteSameModelTwice = "SAME_MODEL_TWICE"
	NoteInputOtherName = "INPUT_OTHER_NAME"
	NoteInputNotTaken  = "INPUT_NOT_TAKEN"
	NoteEngineBehind   = "ENGINE_BEHIND"
	NoteMetaNotRead    = "META_NOT_READ"    // since 1.19
	NoteInputAlone     = "INPUT_INCOMPLETE" // since 1.22

	LevelAct    = "act"    // people aren't getting this tool
	LevelAdvice = "advice" // probably worth a change
	LevelInfo   = "info"   // good to know
)

// ListedTool is one tool a machine offers, as its hello names it.
type ListedTool struct {
	Name        string          `json:"name"` // "<server>/<MCP tool name>"
	Kind        string          `json:"kind"`
	Model       string          `json:"model"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	Template    json.RawMessage `json:"template,omitempty"` // a template tool's card
	// Time and LongestS are its _meta batiyao/time and batiyao/longest_s,
	// as written (1.19).
	Time     json.RawMessage `json:"time,omitempty"`
	LongestS json.RawMessage `json:"longest_s,omitempty"`
	// Context is its _meta batiyao/context, as written (1.23).
	Context json.RawMessage `json:"context,omitempty"`
}

// ListingNote is one note about a machine's listing, in the shape of a
// note in GET /engine/instances/:id/notes without what Batiyao keeps
// (id, state, times, link). Kind, model and tool are empty for a note
// about the whole machine; About differs by code.
type ListingNote struct {
	Code  string            `json:"code"`
	Level string            `json:"level"`
	Kind  string            `json:"kind,omitempty"`
	Model string            `json:"model,omitempty"`
	Tool  string            `json:"tool,omitempty"`
	About map[string]string `json:"about,omitempty"`
	Text  string            `json:"text"`
}

// ListingNotes works out part A of §161 for one machine: its tools in the
// order its hello lists them, and the Tool Spec version its hello says
// (engineSpec; "" when it's this package's own, as in add and selftest).
//
//   - TOOL_NOT_LISTED: a tool that doesn't fit its kind, with why.
//   - SAME_MODEL_TWICE: a later tool with the kind and model of an earlier
//     one; only the first is listed.
//   - META_NOT_READ: a listed tool's batiyao/time, batiyao/longest_s or
//     batiyao/context can't be read, with why; the tool is offered without it.
//   - INPUT_INCOMPLETE: a listed tool lists an optional input without one
//     it always comes with (music.accompany's reference without
//     reference_use), so it is sent neither. One note per such input.
//   - INPUT_OTHER_NAME: no listed tool of a kind takes one of its optional
//     inputs, and a tool of that kind has an input under one of the
//     input's other names. One note per such tool.
//   - INPUT_NOT_TAKEN: no listed tool of a kind takes one of its optional
//     inputs, and none has another name for it. One note per kind and
//     input, and only one for inputs that always come together.
//   - ENGINE_BEHIND: the engine reads an older Tool Spec than this one.
//
// Notes come in that order: per tool as listed, then by kind and input.
func (s *Spec) ListingNotes(engineSpec string, tools []ListedTool) []ListingNote {
	var out []ListingNote
	type km struct{ kind, model string }
	first := map[km]string{}
	byKind := map[string][]ListedTool{}
	said := map[string]bool{} // "<kind> <input>": an INPUT_INCOMPLETE says it is missing
	for _, t := range tools {
		if err := s.fits(t); err != nil {
			problem := strings.TrimSuffix(err.Error(), ".")
			out = append(out, ListingNote{Code: NoteToolNotListed, Level: LevelAct, Kind: t.Kind, Model: t.Model, Tool: t.Name,
				About: map[string]string{"problem": problem},
				Text:  fmt.Sprintf("%s isn't listed: %s.", t.Name, problem)})
			continue
		}
		k := km{t.Kind, t.Model}
		if listed, dup := first[k]; dup {
			out = append(out, ListingNote{Code: NoteSameModelTwice, Level: LevelAct, Kind: t.Kind, Model: t.Model, Tool: t.Name,
				About: map[string]string{"listed": listed},
				Text: fmt.Sprintf("%s and %s are both %s with model %s, so only %s is listed. If they run different models, give each its own model name; otherwise offer one of them.",
					listed, t.Name, t.Kind, t.Model, listed)})
			continue
		}
		first[k] = t.Name
		byKind[t.Kind] = append(byKind[t.Kind], t)
		_, terr := s.ToolTime(t.Kind, t.Time)
		_, lerr := s.ToolLongest(t.Kind, t.LongestS)
		_, cerr := s.ToolContext(t.Kind, t.Context)
		for _, m := range []struct {
			name, without string
			err           error
		}{{TimeMeta, "how long it takes", terr}, {LongestMeta, "the longest sound or video it takes", lerr}, {ContextMeta, "how much its model reads at once, so Batiyao's apps send it no more than usual", cerr}} {
			if m.err != nil {
				out = append(out, ListingNote{Code: NoteMetaNotRead, Level: LevelAdvice, Kind: t.Kind, Model: t.Model, Tool: t.Name,
					About: map[string]string{"meta": m.name, "problem": m.err.Error()},
					Text:  fmt.Sprintf("%s's %s can't be read: %s. The tool is offered as if it didn't say %s.", t.Name, m.name, m.err, m.without)})
			}
		}
		takes := s.Takes(t.Kind, t.InputSchema)
		for _, input := range s.alone(t.Kind, takes) {
			lacks := s.lacks(t.Kind, takes, input)
			for _, l := range lacks {
				said[t.Kind+" "+l] = true
			}
			missing := strings.Join(lacks, " and ")
			out = append(out, ListingNote{Code: NoteInputAlone, Level: LevelAdvice, Kind: t.Kind, Model: t.Model, Tool: t.Name,
				About: map[string]string{"input": input, "missing": missing},
				Text: fmt.Sprintf("%s lists %s without %s, and %s sends them only together, so it gets neither. List both, or leave %s out.",
					t.Name, input, missing, t.Kind, input)})
		}
	}
	kinds := make([]string, 0, len(byKind))
	for k := range byKind {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		if kind == TemplateKind {
			continue // a template tool's inputs are its card's slots
		}
		for _, input := range s.optional[kind] {
			taken := false
			for _, t := range byKind[kind] {
				for _, got := range s.Takes(kind, t.InputSchema) {
					taken = taken || got == input
				}
			}
			if taken || said[kind+" "+input] {
				continue
			}
			found := false
			for _, t := range byKind[kind] {
				name := otherName(t.InputSchema, s.others[kind][input])
				if name == "" {
					continue
				}
				found = true
				out = append(out, ListingNote{Code: NoteInputOtherName, Level: LevelAdvice, Kind: kind, Model: t.Model, Tool: t.Name,
					About: map[string]string{"input": input, "found": name},
					Text: fmt.Sprintf("%s has an input called %s. If it does what %s's %s does, call it %s: Batiyao sends %s only to tools that list it under that name.",
						t.Name, name, kind, input, input, input)})
			}
			for _, p := range s.partners[kind][input] {
				found = found || p < input // said there, for both
			}
			if !found {
				both, it := strings.Join(append([]string{input}, s.partners[kind][input]...), " and "), "it"
				if len(s.partners[kind][input]) > 0 {
					it = "them"
				}
				out = append(out, ListingNote{Code: NoteInputNotTaken, Level: LevelInfo, Kind: kind,
					About: map[string]string{"input": input},
					Text: fmt.Sprintf("No %s tool on this machine takes %s. That's fine if your model can't do it; if it can, list %s in the tool's inputSchema and Batiyao can send %s.",
						kind, both, both, it)})
			}
		}
	}
	if engineSpec != "" && olderSpec(engineSpec, s.Version) {
		out = append(out, ListingNote{Code: NoteEngineBehind, Level: LevelAdvice,
			About: map[string]string{"engine": engineSpec, "batiyao": s.Version},
			Text: fmt.Sprintf("This engine reads Tool Spec %s; Batiyao's is %s. Run batiyao-engine update. With automatic updates on, it updates by itself.",
				engineSpec, s.Version)})
	}
	return out
}

// fits says whether a tool is listed for its kind, as Batiyao checks it.
func (s *Spec) fits(t ListedTool) error {
	if _, ok := s.kinds[t.Kind]; !ok {
		return fmt.Errorf("Batiyao doesn't know the kind %s", t.Kind)
	}
	if t.Kind == TemplateKind {
		if len(t.Template) == 0 {
			return fmt.Errorf("a template tool carries its card in _meta batiyao/template")
		}
		if err := s.CheckTemplateTool(t.Template, t.Model, t.InputSchema); err != nil {
			return err
		}
		// A supplier's look is offered from PLATFORM_REQUIREMENTS §162.13.
		var look struct {
			Sentence json.RawMessage `json:"sentence"`
		}
		if json.Unmarshal(t.Template, &look) == nil && look.Sentence != nil {
			return fmt.Errorf("its card has a sentence, so it is a look, and Batiyao doesn't offer looks from suppliers yet; it is listed once Batiyao does")
		}
		return nil
	}
	return s.CheckToolSchema(t.Kind, t.InputSchema)
}

// otherName is the first of names a tool's inputSchema has as an input,
// as the tool spells it, compared without case, "_" or "-"
// (lastImage, last-image and last_image are one name); "" if none.
func otherName(toolSchema json.RawMessage, names []string) string {
	var sch struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if len(names) == 0 || json.Unmarshal(toolSchema, &sch) != nil {
		return ""
	}
	props := make([]string, 0, len(sch.Properties))
	for p := range sch.Properties {
		props = append(props, p)
	}
	sort.Strings(props)
	for _, n := range names {
		for _, p := range props {
			if foldName(p) == foldName(n) {
				return p
			}
		}
	}
	return ""
}

func foldName(s string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(s))
}

// olderSpec says whether Tool Spec version a ("1.14") is older than b.
// A version that can't be read is never called older.
func olderSpec(a, b string) bool {
	ma, na, okA := specParts(a)
	mb, nb, okB := specParts(b)
	if !okA || !okB {
		return false
	}
	return ma < mb || (ma == mb && na < nb)
}

func specParts(v string) (major, minor int, ok bool) {
	a, b, found := strings.Cut(v, ".")
	if !found {
		return 0, 0, false
	}
	x, err1 := strconv.Atoi(a)
	y, err2 := strconv.Atoi(b)
	return x, y, err1 == nil && err2 == nil
}
