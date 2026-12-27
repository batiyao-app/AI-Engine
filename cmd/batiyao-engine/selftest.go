package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/batiyao-app/AI-Engine/engine"
)

// selftest runs `batiyao-engine selftest [--json] [server | url | -- command]`.
// While it runs, the running engine of this home (if any) pauses Batiyao's
// requests, so a test never shares the machine with a live request. With
// --json it writes one JSON object per line: "trying" as each call starts,
// "case" as it ends, "line" for anything said, and "done" last.
func selftest(ctx context.Context, e *engine.Engine, args []string) {
	asJSON := len(args) > 0 && args[0] == "--json"
	if asJSON {
		args = args[1:]
	}
	var srv *engine.MCPServer
	name := ""
	if len(args) == 1 && args[0] != "--" && !strings.HasPrefix(args[0], "http://") && !strings.HasPrefix(args[0], "https://") {
		name = args[0]
	} else if len(args) > 0 {
		s, _, err := parseAdd(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err, "\n\n"+usage)
			os.Exit(2)
		}
		srv = &s
	}
	enc := json.NewEncoder(os.Stdout)
	emit := func(event string, v map[string]any) {
		v["event"] = event
		_ = enc.Encode(v)
	}
	say := func(s string) { fmt.Println(s) }
	var each func(engine.CaseReport, bool)
	if asJSON {
		say = func(s string) {
			if !strings.HasPrefix(s, "Trying ") { // "trying" says it
				emit("line", map[string]any{"text": s})
			}
		}
		each = func(r engine.CaseReport, done bool) {
			if !done {
				emit("trying", map[string]any{"tool": r.Tool, "kind": r.Kind, "model": r.Model, "case": r.Case})
				return
			}
			b, _ := json.Marshal(r)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			emit("case", m)
		}
	}
	release := holdRunning(ctx, engine.Home(), say)
	reports, cases, notes, err := e.SelfTestEach(ctx, srv, name, say, each)
	release()
	if err != nil {
		if asJSON {
			emit("error", map[string]any{"message": err.Error()})
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
	if asJSON {
		passed, ok := 0, true
		for _, r := range reports {
			ok = ok && r.Problem == ""
		}
		for _, c := range cases {
			if c.OK {
				passed++
			} else {
				ok = false
			}
		}
		if reports == nil {
			reports = []engine.ToolReport{}
		}
		if cases == nil {
			cases = []engine.CaseReport{}
		}
		for _, n := range notes {
			b, _ := json.Marshal(n)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			emit("note", m)
		}
		emit("done", map[string]any{"ok": ok, "passed": passed, "total": len(cases), "tools": reports, "cases": cases})
		if !ok {
			os.Exit(1)
		}
		return
	}
	ok := printSelfTest(reports, cases)
	printNotes(notes)
	if !ok {
		os.Exit(1)
	}
}

// holdRunning asks the running engine of home, through its control API, to
// pause Batiyao's requests until release is called (POST /v1/hold, held
// as long as the request stays open). Without a running engine it does
// nothing.
func holdRunning(ctx context.Context, home string, say func(string)) (release func()) {
	port, err1 := os.ReadFile(filepath.Join(home, portFile))
	token, err2 := os.ReadFile(filepath.Join(home, tokenFile))
	if err1 != nil || err2 != nil {
		return func() {}
	}
	hctx, cancel := context.WithCancel(ctx)
	req, _ := http.NewRequestWithContext(hctx, http.MethodPost, "http://127.0.0.1:"+strings.TrimSpace(string(port))+"/v1/hold", nil)
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		cancel()
		return func() {} // no engine running here (or an older one)
	}
	// Wait until it has paused (it finishes a running request first).
	held, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		sc := bufio.NewScanner(resp.Body)
		event := ""
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && event == "line":
				var m struct{ Text string }
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &m) == nil {
					say(m.Text)
				}
			case strings.HasPrefix(line, "data: ") && event == "held":
				close(held)
			}
		}
	}()
	select {
	case <-held:
	case <-ctx.Done():
	case <-gone: // the engine ended
	}
	return func() { cancel(); resp.Body.Close() }
}
