package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/batiyao-app/AI-Engine/protocol"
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
	Window           int // of a text tool's model (Model.Window)
}

// context is what a text tool says of its model (Tool Spec 1.23); nil when
// OpenAI's list didn't say.
func (t tool) context() *spec.Context {
	if t.Window < spec.LeastWindow {
		return nil
	}
	w := min(t.Window, spec.MostWindow)
	return &spec.Context{Window: w, Answer: min(spec.MostAnswer, w/4)}
}

// ImageModel is the picture model a --device-code sign-in offers (Sign in
// with ChatGPT doesn't allow image generation).
const ImageModel = "gpt-image-2"

func tools(c *Credentials) []tool {
	var out []tool
	models := c.Models
	for _, m := range models {
		if !modelTag.MatchString("openai/" + m.Slug) {
			continue // a name Batiyao can't carry
		}
		safe := toolSafe.ReplaceAllString(m.Slug, "_")
		out = append(out,
			tool{Name: "generate_" + safe, Kind: "text.generate", Slug: m.Slug, Window: m.Window},
			tool{Name: "transform_" + safe, Kind: "text.transform", Slug: m.Slug, Window: m.Window})
	}
	if c.Route == RouteDevice && len(out) > 0 {
		out = append(out,
			tool{Name: "generate_image_" + ImageModel, Kind: "image.generate", Slug: ImageModel},
			tool{Name: "edit_image_" + ImageModel, Kind: "image.edit", Slug: ImageModel})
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
	for _, t := range tools(c) {
		k, err := s.MCPKind(t.Kind)
		if err != nil {
			return err
		}
		byName[t.Name] = t
		meta, schema := map[string]any{"batiyao/kind": t.Kind, "batiyao/model": "openai/" + t.Slug, "batiyao/host": Host}, json.RawMessage(k.InputSchema)
		if c := t.context(); c != nil {
			meta[spec.ContextMeta] = c
			if t.Kind == "text.generate" {
				schema = withPrompt(schema, 4*(c.Window-c.Answer))
			}
		}
		list = append(list, map[string]any{
			"name": t.Name, "description": k.Description + " (ChatGPT, " + t.Slug + ")",
			"inputSchema": schema, "_meta": meta,
		})
	}
	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), protocol.MaxTask)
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
				result = call(ctx, a, t, p.Arguments, c.Models)
			}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "no such method"}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
	return sc.Err()
}

// withPrompt lets a prompt be as long as the model reads in English, about
// 4 characters to a token: without it, it would stay at the usual length
// and the window would bring nothing.
func withPrompt(schema json.RawMessage, n int) json.RawMessage {
	var all map[string]any
	if json.Unmarshal(schema, &all) != nil {
		return schema
	}
	props, _ := all["properties"].(map[string]any)
	p, _ := props["prompt"].(map[string]any)
	most, _ := p[spec.Longest].(float64)
	usual, _ := p["maxLength"].(float64)
	if n = min(n, int(most)); n <= int(usual) {
		return schema
	}
	p["maxLength"] = n
	b, err := json.Marshal(all)
	if err != nil {
		return schema
	}
	return b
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
	// image.generate / image.edit
	NegativePrompt string   `json:"negative_prompt"`
	AspectRatio    string   `json:"aspect_ratio"`
	Count          int      `json:"count"`
	Style          string   `json:"style"`
	Images         []file   `json:"images"`
	Mask           *file    `json:"mask"`
	Operation      string   `json:"operation"`
	Strength       *float64 `json:"strength"`
}

// errNotOffered is a part of a kind this tool doesn't do: UNSUPPORTED, so
// Batiyao tries another tool.
type errNotOffered string

func (e errNotOffered) Error() string { return string(e) }

var sizes = map[string]string{"1:1": "1024x1024", "4:5": "1024x1280", "9:16": "1152x2048", "16:9": "2048x1152"}

// shapes says each aspect_ratio in words: on a ChatGPT plan the picture's
// shape may not follow the size asked for (a 1:1 came back 1536 by 1024),
// so the prompt asks for it too.
var shapes = map[string]string{"1:1": "square (1:1)", "4:5": "upright (4:5)", "9:16": "tall (9:16)", "16:9": "wide (16:9)"}

// fitShape makes a PNG picture the shape aspect_ratio asks for (MCP-INTERFACE.md:
// an image.generate result follows it within 2%): one that came back
// another shape keeps its middle, cut to that shape. One that can't be read
// goes back as it came, and Batiyao's checks name it.
func fitShape(data, aspect string) string {
	w, h, _ := strings.Cut(aspect, ":")
	a, _ := strconv.ParseFloat(w, 64)
	b, _ := strconv.ParseFloat(h, 64)
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil || a <= 0 || b <= 0 {
		return data
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return data
	}
	r := img.Bounds()
	want := a / b
	if r.Dy() == 0 || math.Abs(float64(r.Dx())/float64(r.Dy())-want)/want <= 0.005 {
		return data
	}
	cut := r
	if float64(r.Dx())/float64(r.Dy()) > want { // too wide: keep the middle columns
		nw := int(math.Round(float64(r.Dy()) * want))
		cut.Min.X += (r.Dx() - nw) / 2
		cut.Max.X = cut.Min.X + nw
	} else { // too tall: keep the middle rows
		nh := int(math.Round(float64(r.Dx()) / want))
		cut.Min.Y += (r.Dy() - nh) / 2
		cut.Max.Y = cut.Min.Y + nh
	}
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok || cut.Empty() {
		return data
	}
	var out bytes.Buffer
	if png.Encode(&out, sub.SubImage(cut)) != nil {
		return data
	}
	return base64.StdEncoding.EncodeToString(out.Bytes())
}

func dataURL(f file) (string, error) {
	switch f.MimeType {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return "", fmt.Errorf("picture type %s isn't supported", f.MimeType)
	}
	if _, err := base64.StdEncoding.DecodeString(f.Data); err != nil {
		return "", errors.New("a picture isn't valid base64")
	}
	return "data:" + f.MimeType + ";base64," + f.Data, nil
}

// imageRequest builds one standalone picture request on a chat model of
// the plan, with OpenAI's image_generation tool (--device-code only).
func imageRequest(t tool, a args, chatModel string) (map[string]any, error) {
	if strings.TrimSpace(a.Prompt) == "" {
		return nil, errors.New("no prompt")
	}
	prompt := a.Prompt
	if a.Style != "" {
		prompt += "\nStyle: " + a.Style
	}
	if a.NegativePrompt != "" {
		prompt += "\nAvoid: " + a.NegativePrompt
	}
	img := map[string]any{"type": "image_generation", "model": ImageModel, "output_format": "png"}
	content := []map[string]any{}
	switch t.Kind {
	case "image.generate":
		size, ok := sizes[a.AspectRatio]
		if !ok {
			return nil, errors.New("aspect_ratio must be 1:1, 4:5, 9:16 or 16:9")
		}
		img["size"] = size
		prompt += "\nShape: " + shapes[a.AspectRatio] + "."
	case "image.edit":
		if len(a.Images) == 0 {
			return nil, errors.New("no picture to edit")
		}
		op, ok := map[string]string{"": "", "change": "", "restyle": "Restyle the picture: ", "extend": "Extend the picture beyond its edges: "}[a.Operation]
		if !ok {
			return nil, errNotOffered("ChatGPT pictures don't do " + a.Operation)
		}
		if a.Strength != nil && *a.Strength != 0.6 {
			return nil, errNotOffered("ChatGPT pictures can't set the edit strength")
		}
		prompt = op + prompt
		img["size"] = "auto"
		for _, f := range a.Images {
			u, err := dataURL(f)
			if err != nil {
				return nil, err
			}
			content = append(content, map[string]any{"type": "input_image", "image_url": u})
		}
		if a.Mask != nil {
			u, err := dataURL(*a.Mask)
			if err != nil {
				return nil, err
			}
			img["input_image_mask"] = map[string]any{"image_url": u}
		}
	}
	content = append([]map[string]any{{"type": "input_text", "text": prompt}}, content...)
	return map[string]any{
		"model":               chatModel,
		"instructions":        "Make the picture the person asks for.",
		"input":               []any{map[string]any{"role": "user", "content": content}},
		"tools":               []any{img},
		"tool_choice":         map[string]any{"type": "image_generation"},
		"parallel_tool_calls": false,
		"store":               false,
		"stream":              true,
	}, nil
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
func call(ctx context.Context, acct Account, t tool, raw json.RawMessage, models []Model) any {
	var a args
	if err := json.Unmarshal(raw, &a); err != nil {
		return fail("INVALID_INPUT", "the arguments could not be read")
	}
	if strings.HasPrefix(t.Kind, "image.") {
		return callImage(ctx, acct, t, a, models)
	}
	body, err := request(t, a)
	if err != nil {
		return fail("INVALID_INPUT", err.Error())
	}
	if a.MaxTokens <= 0 {
		a.MaxTokens = 1024
	}
	if c := t.context(); c != nil {
		a.MaxTokens = min(a.MaxTokens, c.Answer)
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
	text, _, perr := send(ctx, acct, &c, b, a.MaxTokens, false)
	var pe *providerError
	if errors.As(perr, &pe) && pe.batiyaoCode() == "TOO_LARGE" && len(a.Files) == 0 {
		// The length of a text is never TOO_LARGE: the person can shorten it.
		return fail("INVALID_INPUT", t.tooLong(a))
	}
	if perr != nil {
		return failure(perr)
	}
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
}

// tooLong tells the person that their text is longer than the model reads,
// with about how much of it would fit when that is known.
func (t tool) tooLong(a args) string {
	c, text := t.context(), a.Prompt+a.Instruction+a.Text
	if c == nil {
		return "This is longer than " + t.Slug + " reads at once. Shorten it and try again."
	}
	// Counted carefully, so what it names does fit.
	n := utf8.RuneCountInString(text)
	fits := min(n*9/10, int(float64(n)*float64(c.Window-c.Answer)/float64(max(1, spec.EstimateTokens(text)))))
	return fmt.Sprintf("This is longer than %s reads at once. It takes about %d characters of such a text.", t.Slug, fits/100*100)
}

// send runs one request, renewing a turned-down token once.
func send(ctx context.Context, acct Account, c **Credentials, b []byte, maxTokens int, images bool) (string, []string, error) {
	text, imgs, perr := respond(ctx, *c, b, maxTokens, images)
	var pe *providerError
	if errors.As(perr, &pe) && pe.Status == http.StatusUnauthorized {
		nc, err := ForceRefresh(ctx, acct, (*c).AccessToken)
		if err != nil {
			if errors.Is(err, ErrSignedOut) {
				return "", nil, errSignedOut
			}
			return "", nil, perr
		}
		*c = nc
		text, imgs, perr = respond(ctx, nc, b, maxTokens, images)
	}
	return text, imgs, perr
}

var errSignedOut = errors.New("signed out")

func failure(perr error) any {
	var pe *providerError
	switch {
	case errors.Is(perr, errSignedOut):
		return fail("UNSUPPORTED", "the supplier's ChatGPT sign-in has expired")
	case errors.As(perr, &pe):
		return fail(pe.batiyaoCode(), pe.message())
	case errors.Is(perr, context.DeadlineExceeded):
		return fail("TIMEOUT", "ChatGPT took too long")
	}
	return fail("INTERNAL", "ChatGPT could not be reached")
}

// callImage makes each picture with its own standalone request.
func callImage(ctx context.Context, acct Account, t tool, a args, models []Model) any {
	n := 1
	if t.Kind == "image.generate" && a.Count > 1 {
		n = min(a.Count, 4)
	}
	if len(models) == 0 {
		return fail("UNSUPPORTED", "the ChatGPT plan offers no model")
	}
	if _, err := imageRequest(t, a, models[0].Slug); err != nil {
		if _, ok := err.(errNotOffered); ok {
			return fail("UNSUPPORTED", err.Error())
		}
		return fail("INVALID_INPUT", err.Error())
	}
	c, err := Refresh(ctx, acct)
	if errors.Is(err, ErrSignedOut) {
		return fail("UNSUPPORTED", "the supplier's ChatGPT sign-in has expired")
	} else if err != nil {
		return fail("INTERNAL", "the ChatGPT sign-in could not be refreshed")
	}
	if c.Route != RouteDevice {
		return fail("UNSUPPORTED", "Sign in with ChatGPT doesn't allow image generation")
	}
	var content []any
	m := 0 // the chat model that carries the request
	for len(content) < n {
		body, _ := imageRequest(t, a, models[m].Slug)
		b, _ := json.Marshal(body)
		_, imgs, perr := send(ctx, acct, &c, b, 0, true)
		var pe *providerError
		if errors.As(perr, &pe) && pe.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(pe.Message), "not supported") && m+1 < len(models) {
			m++ // this chat model can't carry it on the plan: the next one
			continue
		}
		if perr != nil {
			return failure(perr)
		}
		for _, d := range imgs {
			if t.Kind == "image.generate" {
				d = fitShape(d, a.AspectRatio)
			}
			content = append(content, map[string]any{"type": "image", "data": d, "mimeType": "image/png"})
		}
	}
	return map[string]any{"content": content[:n]}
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
func respond(ctx context.Context, c *Credentials, body []byte, maxTokens int, images bool) (string, []string, error) {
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
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, readError(resp)
	}
	limit := maxTokens * 4 // about four characters a token
	if images {
		limit = 1 << 30
	}
	var text strings.Builder
	var pics []string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	var data bytes.Buffer
	handle := func() (done bool, err error) {
		defer data.Reset()
		var ev struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
			Item  *struct {
				Type   string `json:"type"`
				Result string `json:"result"`
			} `json:"item"`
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
		case "response.output_item.done":
			if ev.Item != nil && ev.Item.Type == "image_generation_call" && ev.Item.Result != "" {
				// Only real PNG bytes go back (Batiyao checks every file's type).
				if b, err := base64.StdEncoding.DecodeString(ev.Item.Result); err == nil && bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
					pics = append(pics, ev.Item.Result)
				}
			}
		case "response.completed":
			if images {
				if len(pics) == 0 {
					return true, &providerError{Status: http.StatusOK, Code: "no_image", Message: "ChatGPT made no picture"}
				}
				return true, nil
			}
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
				return "", nil, err
			} else if done {
				return truncate(text.String(), limit), pics, nil
			}
		}
	}
	if data.Len() > 0 {
		if done, err := handle(); err != nil {
			return "", nil, err
		} else if done {
			return truncate(text.String(), limit), pics, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", nil, err
	}
	return "", nil, &providerError{Status: http.StatusOK, Code: "stream_ended", Message: "the answer ended before it was complete"}
}

func truncate(s string, limit int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:limit]))
}
