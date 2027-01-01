package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

var (
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\-]{1,79}$`)
)

// ToolReport is what `add` and `check` found about one tool.
type ToolReport struct {
	Tool    string  `json:"tool"`
	Kind    string  `json:"kind"`
	Model   string  `json:"model"`
	Host    string  `json:"host,omitempty"` // _meta batiyao/host as declared; "" for this machine
	OK      bool    `json:"ok"`
	Problem string  `json:"problem,omitempty"`
	Seconds float64 `json:"seconds,omitempty"`
	// Language is the language it was tried in, when its kind has one.
	Language string `json:"language,omitempty"`
	// Warning is said of a tool that was enrolled all the same: its model
	// reads less at once than it says, so it is offered without that
	// (batiyao/context, Tool Spec 1.23).
	Warning string `json:"warning,omitempty"`
}

// Add connects to a supplier's MCP server, checks every tool tagged with a
// Batiyao capability (its tag, its inputSchema against the published spec,
// and, with live, a real sample call whose answer is checked the way
// Batiyao checks results), and enrols the ones that pass. It replaces what
// was enrolled from that server before; an add stopped before it finishes
// (ctx ends) changes nothing.
func (e *Engine) Add(ctx context.Context, srv MCPServer, live bool, say func(string)) ([]ToolReport, error) {
	if srv.Name == "" {
		// Adding a program again with other flags would name it anew and
		// offer its tools twice: it replaces the old one only by name.
		if old := e.sameServer(srv); old != "" && old != serverName(srv) {
			return nil, fmt.Errorf("%s is already added as %q; to replace it, add it again with --name %s (or remove %s first)", srv, old, old, old)
		}
	}
	if e.IsPlugin(srv.Name) {
		return nil, fmt.Errorf("%s is a plugin: remove it first, or give this server another name", srv.Name)
	}
	if srv.WhileHeld {
		if len(srv.Command) > 0 {
			return nil, errors.New("while_held is for a server an app runs, reached at http://127.0.0.1:<port>/<path>")
		}
		if err := CheckHeldURL(srv.URL); err != nil {
			return nil, fmt.Errorf("while_held: %w", err)
		}
	}
	srv, reports, enrolled, err := e.inspect(ctx, srv, live, say)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		// Its sample calls failed for being stopped, not for the tools:
		// enrolling what passed so far would drop the rest.
		return reports, fmt.Errorf("stopped before every tool was tried; what was enrolled from %s stays as it was", srv.Name)
	}
	return reports, e.replaceServer(srv, enrolled)
}

// Pause takes a server's tools out of what this machine offers, or puts
// them back, keeping its setup: no tools are read or tried again, and an
// app holding it open changes nothing while it is paused. The running
// engine finishes what it is running and says hello again.
func (e *Engine) Pause(name string, paused bool) error {
	return e.change(func(c *Config) error {
		for i, s := range c.Servers {
			if s.Name == name {
				if s.Paused == paused {
					return errUnchanged
				}
				c.Servers[i].Paused = paused
				return nil
			}
		}
		return fmt.Errorf("%w named %q", ErrNoServer, name)
	})
}

// replaceServer puts a server and the tools enrolled from it in the
// config, in place of what it had (none: the server goes, unless it is a
// plugin, which may be here for what else it does).
func (e *Engine) replaceServer(srv MCPServer, enrolled []EnrolledTool) error {
	return e.change(func(c *Config) error {
		// A pause the person made outlasts adding the server again (an app
		// adds its server again whenever a design changes).
		srv.Paused = false
		var servers []MCPServer
		for _, s := range c.Servers {
			if s.Name != srv.Name {
				servers = append(servers, s)
			} else {
				srv.Paused = s.Paused
			}
		}
		var kept []EnrolledTool
		for _, t := range c.Tools {
			if t.Server != srv.Name {
				kept = append(kept, t)
			}
		}
		if _, _, is := pluginVersion(srv); is || len(enrolled) > 0 {
			servers = append(servers, srv)
		}
		c.Servers, c.Tools = servers, append(kept, enrolled...)
		return nil
	})
}

// inspect connects to a supplier's MCP server and checks every tool tagged
// with a Batiyao capability, as Add does (with live, a sample call each),
// without enrolling anything: the server (named), a report per tool, and
// the tools that passed.
func (e *Engine) inspect(ctx context.Context, srv MCPServer, live bool, say func(string)) (MCPServer, []ToolReport, []EnrolledTool, error) {
	if srv.Name == "" {
		srv.Name = serverName(srv)
	}
	if len(srv.Command) > 0 && srv.Path == "" {
		srv.Path = os.Getenv("PATH") // the adding shell's: the service has a bare one
	}
	if err := srv.CheckURL(); err != nil {
		return srv, nil, nil, err
	}
	c, err := dialMCP(ctx, srv)
	if err != nil {
		return srv, nil, nil, fmt.Errorf("could not connect to %s: %w", srv, err)
	}
	defer func() {
		if c != nil {
			c.Close()
		}
	}()
	lctx, cancel := startWithin(ctx, srv)
	tools, err := c.listTools(lctx)
	cancel()
	if err != nil {
		return srv, nil, nil, fmt.Errorf("tools/list: %w", err)
	}
	// Every sample call is its own session too, unless this is a stdio
	// server on this machine with only local tools.
	var hosts []string
	for _, t := range tools {
		hosts = append(hosts, t.metaString("batiyao/host"))
	}
	if sessionPerCall(srv, hosts) {
		c.Close()
		c = nil
	}
	var reports []ToolReport
	var enrolled []EnrolledTool
	for _, t := range tools {
		kind, model := t.metaString("batiyao/kind"), t.metaString("batiyao/model")
		if kind == "" {
			continue
		}
		host := strings.TrimSpace(t.metaString("batiyao/host"))
		r := ToolReport{Tool: t.Name, Kind: kind, Model: model, Host: host}
		var card json.RawMessage
		class, provider, herr := protocol.ParseHost(host)
		switch {
		case herr != nil:
			r.Problem = "_meta " + herr.Error()
		case class == "" && !srv.OnThisMachine():
			r.Problem = "this server isn't on this machine: _meta batiyao/host must say remote, or external:<provider> (e.g. external:openai)"
		}
		if class == "" {
			host = ""
		}
		var langs []string
		if raw, ok := t.Meta[spec.LanguagesMeta]; ok && r.Problem == "" {
			l, err := spec.Languages(raw)
			if err != nil {
				r.Problem = "_meta batiyao/languages " + err.Error()
			}
			langs = l
		}
		switch {
		case r.Problem != "":
		case !e.knownKind(kind):
			r.Problem = "unknown capability " + kind + " (see docs/capabilities)"
		case !modelName.MatchString(model):
			r.Problem = "_meta batiyao/model must name the model: letters, digits, . _ : / -, 2 to 80 characters"
		case class == protocol.HostingExternal && !strings.HasPrefix(model, provider+"/"):
			r.Problem = "_meta batiyao/model must name the provider too, e.g. " + provider + "/" + strings.TrimPrefix(model, "/")
		case kind == spec.TemplateKind:
			card = t.Meta["batiyao/template"]
			if len(card) == 0 {
				r.Problem = "a template tool carries its card in _meta batiyao/template (see MCP-INTERFACE.md, Templates)"
			} else if err := e.spec.CheckTemplateTool(card, model, t.InputSchema); err != nil {
				r.Problem = "batiyao/template: " + err.Error()
			}
		default:
			if err := e.spec.CheckToolSchema(kind, t.InputSchema); err != nil {
				r.Problem = err.Error()
			}
		}
		if r.Problem == "" && live {
			say(fmt.Sprintf("Trying %s (%s with %s) with a sample request...", t.Name, kind, model))
			r.Seconds, r.Problem = e.tryTool(ctx, c, srv, EnrolledTool{Name: t.Name, Kind: kind, Model: model, Languages: langs, InputSchema: t.InputSchema, Template: card, Time: t.Meta[spec.TimeMeta]}, &r.Language)
		}
		r.OK = r.Problem == ""
		if r.OK {
			et := EnrolledTool{Server: srv.Name, Name: t.Name, Kind: kind, Model: model, InputSchema: t.InputSchema, Languages: langs, Host: host, Template: card, Time: t.Meta[spec.TimeMeta], LongestS: t.Meta[spec.LongestMeta], Context: t.Meta[spec.ContextMeta]}
			if says, err := e.spec.ToolContext(kind, et.Context); err == nil && says != nil {
				if why := e.spec.WindowUnused(kind, *says, t.InputSchema); why != "" {
					say(fmt.Sprintf("Note: %s (%s): %s.", t.Name, kind, why))
				}
				// A provider's model isn't tried: a long text costs the owner.
				if live && class != protocol.HostingExternal {
					say(fmt.Sprintf("Trying %s (%s with %s) with a text that fills its window of %d tokens. This can take a while...", t.Name, kind, model, says.Window))
					switch why := e.tryContext(ctx, c, srv, et, *says); {
					case ctx.Err() != nil: // stopped, which says nothing about the tool
						r.OK, r.Problem = false, "stopped while it read a long text"
					case why != "":
						et.Context = nil
						r.Warning = fmt.Sprintf("offered without its window of %d tokens (batiyao/context), because %s. Then add it again", says.Window, why)
					}
				}
			}
			if r.OK {
				enrolled = append(enrolled, et)
			}
		}
		reports = append(reports, r)
	}
	if len(reports) == 0 {
		return srv, nil, nil, errors.New("none of this server's tools is tagged with _meta batiyao/kind; see MCP-INTERFACE.md")
	}
	return srv, reports, enrolled, nil
}

// Check runs every enrolled tool once with a sample request, checked the
// way Batiyao checks results.
func (e *Engine) Check(ctx context.Context, say func(string)) ([]ToolReport, error) {
	if len(e.cfg.Tools) == 0 {
		return nil, errors.New("no tools enrolled yet")
	}
	var reports []ToolReport
	for _, t := range e.cfg.Tools {
		r := ToolReport{Tool: t.ID(), Kind: t.Kind, Model: t.Model, Host: t.Host}
		srv, ok := e.server(t.Server)
		if !ok {
			r.Problem = fmt.Sprintf("no MCP server %q", t.Server)
		} else if _, _, held := heldNow(t.Server); srv.WhileHeld && !held {
			// Its saved address may belong to another program by now: its
			// token goes only to an app holding it open.
			r.Problem = "the app that runs it isn't open"
		} else {
			say(fmt.Sprintf("Trying %s (%s with %s)...", t.ID(), t.Kind, t.Model))
			srv = sayLogs(srv, say)
			var c *mcpClient // nil: a new session for the call
			var err error
			if !sessionPerCall(srv, e.hostsOf(t.Server)) {
				c, err = e.client(ctx, t.Server)
			}
			if err != nil {
				r.Problem = err.Error()
			} else {
				r.Seconds, r.Problem = e.tryTool(ctx, c, srv, t, &r.Language)
			}
		}
		r.OK = r.Problem == ""
		reports = append(reports, r)
	}
	return reports, nil
}

// tryTool calls a tool once with the kind's sample request, in the tool's
// own first language when it lists some, and with the optional inputs its
// inputSchema lists, cut to its limits: on c, a local stdio server kept
// running, or when c is nil in a new session of its own on srv. A template
// tool gets its card's first case: no optional slot. tried is set to the
// language the request named, if it did.
func (e *Engine) tryTool(ctx context.Context, c *mcpClient, srv MCPServer, t EnrolledTool, tried *string) (float64, string) {
	name, kind, model, lang, schema, card := t.Name, t.Kind, t.Model, spec.TryLanguage(t.Languages), t.InputSchema, t.Template
	args, err := e.spec.SampleArgumentsForTool(kind, lang, schema)
	caseName := ""
	if kind == spec.RenderKind {
		var fonts map[string]spec.FontFile
		var cases []spec.Case
		if fonts, err = e.renderFonts(ctx); err == nil {
			if cases, err = e.spec.RenderCases(fonts); err == nil {
				args, caseName = cases[0].Arguments, cases[0].Name
			}
		}
	}
	if kind == spec.TemplateKind {
		var cases []spec.Case
		if cases, err = e.spec.TemplateCases(card); err == nil {
			args = cases[0].Arguments
		}
		files, _ := e.spec.CardFiles(card)
		for _, f := range files {
			fctx, cancel := context.WithTimeout(ctx, FileTimeout)
			data, ferr := readNamedFile(fctx, c, srv, name, f)
			cancel()
			if ferr == nil && f.Role == "layout" {
				ferr = e.spec.CheckTemplatePackage(card, data)
			}
			if ferr != nil {
				return 0, ferr.Error()
			}
		}
	}
	if err != nil {
		return 0, err.Error()
	}
	args, _ = e.fitPlugin(srv, name, args)
	*tried = spec.ArgumentsLanguage(args)
	_, limit := e.expects(t, args)
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := time.Now()
	var raw json.RawMessage
	if c != nil {
		raw, err = c.callTool(tctx, name, args)
	} else {
		raw, err = callOnce(tctx, srv, name, args)
	}
	secs := time.Since(start).Seconds()
	if err != nil {
		return secs, "the call failed: " + err.Error()
	}
	result, files, err := spec.FromMCP(kind, model, raw)
	var te *spec.ToolError
	if errors.As(err, &te) {
		return secs, fmt.Sprintf("it answered the standard sample request with %s (%s)", te.Code, te.Message)
	} else if err != nil {
		return secs, err.Error()
	}
	if kind == spec.TemplateKind {
		problem, _ := checkTemplateResult(ctx, card, result, files)
		return secs, problem
	}
	if kind == spec.RenderKind {
		problem, _ := checkRenderResult(ctx, e.spec, caseName, args, result, files)
		return secs, problem
	}
	if err := e.spec.CheckOutput(kind, result, files, args); err != nil {
		return secs, err.Error()
	}
	if p, _ := pictureProblem(kind, args, files); p != "" {
		return secs, p
	}
	return secs, ""
}

// tryContext asks a tool for the two code words of a text that fills the
// window it states (spec.ContextCase), and says what was wrong; empty when
// it read it all.
func (e *Engine) tryContext(ctx context.Context, c *mcpClient, srv MCPServer, t EnrolledTool, says spec.Context) string {
	cs, err := e.spec.ContextCase(t.Kind, says, t.InputSchema)
	if err != nil {
		return err.Error()
	}
	args, _ := e.fitPlugin(srv, t.Name, cs.Arguments)
	_, limit := e.expects(t, args)
	tctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var raw json.RawMessage
	if c != nil {
		raw, err = c.callTool(tctx, t.Name, args)
	} else {
		raw, err = callOnce(tctx, srv, t.Name, args)
	}
	if err != nil {
		return "the call with a long text failed: " + err.Error()
	}
	result, _, err := spec.FromMCP(t.Kind, t.Model, raw)
	var te *spec.ToolError
	if errors.As(err, &te) {
		return fmt.Sprintf("it answered a text that fits its window with %s (%s). %s", te.Code, te.Message, spec.RealWindow)
	} else if err != nil {
		return "its answer to a long text can't be used: " + err.Error()
	}
	return cs.LostWords(answerText(result))
}

// answerText is the text of a text tool's result.
func answerText(result json.RawMessage) string {
	var r struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(result, &r)
	return r.Text
}

// Remove forgets a server and its tools.
func (e *Engine) Remove(name string) error {
	return e.change(func(c *Config) error {
		found := false
		var servers []MCPServer
		for _, s := range c.Servers {
			if s.Name == name {
				found = true
				continue
			}
			servers = append(servers, s)
		}
		if !found {
			return fmt.Errorf("no server named %q", name)
		}
		var tools []EnrolledTool
		for _, t := range c.Tools {
			if t.Server != name {
				tools = append(tools, t)
			}
		}
		c.Servers, c.Tools = servers, tools
		return nil
	})
}

// Config is the engine's current config.
func (e *Engine) Config() Config { return e.cfg }

func (e *Engine) knownKind(kind string) bool {
	for _, k := range e.spec.Kinds() {
		if k.Kind == kind {
			return true
		}
	}
	return false
}

var errUnchanged = errors.New("nothing to change")

// change changes the config as it is saved now, not as this program read it
// when it started: an add can wait minutes for the person or for sample
// requests, and another command may have saved a change meanwhile.
func (e *Engine) change(f func(*Config) error) error {
	cfg := e.cfg
	for try := 0; ; try++ {
		raw, err := os.ReadFile(filepath.Join(e.home, "config.json"))
		if os.IsNotExist(err) {
			break
		}
		if err == nil {
			var now Config
			if err = json.Unmarshal(raw, &now); err == nil {
				if now.Server == "" {
					now.Server = cfg.Server
				}
				cfg = now
				break
			}
			err = fmt.Errorf("config.json: %w", err)
		}
		if try >= 20 { // another command may have been half way through saving
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	err := f(&cfg)
	if err != nil && !errors.Is(err, errUnchanged) {
		return err
	}
	if e.cfg = cfg; err != nil {
		return nil
	}
	return e.save()
}

func (e *Engine) save() error {
	b, _ := json.MarshalIndent(e.cfg, "", "  ")
	if err := os.MkdirAll(e.home, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(e.home, "config.json"), b, 0o600)
}

// serverName is a short name for a server from its URL or command.
func serverName(s MCPServer) string {
	n := ""
	if u, err := url.Parse(s.URL); err == nil && s.URL != "" {
		n = u.Hostname() + "-" + u.Port()
	} else if p := program(s.Command); len(p) > 0 {
		n = filepath.Base(p[len(p)-1]) // the script, for `python3 server.py`
	}
	n = strings.Trim(regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(strings.ToLower(n), "-"), "-")
	if n == "" {
		n = "mcp"
	}
	return n
}

// program is a command without its flags (arguments starting with -).
func program(cmd []string) []string {
	var p []string
	for i, a := range cmd {
		if i == 0 || !strings.HasPrefix(a, "-") {
			p = append(p, a)
		}
	}
	return p
}

// sameServer is the name of a server already added that is srv: the same
// URL, or the same command apart from its flags; or "".
func (e *Engine) sameServer(srv MCPServer) string {
	for _, s := range e.cfg.Servers {
		switch {
		case srv.URL != "" && strings.TrimRight(s.URL, "/") == strings.TrimRight(srv.URL, "/"):
			return s.Name
		case len(srv.Command) > 0 && slices.Equal(program(s.Command), program(srv.Command)):
			return s.Name
		}
	}
	return ""
}
