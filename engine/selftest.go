package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	cs, err := e.spec.Cases(t.Kind, first(t.Languages), t.InputSchema)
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
		tctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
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
		} else if r.Problem, r.Warning = pictureProblem(t.Kind, cs.Arguments, files); r.Problem != "" || r.Warning != "" {
			// A picture: see-through pixels and shape (MCP-INTERFACE.md §4).
		} else if r.Problem, r.Warning = videoProblem(ctx, t.Kind, cs.Arguments, files); r.Problem == "" && r.Warning == "" {
			r.Warning = frameWarning(ctx, t.Kind, cs.Arguments, files)
		}
		r.OK = r.Problem == ""
		each(r, true)
		out = append(out, r)
		if ctx.Err() != nil {
			break
		}
	}
	return out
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
