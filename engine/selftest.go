package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/spec"
)

// CaseReport is one self-test call: a tool tried with one combination of
// the inputs it claims (spec.Cases).
type CaseReport struct {
	Tool    string  `json:"tool"`
	Kind    string  `json:"kind"`
	Model   string  `json:"model"`
	Case    string  `json:"case"`
	OK      bool    `json:"ok"`
	Problem string  `json:"problem,omitempty"`
	Warning string  `json:"warning,omitempty"`
	Seconds float64 `json:"seconds"`
}

// SelfTest tries tools with every combination of inputs they claim, each
// answer checked the way Batiyao checks results, and video.animate's
// frames compared with its pictures (a warning, never a failure). With
// srv set, it is a server not added yet, checked as add checks it but not
// enrolled; otherwise the enrolled tools, only those of the server named
// when name isn't "". The supplier's own early warning: Batiyao checks
// again at hello and on every result.
func (e *Engine) SelfTest(ctx context.Context, srv *MCPServer, name string, say func(string)) ([]ToolReport, []CaseReport, error) {
	reports, cases, _, err := e.SelfTestEach(ctx, srv, name, say, nil)
	return reports, cases, err
}

// SelfTestEach is SelfTest telling each as every call starts (done false,
// the case named) and ends (done true, with its outcome). It also gives
// Batiyao's listing notes for this machine with the tools tested
// (ListingNotes).
func (e *Engine) SelfTestEach(ctx context.Context, srv *MCPServer, name string, say func(string), each func(r CaseReport, done bool)) ([]ToolReport, []CaseReport, []spec.ListingNote, error) {
	if each == nil {
		each = func(CaseReport, bool) {}
	}
	type job struct {
		srv   MCPServer
		tool  EnrolledTool
		hosts []string
	}
	var jobs []job
	var reports []ToolReport
	var tried []EnrolledTool // a server tried before it is added
	if srv != nil {
		s, rs, tools, err := e.inspect(ctx, *srv, false, say)
		if err != nil {
			return nil, nil, nil, err
		}
		reports, tried = rs, tools
		var hosts []string
		for _, t := range tools {
			hosts = append(hosts, t.Host)
		}
		for _, t := range tools {
			jobs = append(jobs, job{s, t, hosts})
		}
	} else {
		for _, t := range e.cfg.Tools {
			if name != "" && t.Server != name {
				continue
			}
			s, ok := e.server(t.Server)
			if !ok {
				reports = append(reports, ToolReport{Tool: t.ID(), Kind: t.Kind, Model: t.Model, Problem: fmt.Sprintf("no MCP server %q", t.Server)})
				continue
			}
			jobs = append(jobs, job{s, t, e.hostsOf(t.Server)})
			if says, err := e.spec.ToolContext(t.Kind, t.Context); err == nil && says != nil {
				if why := e.spec.WindowUnused(t.Kind, *says, t.InputSchema); why != "" { // inspect says it of a server not added
					say(fmt.Sprintf("Note: %s (%s): %s.", t.Name, t.Kind, why))
				}
			}
		}
		if len(jobs) == 0 && len(reports) == 0 {
			if name != "" {
				return nil, nil, nil, fmt.Errorf("no enrolled server named %q (batiyao-engine list)", name)
			}
			return nil, nil, nil, errors.New("no tools enrolled yet; give a server to test before adding it: batiyao-engine selftest <url>  (or: selftest -- <command>)")
		}
	}
	var cases []CaseReport
	for _, j := range jobs {
		cases = append(cases, e.runCases(ctx, sayLogs(j.srv, say), j.tool, j.hosts, say, each)...)
	}
	return reports, cases, e.ListingNotes(tried), nil
}

// runCases calls one tool with each of its cases: on one session for a
// local stdio server with only local tools, else a new session per call.
func (e *Engine) runCases(ctx context.Context, srv MCPServer, t EnrolledTool, hosts []string, say func(string), each func(CaseReport, bool)) []CaseReport {
	head := CaseReport{Tool: t.Name, Kind: t.Kind, Model: t.Model}
	cs, err := e.spec.Cases(t.Kind, spec.TryLanguage(t.Languages), t.InputSchema)
	if t.Kind == spec.RenderKind {
		var fonts map[string]spec.FontFile
		if fonts, err = e.renderFonts(ctx); err == nil {
			cs, err = e.spec.RenderCases(fonts)
		}
	}
	if t.Kind == spec.TemplateKind {
		if cs, err = e.spec.TemplateCases(t.Template); err == nil && listsModel(t.InputSchema) {
			for i := range cs {
				cs[i].Arguments = withModel(cs[i].Arguments, t.Model) // the template's id
			}
		}
	}
	if err != nil {
		head.Problem = err.Error()
		return []CaseReport{head}
	}
	for _, name := range e.spec.HiddenTexts(t.Kind, t.InputSchema) {
		say(fmt.Sprintf("Note: %s (%s): the maxLength of %s isn't on the input itself (it is inside an anyOf or a $ref), so it isn't read: your tool gets up to %d characters.", t.Name, t.Kind, name, e.spec.UsualTexts(t.Kind)[name]))
	}
	if says, err := e.spec.ToolContext(t.Kind, t.Context); err == nil && says != nil {
		// Also at a provider: the owner started this, and its size is said.
		long, err := e.spec.ContextCase(t.Kind, *says, t.InputSchema)
		if err != nil {
			r := head
			r.Case, r.Problem = fmt.Sprintf("its window of %d tokens", says.Window), err.Error()
			return []CaseReport{r}
		}
		if long.Text != "" {
			// It is as long as the tool says it takes: no second one.
			cs = slices.DeleteFunc(cs, func(c spec.Case) bool { return c.Text == long.Text })
		}
		cs = append(cs, long)
	}
	var c *mcpClient
	if !sessionPerCall(srv, hosts) {
		if c, err = dialMCP(ctx, srv); err != nil {
			head.Problem = fmt.Sprintf("could not connect to %s: %v", srv, err)
			return []CaseReport{head}
		}
		defer c.Close()
	}
	var out []CaseReport
	if t.Kind == spec.TemplateKind {
		// Batiyao fetches the files the card names through the engine
		// (Tool Spec 1.10): each must be readable and match the card.
		files, _ := e.spec.CardFiles(t.Template)
		for _, f := range files {
			r := head
			r.Case = fmt.Sprintf("serves its %s %s", f.Role, f.Name)
			say(fmt.Sprintf("Trying %s (%s): %s...", t.Name, t.Kind, r.Case))
			each(r, false)
			fctx, cancel := context.WithTimeout(ctx, FileTimeout)
			start := time.Now()
			if data, err := readNamedFile(fctx, c, srv, t.Name, f); err != nil {
				r.Problem = err.Error()
			} else if f.Role == "layout" {
				// The phone draws the template from it (Tool Spec 1.12).
				if err := e.spec.CheckTemplatePackage(t.Template, data); err != nil {
					r.Problem = err.Error()
				}
			}
			cancel()
			r.Seconds = time.Since(start).Seconds()
			r.OK = r.Problem == ""
			out = append(out, r)
			each(r, true)
		}
	}
	var says, took []float64 // for each answered call: how long the tool says it takes, and how long it took
	var made []string        // the files of each answer so far (unmoved)
	for _, cs := range cs {
		r := head
		r.Case = cs.Name
		if why := e.tooMany(srv, t.Name, cs.Arguments); why != "" {
			say(fmt.Sprintf("Not trying %s (%s): %s, %s", t.Name, t.Kind, cs.Name, why))
			continue
		}
		var without []string
		if cs.Arguments, without = e.fitPlugin(srv, t.Name, cs.Arguments); len(without) > 0 {
			r.Case += " (without " + strings.Join(without, ", ") + ": the plugin doesn't take that)"
		}
		say(fmt.Sprintf("Trying %s (%s): %s...", t.Name, t.Kind, r.Case))
		each(r, false)
		expected, limit := e.expects(t, cs.Arguments)
		tctx, cancel := context.WithTimeout(ctx, limit)
		start := time.Now()
		var raw []byte
		if c != nil {
			raw, err = c.callTool(tctx, t.Name, cs.Arguments)
		} else {
			raw, err = callOnce(tctx, srv, t.Name, cs.Arguments)
		}
		cancel()
		r.Seconds = time.Since(start).Seconds()
		if err != nil {
			r.Problem = "the call failed: " + err.Error()
		} else if result, files, err := spec.FromMCP(t.Kind, t.Model, raw); err != nil {
			var te *spec.ToolError
			if errors.As(err, &te) {
				why := "a tool must do every combination it claims, so leave out what it can't take"
				if cs.Text != "" {
					why = fmt.Sprintf("a tool must take as much text as it says, so give %s a maxLength it can take in English", cs.Text)
				}
				if len(cs.Words) > 0 {
					why = "this text fits what it says it reads. " + spec.RealWindow
				}
				r.Problem = fmt.Sprintf("it answered %s (%s); %s", te.Code, te.Message, why)
			} else {
				r.Problem = err.Error()
			}
		} else if p := modelNameProblem(raw, t.Model); p != "" {
			r.Problem = p
		} else if t.Kind == spec.TemplateKind {
			r.Problem, r.Warning = checkTemplateResult(ctx, t.Template, result, files)
		} else if t.Kind == spec.RenderKind {
			r.Problem, r.Warning = checkRenderResult(ctx, e.spec, cs.Name, cs.Arguments, result, files)
		} else if err := e.spec.CheckOutput(t.Kind, result, files, cs.Arguments); err != nil {
			r.Problem = err.Error()
		} else if p := cs.LostWords(answerText(result)); p != "" {
			r.Problem = p
		} else if r.Problem, r.Warning = pictureProblem(t.Kind, cs.Arguments, files); r.Problem != "" || r.Warning != "" {
			// A picture: see-through pixels and shape (MCP-INTERFACE.md §4).
		} else if r.Problem, r.Warning = videoProblem(ctx, t.Kind, cs.Arguments, files); r.Problem == "" && r.Warning == "" {
			r.Warning = frameWarning(ctx, t.Kind, cs.Arguments, files)
			if r.Warning == "" {
				r.Warning = unmoved(cs.Arguments, files, &made)
			}
		}
		r.OK = r.Problem == ""
		if r.OK && expected >= 0 {
			says, took = append(says, expected), append(took, r.Seconds)
		}
		each(r, true)
		out = append(out, r)
		if ctx.Err() != nil {
			break
		}
	}
	if len(says) > 0 {
		// Also when it is right: the owner sees what was read.
		r := head
		mid := middleCall(says, took)
		r.Case, r.OK, r.Warning = fmt.Sprintf("how long it takes (it says %s s)", seconds(says[mid])), true, timeWarning(says, took)
		r.Seconds = took[mid]
		each(r, false)
		each(r, true)
		out = append(out, r)
	}
	return out
}

// expects is how many seconds a tool says a call takes (Tool Spec 1.19;
// below 0 when it says nothing that can be read), and when the call is
// stopped, as Batiyao would.
func (e *Engine) expects(t EnrolledTool, args json.RawMessage) (float64, time.Duration) {
	says, err := e.spec.ToolTime(t.Kind, t.Time)
	if err != nil || says == nil {
		return -1, spec.NoTimeLimit * time.Second
	}
	n, err := e.spec.Expected(t.Kind, *says, args, e.spec.SampleLengths(t.Kind, args))
	if err != nil {
		return -1, spec.NoTimeLimit * time.Second
	}
	return n, time.Duration(spec.LimitSeconds(n, n)) * time.Second
}

// overStated is how many times as long as stated a call took.
func overStated(says, took float64) float64 { return took / max(says, 1) }

// middleCall is the call that took the middle time for what the tool says:
// the first often loads the model.
func middleCall(says, took []float64) int {
	at := make([]int, len(says))
	for i := range at {
		at[i] = i
	}
	sort.Slice(at, func(a, b int) bool {
		return overStated(says[at[a]], took[at[a]]) < overStated(says[at[b]], took[at[b]])
	})
	return at[(len(at)-1)/2]
}

// timeWarning compares what a tool says its calls take with what they
// took: a warning when the middle one is off by more than half, and by
// more than 5 seconds.
func timeWarning(says, took []float64) string {
	if len(says) == 0 {
		return ""
	}
	mid := middleCall(says, took)
	if r := overStated(says[mid], took[mid]); (r >= 0.5 && r <= 1.5) || math.Abs(took[mid]-says[mid]) <= 5 {
		return ""
	}
	which := "the only call, which may have loaded the model first"
	if len(says) > 1 {
		which = fmt.Sprintf("the middle one of %d", len(says))
	}
	return fmt.Sprintf("its batiyao/time says %s s for a request that took %s s here (%s). People see that time before they ask, and a job is stopped 5 minutes after it: state what it usually takes", seconds(says[mid]), seconds(took[mid]), which)
}

// seconds is a time in words: whole from 10 on, else to a tenth, so a
// quick tool isn't said to take 0.
func seconds(s float64) string {
	if s < 10 {
		return strconv.FormatFloat(math.Round(s*10)/10, 'f', -1, 64)
	}
	return strconv.FormatFloat(math.Round(s), 'f', -1, 64)
}

// unmoved warns when a request with a second sound (Tool Spec 1.22) got
// the very same files as an earlier one: the tool left it out. made keeps
// what each answer was. It says nothing about a tool that makes another
// file each time; whether the sound was used is for a person to hear.
func unmoved(args json.RawMessage, files []spec.ResultFile, made *[]string) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%d ", len(f.Data))
		h.Write(f.Data)
	}
	sum := string(h.Sum(nil))
	same := len(files) > 0 && slices.Contains(*made, sum)
	*made = append(*made, sum)
	var in struct {
		Reference json.RawMessage `json:"reference"`
	}
	if !same || json.Unmarshal(args, &in) != nil || in.Reference == nil {
		return ""
	}
	return "the very same file as for another request here: the second sound (reference) changed nothing. A tool that lists it must use it"
}

// modelNameProblem: a result that names its model in _meta names the
// tool's own batiyao/model (its version is free text).
func modelNameProblem(raw []byte, model string) string {
	var r struct {
		Meta struct {
			Model *struct {
				Name string `json:"name"`
			} `json:"batiyao/model"`
		} `json:"_meta"`
	}
	if json.Unmarshal(raw, &r) == nil && r.Meta.Model != nil && r.Meta.Model.Name != model {
		return fmt.Sprintf("the result's _meta batiyao/model name is %q; it must be the tool's batiyao/model, %q", r.Meta.Model.Name, model)
	}
	return ""
}
