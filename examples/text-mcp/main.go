// Command text-mcp is a reference Batiyao supplier MCP server: text.generate
// and text.transform on any OpenAI-compatible text server (llama.cpp,
// vLLM, Ollama...). It speaks MCP over stdio, so the engine starts it:
//
//	TEXT_URL=http://127.0.0.1:8080 TEXT_MODEL=gemma-4-E4B \
//	  batiyao-engine add -- text-mcp
//
// Env: TEXT_URL (the server), TEXT_MODEL (its model name, also the
// batiyao/model tag), TEXT_KEY (optional bearer key).
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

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
	model := os.Getenv("TEXT_MODEL")
	var tools []map[string]any
	for _, kind := range []string{"text.generate", "text.transform"} {
		d, _ := s.MCPKind(kind)
		tools = append(tools, map[string]any{
			"name": strings.ReplaceAll(kind, ".", "_"), "description": d.Description,
			"inputSchema": json.RawMessage(d.InputSchema),
			"_meta":       map[string]any{"batiyao/kind": kind, "batiyao/model": model},
		})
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
			result = map[string]any{"tools": tools}
		case "tools/call":
			result = call(m.Params, model)
		default:
			_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "no such method"}})
			continue
		}
		_ = out.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
}

func call(params json.RawMessage, model string) any {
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
		a.MaxTokens = 800
	}
	body, _ := json.Marshal(map[string]any{"model": model, "max_tokens": a.MaxTokens,
		"messages":             []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}},
		"chat_template_kwargs": map[string]any{"enable_thinking": false}})
	req, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(os.Getenv("TEXT_URL"), "/")+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if k := os.Getenv("TEXT_KEY"); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return fail("INTERNAL", "the text server could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(data, &r) != nil || len(r.Choices) == 0 || strings.TrimSpace(r.Choices[0].Message.Content) == "" {
		return fail("INTERNAL", fmt.Sprintf("the text server answered %d", resp.StatusCode))
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.TrimSpace(r.Choices[0].Message.Content)}}}
}

func fail(code, message string) any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": message}},
		"structuredContent": map[string]any{"code": code, "message": message}}
}
