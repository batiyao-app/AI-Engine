package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/engine"
	"github.com/batiyao-app/AI-Engine/spec"
)

// notesCommand shows the notes Batiyao last sent about this machine's
// tools (PLATFORM_REQUIREMENTS §161.4: for a machine with no screen or no
// Batiyao app), from the list the engine keeps, so it works offline; or
// dismisses one through the running engine.
func notesCommand(ctx context.Context, e *engine.Engine, args []string) {
	switch {
	case len(args) == 2 && args[0] == "dismiss":
		if err := dismissRunning(ctx, engine.Home(), args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("Dismissed. It stays dismissed; you can open it again on Batiyao.")
		return
	case len(args) > 1 || (len(args) == 1 && args[0] != "--json"):
		fmt.Fprintln(os.Stderr, "usage: batiyao-engine notes [--json] | batiyao-engine notes dismiss <id>")
		os.Exit(2)
	}
	n, err := e.Notes()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(args) == 1 {
		out := map[string]any{"notes": []json.RawMessage{}}
		if n != nil {
			out["notes"], out["received_at"] = n.Notes, n.ReceivedAt
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return
	}
	printBatiyaoNotes(os.Stdout, n)
}

// printBatiyaoNotes lists the notes, act first, then advice, then info.
func printBatiyaoNotes(w io.Writer, n *engine.BatiyaoNotes) {
	if n == nil {
		fmt.Fprintln(w, "Batiyao hasn't sent this engine any notes yet. They come once it connects (engine 0.26.0 or later).")
		return
	}
	at := n.ReceivedAt.Local().Format("2 Jan 2006 15:04")
	heads := n.Heads()
	if len(heads) == 0 {
		fmt.Fprintf(w, "Batiyao has no open notes about this machine's tools (as of %s).\n", at)
		return
	}
	fmt.Fprintf(w, "What Batiyao told you about this machine's tools (as of %s):\n", at)
	for _, level := range []string{spec.LevelAct, spec.LevelAdvice, spec.LevelInfo} {
		for _, h := range heads {
			if noteLevel(h.Level) != level {
				continue
			}
			fmt.Fprintf(w, "\n  %-7s %s: %s\n", level, h.Subject(), h.Text)
			if h.More != "" {
				fmt.Fprintf(w, "          How to fix it: %s\n", h.More)
			}
			fmt.Fprintf(w, "          %s · dismiss: batiyao-engine notes dismiss %s\n", h.Code, h.ID)
		}
	}
	fmt.Fprintln(w, "\n(Advice only: Batiyao lists and chooses tools the same either way.")
	fmt.Fprintln(w, "Each one and how to fix it: https://developer.batiyao.com/ai-engine/notes)")
}

// noteLevel reads a level the engine doesn't know as info (§161.5).
func noteLevel(l string) string {
	if l == spec.LevelAct || l == spec.LevelAdvice {
		return l
	}
	return spec.LevelInfo
}

// dismissRunning asks the running engine of home, through its control API,
// to dismiss a note (PUT /v1/notes/{id}).
func dismissRunning(ctx context.Context, home, id string) error {
	port, err1 := os.ReadFile(filepath.Join(home, portFile))
	token, err2 := os.ReadFile(filepath.Join(home, tokenFile))
	if err1 != nil || err2 != nil {
		return fmt.Errorf("the engine isn't running here: start it (batiyao-engine run), then dismiss")
	}
	hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u := "http://127.0.0.1:" + strings.TrimSpace(string(port)) + "/v1/notes/" + id
	req, _ := http.NewRequestWithContext(hctx, http.MethodPut, u, strings.NewReader(`{"state": "dismissed"}`))
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("the engine isn't running here: start it (batiyao-engine run), then dismiss")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
	if resp.StatusCode == http.StatusNotFound && e.Error == "" {
		return fmt.Errorf("the running engine is older and can't dismiss notes: batiyao-engine update")
	}
	if e.Error == "" {
		e.Error = resp.Status
	}
	return fmt.Errorf("%s", e.Error)
}
