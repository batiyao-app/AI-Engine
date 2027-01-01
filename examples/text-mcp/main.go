// Command text-mcp is a reference Batiyao supplier MCP server: text.generate
// and text.transform on any OpenAI-compatible text server (llama.cpp,
// vLLM, Ollama...). It speaks MCP over stdio, so the engine starts it:
//
//	TEXT_URL=http://127.0.0.1:8080 TEXT_MODEL=gemma-4-E4B \
//	  batiyao-engine add -- text-mcp
//
// Env: TEXT_URL (the server), TEXT_MODEL (its model name, also the
// batiyao/model tag), TEXT_KEY (optional bearer key), TEXT_WINDOW (optional:
// the tokens one request may use, question and answer together; with Ollama
// a larger one takes more memory).
//
// It says how much the model reads at once (batiyao/context, Tool Spec
// 1.23), from TEXT_WINDOW or from the server itself: see window.go. A text
// that is too long is refused, never cut.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

type msg struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func main() {
	s, err := spec.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	model := &model{Name: os.Getenv("TEXT_MODEL"), URL: strings.TrimSuffix(os.Getenv("TEXT_URL"), "/"), Key: os.Getenv("TEXT_KEY")}
	if w := os.Getenv("TEXT_WINDOW"); w != "" {
		n, err := strconv.Atoi(w)
		if err != nil || n < spec.LeastWindow || n > spec.MostWindow {
			fmt.Fprintf(os.Stderr, "TEXT_WINDOW is %q; give the tokens, a whole number of %d to %d\n", w, spec.LeastWindow, spec.MostWindow)
			os.Exit(1)
		}
		model.Window = n
	}
	out := json.NewEncoder(os.Stdout)
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 1<<20), 1200<<20) // the largest call the standard allows
	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue // notifications need no answer
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "text-mcp", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": tools(s, model)}
		case "tools/call":
			result = call(m.Params, model)
		default:
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "no such method"}})
			continue
		}
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
}

// tools lists the two tools, with how much the model reads at once when
// that is known.
func tools(s *spec.Spec, m *model) []map[string]any {
	m.look()
	var out []map[string]any
	for _, kind := range []string{"text.generate", "text.transform"} {
		d, _ := s.MCPKind(kind)
		meta := map[string]any{"batiyao/kind": kind, "batiyao/model": m.Name}
		schema := json.RawMessage(d.InputSchema)
		if c := m.context(); c != nil {
			meta[spec.ContextMeta] = c
			schema = withLength(schema, map[string]string{"text.generate": "prompt", "text.transform": "text"}[kind], 4*(c.Window-c.Answer))
		}
		out = append(out, map[string]any{"name": strings.ReplaceAll(kind, ".", "_"), "description": d.Description, "inputSchema": schema, "_meta": meta})
	}
	return out
}

// withLength gives an input the characters the model reads in English,
// about 4 to a token, as its maxLength: Batiyao never sends more. Your
// price covers every length up to it, so give a smaller one if it doesn't.
func withLength(schema json.RawMessage, input string, n int) json.RawMessage {
	var all map[string]any
	_ = json.Unmarshal(schema, &all)
	p := all["properties"].(map[string]any)[input].(map[string]any)
	if most, ok := p[spec.Longest].(float64); ok {
		n = min(n, int(most))
	}
	p["maxLength"] = n
	b, _ := json.Marshal(all)
	return b
}

func call(params json.RawMessage, m *model) any {
	var p struct {
		Name      string `json:"name"`
		Arguments struct {
			Prompt      string `json:"prompt"`
			Text        string `json:"text"`
			Instruction string `json:"instruction"`
			Language    string `json:"language"`
			MaxTokens   int    `json:"max_tokens"`
		} `json:"arguments"`
	}
	_ = json.Unmarshal(params, &p)
	a := p.Arguments
	system := "Answer directly. Write only the answer."
	if a.Language != "" {
		system += " Answer in the language " + a.Language + "."
	}
	user := a.Prompt
	if p.Name == "text_transform" {
		user = a.Instruction + "\n\n" + a.Text
	}
	if a.MaxTokens == 0 {
		a.MaxTokens = 1024
	}
	m.look()
	if c := m.context(); c != nil {
		a.MaxTokens = min(a.MaxTokens, c.Answer)
	}
	text, err := m.ask(system, user, a.MaxTokens)
	var long tooLong
	switch {
	case errors.As(err, &long):
		return fail("INVALID_INPUT", long.Error())
	case err != nil:
		return fail("INTERNAL", err.Error())
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
}

func fail(code, message string) any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": message}},
		"structuredContent": map[string]any{"code": code, "message": message}}
}
