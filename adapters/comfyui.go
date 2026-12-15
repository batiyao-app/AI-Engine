package adapters

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// comfyUI serves image.generate through a ComfyUI server the host runs. The
// host gives an API-format workflow file with placeholders, which the adapter
// fills per request: "{{prompt}}", "{{negative_prompt}}", "{{seed}}",
// "{{width}}", "{{height}}" and "{{count}}" (the numeric ones in quotes, as
// strings; they become numbers).
type comfyUI struct {
	c        Config
	workflow string
	client   *http.Client
}

func newComfyUI(c Config) (Adapter, error) {
	if c.URL == "" || c.Workflow == "" || c.Model == "" {
		return nil, fmt.Errorf("comfyui adapter needs url, workflow and model")
	}
	wf, err := os.ReadFile(c.Workflow)
	if err != nil {
		return nil, fmt.Errorf("comfyui workflow: %w", err)
	}
	if !json.Valid(wf) {
		return nil, fmt.Errorf("comfyui workflow %s is not JSON", c.Workflow)
	}
	return &comfyUI{c: c, workflow: string(wf), client: &http.Client{Timeout: 60 * time.Second}}, nil
}

func (a *comfyUI) Kinds() []string {
	if len(a.c.Kinds) > 0 {
		return a.c.Kinds
	}
	return []string{"image.generate"}
}

func (a *comfyUI) Model() Model {
	h := a.c.ModelHash
	if h == "" {
		s := sha256.Sum256([]byte(a.c.Model))
		h = hex.EncodeToString(s[:])
	}
	return Model{Name: a.c.Model, Version: "1", Hash: "sha256:" + strings.TrimPrefix(h, "sha256:")}
}

var sizes = map[string][2]int{"1:1": {1024, 1024}, "4:5": {896, 1120}, "9:16": {768, 1344}, "16:9": {1344, 768}}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func (a *comfyUI) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	if kind != "image.generate" {
		return nil, &Refused{Code: "UNSUPPORTED", Message: "This host does not offer " + kind + "."}
	}
	var in struct {
		Prompt         string `json:"prompt"`
		NegativePrompt string `json:"negative_prompt"`
		AspectRatio    string `json:"aspect_ratio"`
		Count          int    `json:"count"`
		Seed           *int64 `json:"seed"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "The request's inputs could not be read."}
	}
	if in.Count == 0 {
		in.Count = 1
	}
	size, ok := sizes[in.AspectRatio]
	if !ok {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "Unknown aspect ratio."}
	}
	seed := int64(0)
	if in.Seed != nil {
		seed = *in.Seed
	} else {
		n, _ := rand.Int(rand.Reader, big.NewInt(1<<32))
		seed = n.Int64()
	}
	wf := strings.NewReplacer(
		"{{prompt}}", jsonString(in.Prompt),
		"{{negative_prompt}}", jsonString(in.NegativePrompt),
		`"{{seed}}"`, strconv.FormatInt(seed, 10),
		`"{{width}}"`, strconv.Itoa(size[0]),
		`"{{height}}"`, strconv.Itoa(size[1]),
		`"{{count}}"`, strconv.Itoa(in.Count),
	).Replace(a.workflow)
	var graph map[string]any
	if err := json.Unmarshal([]byte(wf), &graph); err != nil {
		return nil, fmt.Errorf("filled workflow is not JSON: %w", err)
	}
	base := strings.TrimSuffix(a.c.URL, "/")
	body, _ := json.Marshal(map[string]any{"prompt": graph, "client_id": "batiyao-engine"})
	var queued struct {
		PromptID string `json:"prompt_id"`
	}
	if err := a.do(ctx, http.MethodPost, base+"/prompt", body, &queued); err != nil {
		return nil, err
	}
	// Wait for the job: ComfyUI lists it under /history once it is done.
	var images []struct{ Filename, Subfolder, Type string }
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
		var hist map[string]struct {
			Outputs map[string]struct {
				Images []struct {
					Filename  string `json:"filename"`
					Subfolder string `json:"subfolder"`
					Type      string `json:"type"`
				} `json:"images"`
			} `json:"outputs"`
			Status struct {
				Completed bool   `json:"completed"`
				StatusStr string `json:"status_str"`
			} `json:"status"`
		}
		if err := a.do(ctx, http.MethodGet, base+"/history/"+queued.PromptID, nil, &hist); err != nil {
			return nil, err
		}
		h, ok := hist[queued.PromptID]
		if !ok {
			continue
		}
		if h.Status.StatusStr == "error" {
			return nil, fmt.Errorf("comfyui reported an error for the job")
		}
		for _, o := range h.Outputs {
			for _, im := range o.Images {
				// "temp" is a PreviewImage node (best: nothing is kept); "output"
				// is a SaveImage node, deleted below when purge_dir is set.
				if im.Type == "output" || im.Type == "temp" {
					images = append(images, struct{ Filename, Subfolder, Type string }{im.Filename, im.Subfolder, im.Type})
				}
			}
		}
		if h.Status.Completed || len(images) > 0 {
			break
		}
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("comfyui finished without an image")
	}
	out := &Output{Model: a.Model()}
	for i, im := range images {
		if i >= in.Count {
			break
		}
		q := url.Values{"filename": {im.Filename}, "subfolder": {im.Subfolder}, "type": {im.Type}}
		data, err := a.get(ctx, base+"/view?"+q.Encode())
		if err != nil {
			return nil, err
		}
		if dir := a.c.Options["purge_dir"]; dir != "" && im.Type == "output" {
			// Purge on delivery: ComfyUI keeps saved outputs on disk.
			_ = os.Remove(filepath.Join(dir, filepath.Base(im.Subfolder), filepath.Base(im.Filename)))
		}
		mt := http.DetectContentType(data)
		if mt != "image/png" && mt != "image/jpeg" {
			return nil, fmt.Errorf("comfyui returned %s, not a picture", mt)
		}
		ext := ".png"
		if mt == "image/jpeg" {
			ext = ".jpg"
		}
		out.Files = append(out.Files, File{Name: fmt.Sprintf("picture-%d%s", i+1, ext), MimeType: mt, Data: data})
	}
	return out, nil
}

func (a *comfyUI) do(ctx context.Context, method, u string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("comfyui: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("comfyui answered %d: %.200s", resp.StatusCode, data)
	}
	return json.Unmarshal(data, out)
}

func (a *comfyUI) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("comfyui file answered %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 50<<20))
}
