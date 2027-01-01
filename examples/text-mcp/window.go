package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/batiyao-app/AI-Engine/spec"
)

// model is the model on the text server, and how much it reads at once.
type model struct {
	Name, URL, Key string
	Window         int  // tokens for one request, question and answer together; 0: not known
	ollama         bool // asked through Ollama's own API, which takes a size
	looked         bool
}

// context is what the tools say of the model: nil when its window isn't
// known or is smaller than a tool may say. An answer takes at most a
// quarter of it.
func (m *model) context() *spec.Context {
	if m.Window < spec.LeastWindow {
		return nil
	}
	w := min(m.Window, spec.MostWindow)
	return &spec.Context{Window: w, Answer: min(spec.MostAnswer, w/4)}
}

// look asks the server, once, what one request really gets. Never the
// number on the model's card (Ollama's context_length in /api/tags,
// llama.cpp's n_ctx_train): the model may run with far less. A server that
// doesn't answer yet is asked again the next time.
func (m *model) look() {
	if m.looked {
		return
	}
	// llama.cpp: the size of one slot, its whole size shared among them.
	var props struct {
		Settings struct {
			NCtx int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if m.get("/props?model="+url.QueryEscape(m.Name), &props) == nil && props.Settings.NCtx > 0 {
		m.found(props.Settings.NCtx)
		return
	}
	// vLLM, and others that say max_model_len.
	var list struct {
		Data []struct {
			ID  string `json:"id"`
			Len int    `json:"max_model_len"`
		} `json:"data"`
	}
	if m.get("/v1/models", &list) == nil {
		for _, x := range list.Data {
			if x.ID == m.Name && x.Len > 0 {
				m.found(x.Len)
				return
			}
		}
	}
	var version struct {
		Version string `json:"version"`
	}
	if m.get("/api/version", &version) == nil && version.Version != "" {
		m.ollama = true
		if m.Window > 0 {
			m.looked = true // the owner's own size, sent with every request
			return
		}
		// Ollama picks a size when it loads the model and says it then. From
		// now on that size is sent with every request, so it stays.
		if _, _, err := m.post("/api/generate", map[string]any{"model": m.Name}); err != nil {
			return
		}
		var running struct {
			Models []struct {
				Name   string `json:"name"`
				Length int    `json:"context_length"`
			} `json:"models"`
		}
		if m.get("/api/ps", &running) != nil {
			return
		}
		for _, x := range running.Models {
			if x.Name == m.Name || x.Name == m.Name+":latest" {
				m.found(x.Length)
			}
		}
		return
	}
	m.looked = list.Data != nil // it answers, and doesn't say
}

// found keeps the server's own number, or the owner's when that is less.
func (m *model) found(n int) {
	if m.Window == 0 || n < m.Window {
		m.Window = n
	}
	m.looked = true
}

// tooLong is a question the model can't read whole: about how many
// characters of such a text it takes, when the server said enough.
type tooLong int

func (t tooLong) Error() string {
	if t <= 0 {
		return "This is longer than the model reads at once. Shorten it and try again."
	}
	return fmt.Sprintf("This is longer than the model reads at once. It takes about %d characters of such a text.", int(t))
}

// ask gets one answer of at most max tokens. A question that doesn't fit is
// refused (tooLong), never cut.
func (m *model) ask(system, user string, max int) (string, error) {
	messages := []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}}
	path, body := "/v1/chat/completions", map[string]any{"model": m.Name, "max_tokens": max, "messages": messages,
		"chat_template_kwargs": map[string]any{"enable_thinking": false}}
	if m.ollama {
		// Its own API: the OpenAI one takes no size, and both cut a text that
		// is too long unless told not to.
		options := map[string]any{"num_predict": max}
		if m.Window > 0 {
			options["num_ctx"] = m.Window
		}
		path, body = "/api/chat", map[string]any{"model": m.Name, "messages": messages, "stream": false, "think": false,
			"truncate": false, "shift": false, "options": options}
	}
	status, data, err := m.post(path, body)
	if err != nil {
		return "", errors.New("the text server could not be reached")
	}
	if status != http.StatusOK {
		if long, ok := readTooLong(status, data, user, max); ok {
			return "", long
		}
		return "", fmt.Errorf("the text server answered %d", status)
	}
	var r struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	_ = json.Unmarshal(data, &r)
	text := r.Message.Content
	if len(r.Choices) > 0 {
		text = r.Choices[0].Message.Content
	}
	if text = strings.TrimSpace(text); text == "" {
		return "", errors.New("the text server gave no answer")
	}
	return text, nil
}

// readTooLong says whether a server refused a question for its length.
// llama.cpp counts for us: exceed_context_size_error with both numbers.
// vLLM and Ollama say it in words.
func readTooLong(status int, data []byte, user string, max int) (tooLong, bool) {
	if status != http.StatusBadRequest && status != http.StatusRequestEntityTooLarge {
		return 0, false
	}
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	var counted struct {
		Type string `json:"type"`
		Has  int    `json:"n_prompt_tokens"`
		Ctx  int    `json:"n_ctx"`
	}
	_ = json.Unmarshal(data, &e)
	_ = json.Unmarshal(e.Error, &counted)
	if counted.Type == "exceed_context_size_error" {
		if counted.Has <= 0 || counted.Ctx <= max {
			return 0, true
		}
		// A tenth less: the chat's own marks count too.
		n := utf8.RuneCountInString(user) * (counted.Ctx - max) / counted.Has * 9 / 10
		return tooLong(n / 100 * 100), true
	}
	low := strings.ToLower(string(data))
	return 0, strings.Contains(low, "context length") || strings.Contains(low, "context window") || strings.Contains(low, "context size")
}

func (m *model) get(path string, to any) error {
	req, err := http.NewRequest(http.MethodGet, m.URL+path, nil)
	if err != nil {
		return err
	}
	status, data, err := m.do(req, 10*time.Second)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("%s answered %d", path, status)
	}
	return json.Unmarshal(data, to)
}

func (m *model) post(path string, body any) (int, []byte, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, m.URL+path, bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return m.do(req, 10*time.Minute)
}

func (m *model) do(req *http.Request, wait time.Duration) (int, []byte, error) {
	if m.Key != "" {
		req.Header.Set("Authorization", "Bearer "+m.Key)
	}
	resp, err := (&http.Client{Timeout: wait}).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return resp.StatusCode, data, err
}
