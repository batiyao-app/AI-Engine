package comfyui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// client talks to ComfyUI's HTTP API on this machine.
type client struct {
	base string
	dir  string
	hc   *http.Client
}

func newClient(m *Mapping) *client {
	return &client{base: strings.TrimRight(m.URL, "/"), dir: m.Dir, hc: &http.Client{Timeout: 2 * time.Minute}}
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// errComfy is ComfyUI refusing or failing a request; its message names
// nodes and error types, never the request's words.
type errComfy struct{ msg string }

func (e *errComfy) Error() string { return e.msg }

func (c *client) do(ctx context.Context, method, path, ctype string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &errComfy{"ComfyUI isn't answering at " + c.base + ": is it running?"}
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 600<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return b, &errComfy{fmt.Sprintf("ComfyUI answered %s to %s %s%s", resp.Status, method, strings.SplitN(path, "?", 2)[0], nodeErrors(b))}
	}
	return b, nil
}

func (c *client) postJSON(ctx context.Context, path string, v any) ([]byte, error) {
	b, _ := json.Marshal(v)
	return c.do(ctx, "POST", path, "application/json", bytes.NewReader(b))
}

// nodeErrors names the nodes and the kind of error in ComfyUI's refusal
// of a workflow, without its details (which can quote the inputs).
func nodeErrors(b []byte) string {
	var r struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
		NodeErrors map[string]struct {
			Class  string `json:"class_type"`
			Errors []struct {
				Type string `json:"type"`
			} `json:"errors"`
		} `json:"node_errors"`
	}
	if json.Unmarshal(b, &r) != nil {
		return ""
	}
	var parts []string
	for id, n := range r.NodeErrors {
		t := ""
		if len(n.Errors) > 0 {
			t = " " + n.Errors[0].Type
		}
		parts = append(parts, fmt.Sprintf("node %s (%s)%s", id, n.Class, t))
	}
	if len(parts) == 0 && r.Error.Type != "" {
		return ": " + r.Error.Type
	}
	if len(parts) > 0 {
		return ": " + strings.Join(parts, ", ")
	}
	return ""
}

// upload puts a picture in ComfyUI's input folder, under sub, and gives
// the name a LoadImage node takes.
func (c *client) upload(ctx context.Context, sub, name string, data []byte) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, _ := w.CreateFormFile("image", name)
	_, _ = fw.Write(data)
	_ = w.WriteField("subfolder", sub)
	_ = w.WriteField("type", "input")
	_ = w.WriteField("overwrite", "true")
	_ = w.Close()
	b, err := c.do(ctx, "POST", "/upload/image", w.FormDataContentType(), &body)
	if err != nil {
		return "", err
	}
	var r struct{ Name, Subfolder string }
	if json.Unmarshal(b, &r) != nil || r.Name == "" {
		return "", &errComfy{"ComfyUI didn't say where it put an uploaded picture"}
	}
	if r.Subfolder != "" {
		return r.Subfolder + "/" + r.Name, nil
	}
	return r.Name, nil
}

// queue starts a workflow and gives its prompt ID.
func (c *client) queue(ctx context.Context, g nodes) (string, error) {
	b, err := c.postJSON(ctx, "/prompt", map[string]any{"prompt": g, "client_id": "batiyao-engine"})
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"prompt_id"`
	}
	if json.Unmarshal(b, &r) != nil || r.ID == "" {
		return "", &errComfy{"ComfyUI didn't give the workflow a prompt ID" + nodeErrors(b)}
	}
	return r.ID, nil
}

// outFile is one file a workflow's node made.
type outFile struct {
	Filename  string `json:"filename"`
	Subfolder string `json:"subfolder"`
	Type      string `json:"type"`
}

type history struct {
	Outputs map[string]map[string]json.RawMessage `json:"outputs"`
	Status  struct {
		Str       string            `json:"status_str"`
		Completed bool              `json:"completed"`
		Messages  []json.RawMessage `json:"messages"`
	} `json:"status"`
}

// files lists every file a node made (every node with "" ).
func (h *history) files(node string) []outFile {
	var out []outFile
	for id, o := range h.Outputs {
		if node != "" && id != node {
			continue
		}
		for _, raw := range o {
			var list []outFile
			if json.Unmarshal(raw, &list) != nil {
				continue
			}
			for _, f := range list {
				if f.Filename != "" {
					out = append(out, f)
				}
			}
		}
	}
	return out
}

// failure is why a workflow failed: the node and the error's type.
func (h *history) failure() string {
	for _, raw := range h.Status.Messages {
		var m []json.RawMessage
		if json.Unmarshal(raw, &m) != nil || len(m) != 2 {
			continue
		}
		var name string
		_ = json.Unmarshal(m[0], &name)
		if name != "execution_error" {
			continue
		}
		var e struct {
			Node string `json:"node_id"`
			Type string `json:"node_type"`
			Exc  string `json:"exception_type"`
		}
		_ = json.Unmarshal(m[1], &e)
		return fmt.Sprintf("ComfyUI's workflow failed in node %s (%s): %s", e.Node, e.Type, e.Exc)
	}
	return "ComfyUI's workflow failed"
}

// wait polls the workflow's history until it is done.
func (c *client) wait(ctx context.Context, id string) (*history, error) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		b, err := c.do(ctx, "GET", "/history/"+url.PathEscape(id), "", nil)
		if err != nil {
			return nil, err
		}
		var all map[string]*history
		if json.Unmarshal(b, &all) == nil {
			if h, ok := all[id]; ok && h != nil && (h.Status.Completed || h.Status.Str != "" || len(h.Outputs) > 0) {
				if h.Status.Str == "error" {
					return h, &errComfy{h.failure()}
				}
				return h, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// fetch saves a file a node made.
func (c *client) fetch(ctx context.Context, f outFile, to string) error {
	q := url.Values{"filename": {f.Filename}, "subfolder": {f.Subfolder}, "type": {f.Type}}
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/view?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return &errComfy{"ComfyUI didn't hand over the video"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return &errComfy{"ComfyUI answered " + resp.Status + " for the video"}
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(resp.Body, 2<<30))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// stop takes the workflow out of ComfyUI's queue, and interrupts it if it
// is the one running (never someone else's).
func (c *client) stop(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = c.postJSON(ctx, "/queue", map[string]any{"delete": []string{id}})
	b, err := c.do(ctx, "GET", "/queue", "", nil)
	if err != nil {
		return
	}
	var q struct {
		Running [][]json.RawMessage `json:"queue_running"`
	}
	if json.Unmarshal(b, &q) != nil {
		return
	}
	for _, item := range q.Running {
		var running string
		if len(item) > 1 && json.Unmarshal(item[1], &running) == nil && running == id {
			_, _ = c.postJSON(ctx, "/interrupt", map[string]any{"prompt_id": id})
		}
	}
}

// forget deletes everything one call left: the pictures it uploaded, the
// files its workflow made, and its entry in ComfyUI's history.
func (c *client) forget(sub, id string, h *history) error {
	var errs []error
	if id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if _, err := c.postJSON(ctx, "/history", map[string]any{"delete": []string{id}}); err != nil {
			errs = append(errs, err)
		}
		cancel()
	}
	if h != nil {
		for _, f := range h.files("") {
			if p, ok := c.inside(f); ok {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					errs = append(errs, err)
				}
			}
		}
	}
	for _, kind := range []string{"input", "output", "temp"} {
		if err := os.RemoveAll(filepath.Join(c.dir, kind, sub)); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// inside is a made file's path, if it is inside ComfyUI's folder.
func (c *client) inside(f outFile) (string, bool) {
	switch f.Type {
	case "output", "temp", "input":
	default:
		return "", false
	}
	root := filepath.Join(c.dir, f.Type)
	p := filepath.Join(root, f.Subfolder, f.Filename)
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return p, true
}

var randReader = rand.Reader

// Reachable says whether ComfyUI answers at the mapping's address.
func Reachable(ctx context.Context, m *Mapping) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := newClient(m).do(ctx, "GET", "/system_stats", "", nil)
	return err
}
