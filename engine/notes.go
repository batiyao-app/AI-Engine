package engine

import "github.com/batiyao-app/AI-Engine/spec"

// ListingNotes are the notes Batiyao works out about how this machine's
// tools are listed (spec.ListingNotes, PLATFORM_REQUIREMENTS §161 part A),
// worked out here with the same code: this machine's tools in the order
// its hello lists them, with the tools of with in place of their server's
// (a server tried before it is added comes last, as it would once added).
func (e *Engine) ListingNotes(with []EnrolledTool) []spec.ListingNote {
	replaced := map[string]bool{}
	for _, t := range with {
		replaced[t.Server] = true
	}
	var tools []spec.ListedTool
	for _, t := range append(append([]EnrolledTool(nil), e.cfg.Tools...), with...) {
		if replaced[t.Server] && !containsTool(with, t) {
			continue
		}
		tools = append(tools, spec.ListedTool{Name: t.ID(), Kind: t.Kind, Model: t.Model, InputSchema: t.InputSchema, Template: t.Template})
	}
	return e.spec.ListingNotes("", tools)
}

func containsTool(list []EnrolledTool, t EnrolledTool) bool {
	for _, x := range list {
		if x.Server == t.Server && x.Name == t.Name {
			return true
		}
	}
	return false
}
