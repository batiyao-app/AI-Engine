package adapters

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// openAI serves text.generate and text.transform (text only) through any
// OpenAI-compatible chat server: llama.cpp's llama-server, Ollama, vLLM.
type openAI struct {
	c      Config
	key    string
	client *http.Client
}

func newOpenAI(c Config) (Adapter, error) {
	if c.URL == "" || c.Model == "" {
		return nil, fmt.Errorf("openai adapter needs url and model")
	}
	a := &openAI{c: c, client: &http.Client{Timeout: 5 * time.Minute}}
	if c.APIKeyEnv != "" {
		a.key = os.Getenv(c.APIKeyEnv)
	}
	return a, nil
}

func (a *openAI) Kinds() []string {
	if len(a.c.Kinds) > 0 {
		return a.c.Kinds
	}
	return []string{"text.generate", "text.transform"}
}

func (a *openAI) Model() Model {
	h := a.c.ModelHash
	if h == "" {
		// No weights hash configured: name the model by its id, so the result
		// still says what ran.
		s := sha256.Sum256([]byte(a.c.Model))
		h = hex.EncodeToString(s[:])
	}
	return Model{Name: a.c.Model, Version: "1", Hash: "sha256:" + strings.TrimPrefix(h, "sha256:")}
}

func (a *openAI) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	var in struct {
		Prompt      string `json:"prompt"`
		Instruction string `json:"instruction"`
		Text        string `json:"text"`
		Language    string `json:"language"`
		MaxTokens   int    `json:"max_tokens"`
		Files       []any  `json:"files"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "The request's inputs could not be read."}
	}
	var user string
	switch kind {
	case "text.generate":
		user = in.Prompt
	case "text.transform":
		if len(in.Files) > 0 {
			return nil, &Refused{Code: "UNSUPPORTED", Message: "This host reads text only, not files."}
		}
		user = in.Instruction + "\n\n" + in.Text
	default:
		return nil, &Refused{Code: "UNSUPPORTED", Message: "This host does not offer " + kind + "."}
	}
	if in.MaxTokens == 0 {
		in.MaxTokens = 1024
	}
	msgs := []map[string]string{}
	if in.Language != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": "Answer in the language with tag " + in.Language + "."})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": user})
	payload := map[string]any{"model": a.c.Model, "messages": msgs, "max_tokens": in.MaxTokens, "stream": false}
	// Thinking models (Gemma 4, Qwen 3) can spend the whole token budget
	// reasoning and never answer; ask for the answer directly unless the host
	// turns thinking on (options.thinking = "on").
	if a.c.Options["thinking"] != "on" {
		payload["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(a.c.URL, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.key != "" {
		req.Header.Set("Authorization", "Bearer "+a.key)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("text server: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("text server answered %d", resp.StatusCode)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.Choices) == 0 {
		return nil, fmt.Errorf("text server answered something that is not a chat completion")
	}
	text := strings.TrimSpace(out.Choices[0].Message.Content)
	if text == "" {
		// Never a "completed" with nothing in it.
		return nil, fmt.Errorf("text server returned no answer (finish: %s)", out.Choices[0].FinishReason)
	}
	return &Output{Text: text, Model: a.Model()}, nil
}
