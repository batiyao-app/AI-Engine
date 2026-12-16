package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/batiyao-app/AI-Engine/spec"
)

// Host is the batiyao/host of every tool this adapter offers.
const Host = "external:openai"

var (
	modelTag  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\-]{1,79}$`)
	toolSafe  = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
	inferHTTP = &http.Client{Timeout: 15 * time.Minute}
)

// tool is one tool the adapter offers: a kind with one model.
type tool struct {
	Name, Kind, Slug string
}

func tools(models []Model) []tool {
	var out []tool
	for _, m := range models {
		if !modelTag.MatchString("openai/" + m.Slug) {
			continue // a name Batiyao can't carry
		}
		safe := toolSafe.ReplaceAllString(m.Slug, "_")
		out = append(out,
			tool{Name: "generate_" + safe, Kind: "text.generate", Slug: m.Slug},
			tool{Name: "transform_" + safe, Kind: "text.transform", Slug: m.Slug})
	}
	return out
}

// Serve runs the adapter as an MCP server over stdio. The engine starts it
// fresh for each request and stops it after, so nothing of one request is
// in memory for the next.
func Serve(ctx context.Context, a Account, in io.Reader, out io.Writer) error {
	s, err := spec.Load()
	if err != nil {
		return err
	}
	c, err := Load(a)
	if err != nil {
		return fmt.Errorf("ChatGPT isn't connected: run batiyao-engine add chatgpt --client-id <your OpenAI app's client ID>")
	}
	byName := map[string]tool{}
	var list []map[string]any
	for _, t := range tools(c.Models) {
		k, err := s.MCPKind(t.Kind)
		if err != nil {
			return err
		}
		byName[t.Name] = t
		list = append(list, map[string]any{
			"name": t.Name, "description": k.Description + " (ChatGPT, " + t.Slug + ")",
			"inputSchema": json.RawMessage(k.InputSchema),
			"_meta":       map[string]any{"batiyao/kind": t.Kind, "batiyao/model": "openai/" + t.Slug, "batiyao/host": Host},
		})
	}
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 320<<20)
	for sc.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil {
			continue // notifications need no answer
		}
		var result any
		switch m.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "batiyao-chatgpt", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": list}
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			t, ok := byName[p.Name]
			if !ok {
				result = fail("UNSUPPORTED", "no tool "+p.Name)
			} else {
				result = call(ctx, a, t, p.Arguments)
			}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "no such method"}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
	return sc.Err()
}

func fail(code, message string) any {
	return map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": message}},
		"structuredContent": map[string]any{"code": code, "message": message}}
}

type file struct {
	Data     string `json:"data"`
	MimeType string `json:"mime_type"`
	Name     string `json:"name"`
}

type args struct {
	Prompt      string `json:"prompt"`
	Instruction string `json:"instruction"`
	Text        string `json:"text"`
	Files       []file `json:"files"`
	Language    string `json:"language"`
	MaxTokens   int    `json:"max_tokens"`
}

// request builds one standalone Responses request: store:false, nothing
// that links it to another request (no previous_response_id, conversation,
// user, safety_identifier, cache key, metadata or hosted tools).
func request(t tool, a args) (map[string]any, error) {
	instructions := "Answer directly. Write only the answer."
	if t.Kind == "text.transform" {
		instructions = "Do what the instruction asks with the text and files given. Write only the result."
	}
	if a.Language != "" {
		instructions += " Write in the language with ISO 639-1 code " + a.Language + "."
	}
	var content []map[string]any
	switch t.Kind {
	case "text.generate":
		if strings.TrimSpace(a.Prompt) == "" {
			return nil, errors.New("no prompt")
		}
		content = append(content, map[string]any{"type": "input_text", "text": a.Prompt})
	case "text.transform":
		if strings.TrimSpace(a.Instruction) == "" {
			return nil, errors.New("no instruction")
		}
		content = append(content, map[string]any{"type": "input_text", "text": "Instruction: " + a.Instruction})
		if a.Text != "" {
			content = append(content, map[string]any{"type": "input_text", "text": a.Text})
		}
		for _, f := range a.Files {
			raw, err := base64.StdEncoding.DecodeString(f.Data)
			if err != nil {
				return nil, errors.New("a file isn't valid base64")
			}
			switch f.MimeType {
			case "text/plain":
				if !utf8.Valid(raw) {
					return nil, errors.New("a text file isn't UTF-8")
				}
				content = append(content, map[string]any{"type": "input_text", "text": string(raw)})
			case "image/png", "image/jpeg", "image/webp":
				content = append(content, map[string]any{"type": "input_image", "image_url": "data:" + f.MimeType + ";base64," + f.Data})
			case "application/pdf":
				name := f.Name
				if name == "" {
					name = "document.pdf"
				}
				content = append(content, map[string]any{"type": "input_file", "filename": name, "file_data": "data:application/pdf;base64," + f.Data})
			default:
				return nil, fmt.Errorf("file type %s isn't supported", f.MimeType)
			}
		}
	}
	return map[string]any{
		"model":        t.Slug,
		"instructions": instructions,
		"input":        []any{map[string]any{"role": "user", "content": content}},
		"store":        false,
		"stream":       true,
	}, nil
}

// call runs one request. Nothing of it is logged or written anywhere.
func call(ctx context.Context, acct Account, t tool, raw json.RawMessage) any {
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return fail("INVALID_INPUT", "the arguments could not be read")
	}
	body, err := request(t, a)
	if err != nil {
		return fail("INVALID_INPUT", err.Error())
	}
	if a.MaxTokens <= 0 {
		a.MaxTokens = 1024
	}
	c, err := Refresh(ctx, acct)
	if errors.Is(err, ErrSignedOut) {
		return fail("UNSUPPORTED", "the supplier's ChatGPT sign-in has expired")
	} else if err != nil {
		return fail("INTERNAL", "the ChatGPT sign-in could not be refreshed")
	}
	if c.Route == RouteDevice {
		// ChatGPT's Codex endpoint takes the same standalone request, with
		// the fields its own client always sends: no tools.
		body["tools"], body["tool_choice"], body["parallel_tool_calls"] = []any{}, "auto", false
	}
	b, _ := json.Marshal(body)
	text, perr := respond(ctx, c, b, a.MaxTokens)
	var pe *providerError
	if errors.As(perr, &pe) && pe.Status == http.StatusUnauthorized {
		// The token was turned down: renew it once and try again.
		if c, err = ForceRefresh(ctx, acct, c.AccessToken); err == nil {
			text, perr = respond(ctx, c, b, a.MaxTokens)
		} else if errors.Is(err, ErrSignedOut) {
			return fail("UNSUPPORTED", "the supplier's ChatGPT sign-in has expired")
		}
	}
	if perr != nil {
		if errors.As(perr, &pe) {
			return fail(pe.batiyaoCode(), pe.message())
		}
		if errors.Is(perr, context.DeadlineExceeded) {
			return fail("TIMEOUT", "ChatGPT took too long")
		}
		return fail("INTERNAL", "ChatGPT could not be reached")
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
}

// providerError is an error OpenAI answered with.
type providerError struct {
	Status        int
	Code, Message string
}

func (e *providerError) Error() string {
	return fmt.Sprintf("OpenAI %d %s: %s", e.Status, e.Code, e.Message)
}

func (e *providerError) message() string {
	switch e.batiyaoCode() {
	case "UNSUPPORTED":
		if e.Code == "subscription_sharing_usage_limit_exceeded" || e.Code == "usage_limit_reached" || e.Status == http.StatusTooManyRequests {
			return "the ChatGPT plan's limit is reached (" + e.Code + "); the supplier can manage it at https://chatgpt.com/settings/usage"
		}
		return "ChatGPT can't take this request now (" + e.Code + ")"
	case "TOO_LARGE":
		return "the request is too large for this model"
	case "REFUSED_CONTENT":
		return "ChatGPT refused this request"
	}
	return "ChatGPT failed (" + e.Code + ")"
}

// batiyaoCode maps OpenAI's answer to the standard's error codes. A usage
// or plan limit is UNSUPPORTED: it doesn't count against the supplier.
func (e *providerError) batiyaoCode() string {
	switch {
	case strings.HasPrefix(e.Code, "subscription_sharing_"), strings.HasPrefix(e.Code, "chatpass_"),
		e.Code == "usage_limit_reached", e.Code == "usage_not_included", e.Code == "rate_limit_exceeded",
		e.Status == http.StatusTooManyRequests, e.Status == http.StatusUnauthorized, e.Status == http.StatusForbidden:
		return "UNSUPPORTED"
	case e.Code == "context_length_exceeded", e.Status == http.StatusRequestEntityTooLarge:
		return "TOO_LARGE"
	case strings.Contains(e.Code, "content_policy"), strings.Contains(e.Code, "safety"), e.Code == "content_filter":
		return "REFUSED_CONTENT"
	case e.Status == http.StatusServiceUnavailable:
		return "UNSUPPORTED"
	}
	return "INTERNAL"
}

func readError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	pe := &providerError{Status: resp.StatusCode}
	var e struct {
		Error *struct {
			Code    string `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(b, &e) == nil {
		if e.Error != nil {
			pe.Code, pe.Message = e.Error.Code, e.Error.Message
			if pe.Code == "" {
				pe.Code = e.Error.Type
			}
		} else {
			pe.Message = e.Detail
		}
	}
	if pe.Code == "" {
		pe.Code = fmt.Sprintf("http_%d", resp.StatusCode)
	}
	return pe
}

// respond sends the request and reads the answer from the event stream.
// Only response.completed is success. OpenAI takes no token limit on this
// route, so the person's max_tokens is kept here: the answer stops there.
func respond(ctx context.Context, c *Credentials, body []byte, maxTokens int) (string, error) {
	var req *http.Request
	if c.Route == RouteDevice {
		// No session_id or conversation headers: nothing links two calls.
		req, _ = codexRequest(ctx, c, http.MethodPost, "/responses", bytes.NewReader(body))
		req.Header.Set("OpenAI-Beta", "responses=experimental")
	} else {
		req, _ = http.NewRequestWithContext(ctx, http.MethodPost, APIBase+"/responses", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := inferHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", readError(resp)
	}
	limit := maxTokens * 4 // about four characters a token
	var text strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var data bytes.Buffer
	handle := func() (done bool, err error) {
		defer data.Reset()
		var ev struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Code     string `json:"code"`
			Message  string `json:"message"`
			Response *struct {
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
		}
		if json.Unmarshal(data.Bytes(), &ev) != nil {
			return false, nil
		}
		switch ev.Type {
		case "response.output_text.delta":
			text.WriteString(ev.Delta)
			if utf8.RuneCountInString(text.String()) >= limit {
				return true, nil // the person's limit: stop here
			}
		case "response.completed":
			if strings.TrimSpace(text.String()) == "" {
				return true, &providerError{Status: http.StatusOK, Code: "empty_answer", Message: "ChatGPT answered with no text"}
			}
			return true, nil
		case "response.failed", "response.incomplete":
			pe := &providerError{Status: http.StatusOK, Code: ev.Type}
			if ev.Response != nil && ev.Response.Error != nil {
				pe.Code, pe.Message = ev.Response.Error.Code, ev.Response.Error.Message
			} else if ev.Response != nil && ev.Response.IncompleteDetails != nil {
				if ev.Response.IncompleteDetails.Reason == "max_output_tokens" && text.Len() > 0 {
					return true, nil
				}
				pe.Code = "incomplete_" + ev.Response.IncompleteDetails.Reason
			}
			if strings.HasSuffix(pe.Code, "content_filter") {
				pe.Code = "content_filter"
			}
			return true, pe
		case "error":
			return true, &providerError{Status: http.StatusOK, Code: ev.Code, Message: ev.Message}
		}
		return false, nil
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "" && data.Len() > 0:
			if done, err := handle(); err != nil {
				return "", err
			} else if done {
				return truncate(text.String(), limit), nil
			}
		}
	}
	if data.Len() > 0 {
		if done, err := handle(); err != nil {
			return "", err
		} else if done {
			return truncate(text.String(), limit), nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", &providerError{Status: http.StatusOK, Code: "stream_ended", Message: "the answer ended before it was complete"}
}

func truncate(s string, limit int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:limit]))
}
