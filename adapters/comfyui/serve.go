package comfyui

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

// CallLimit is how long a call may take: the engine drops one at 15
// minutes, and TIMEOUT said sooner scores the same.
var CallLimit = 14*time.Minute + 30*time.Second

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
	Prompt          string `json:"prompt"`
	Image           *file  `json:"image"`
	EndImage        *file  `json:"end_image"`
	Frame           string `json:"frame"`
	DurationS       int    `json:"duration_s"`
	AspectRatio     string `json:"aspect_ratio"`
	ReferenceImages []file `json:"reference_images"`
	Seed            *int64 `json:"seed"`
}

type adapter struct {
	m     *Mapping
	c     *client
	tools tools
	spec  *spec.Spec
}

// Serve runs one of the owner's ComfyUI workflows as a stdio MCP server
// with one tool. Calls may overlap: ComfyUI queues them, and each keeps
// its files apart and deletes them when it ends.
func Serve(ctx context.Context, home, name string, in io.Reader, out io.Writer) error {
	s, err := spec.Load()
	if err != nil {
		return err
	}
	m, err := Load(home, name)
	if err != nil {
		return err
	}
	if err := m.Check(); err != nil {
		return err
	}
	schema, desc, err := m.Schema(s)
	if err != nil {
		return err
	}
	t, err := findTools()
	if err != nil {
		return err
	}
	a := &adapter{m: m, c: newClient(m), tools: t, spec: s}
	list := []map[string]any{{
		"name": m.ToolName(), "description": desc + " (ComfyUI, " + m.Model + ")",
		"inputSchema": schema,
		"_meta":       map[string]any{"batiyao/kind": m.Kind, "batiyao/model": m.Model},
	}}
	if m.Time != nil {
		list[0]["_meta"].(map[string]any)[spec.TimeMeta] = m.Time
	}

	ctx, stopAll := context.WithCancel(ctx)
	defer stopAll()
	var (
		mu      sync.Mutex
		enc     = json.NewEncoder(out)
		running = map[string]context.CancelFunc{}
		wg      sync.WaitGroup
	)
	write := func(v any) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(v)
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), protocol.MaxTask)
	for sc.Scan() {
		var msg struct {
			ID     json.RawMessage `json:"id,omitempty"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		if msg.ID == nil {
			if msg.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				mu.Lock()
				if cancel, ok := running[string(p.RequestID)]; ok {
					cancel()
				}
				mu.Unlock()
			}
			continue // other notifications need no answer
		}
		var result any
		switch msg.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "batiyao-comfyui", "version": "1"}}
		case "ping":
			result = map[string]any{}
		case "tools/list":
			result = map[string]any{"tools": list}
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if p.Name != m.ToolName() {
				result = fail("UNSUPPORTED", "no tool "+p.Name)
				break
			}
			cctx, cancel := context.WithCancel(ctx)
			key := string(msg.ID)
			mu.Lock()
			running[key] = cancel
			mu.Unlock()
			wg.Add(1)
			go func(id json.RawMessage) {
				defer wg.Done()
				res := a.call(cctx, p.Arguments)
				mu.Lock()
				delete(running, key)
				mu.Unlock()
				cancelled := cctx.Err() != nil
				cancel()
				if res == nil || cancelled {
					return // a cancelled call gets no answer
				}
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
			}(msg.ID)
			continue
		default:
			write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32601, "message": "no such method"}})
			continue
		}
		write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}
	stopAll() // the engine has gone: stop the calls, and let them clean up
	wg.Wait()
	return sc.Err()
}

var extFor = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}

func decodePicture(f *file, what string) ([]byte, error) {
	if f == nil {
		return nil, fmt.Errorf("%s is missing", what)
	}
	if _, ok := extFor[f.MimeType]; !ok {
		return nil, fmt.Errorf("%s is %s; this tool takes PNG, JPEG or WebP", what, f.MimeType)
	}
	b, err := base64.StdEncoding.DecodeString(f.Data)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("%s isn't valid base64", what)
	}
	return b, nil
}

func isImage(from string) bool {
	return from == "first_image" || from == "last_image" || refRe.MatchString(from)
}

// endOnly says whether the workflow runs with only an end picture (an
// unlink for first_image): frame last then gives the picture as the last
// frame. Otherwise frame last plays a video that opens on it backwards.
func (m *Mapping) endOnly() bool {
	for _, u := range m.Unlink {
		if u.Unless == "first_image" {
			return true
		}
	}
	return false
}

func shape(aspect string) float64 {
	var w, h float64
	if _, err := fmt.Sscanf(aspect, "%g:%g", &w, &h); err != nil || h == 0 {
		return 1
	}
	return w / h
}

// limit is how long a call may take: half a minute less than the engine
// gives it, so that the answer still goes out and the files are deleted.
func (a *adapter) limit(raw json.RawMessage) time.Duration {
	if a.m.Time == nil {
		return CallLimit
	}
	n, err := a.spec.Expected(a.m.Kind, *a.m.Time, raw, nil)
	if err != nil {
		return CallLimit
	}
	return time.Duration(spec.LimitSeconds(n, n))*time.Second - 30*time.Second
}

// call runs one request. nil means it was cancelled.
func (a *adapter) call(ctx context.Context, raw json.RawMessage) any {
	limit := a.limit(raw)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res, err := a.run(ctx, raw)
	switch {
	case err == nil:
		return res
	case errors.Is(err, context.DeadlineExceeded):
		return fail("TIMEOUT", fmt.Sprintf("ComfyUI didn't finish the video within %d minutes.", int(limit.Minutes())))
	case errors.Is(err, context.Canceled):
		return nil
	}
	var bad *errInput
	if errors.As(err, &bad) {
		return fail("INVALID_INPUT", bad.msg)
	}
	var na *errNotOffered
	if errors.As(err, &na) {
		return fail("UNSUPPORTED", na.msg)
	}
	return fail("INTERNAL", sentence(err.Error())) // the engine logs it for the owner
}

type errInput struct{ msg string }

func (e *errInput) Error() string { return e.msg }

type errNotOffered struct{ msg string }

func (e *errNotOffered) Error() string { return e.msg }

func invalid(format string, v ...any) error { return &errInput{sentence(fmt.Sprintf(format, v...))} }

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "Something went wrong."
	}
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (a *adapter) run(ctx context.Context, raw json.RawMessage) (any, error) {
	m := a.m
	var r args
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, invalid("the arguments don't match the tool's inputSchema")
	}
	if strings.TrimSpace(r.Prompt) == "" {
		return nil, invalid("the prompt is empty")
	}
	frames, ok := m.Frames[fmt.Sprint(r.DurationS)]
	if !ok {
		return nil, invalid("this tool makes %s-second videos only; the request has duration_s %d", joinInts(m.Durations()), r.DurationS)
	}
	seed := int64(0)
	if r.Seed != nil {
		if *r.Seed < 0 || *r.Seed > math.MaxUint32 {
			return nil, invalid("seed is out of range")
		}
		seed = *r.Seed
	} else {
		var b [4]byte
		_, _ = io.ReadFull(randReader, b[:])
		seed = int64(uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]))
	}
	values := map[string]any{"prompt": r.Prompt, "frames": frames, "seed": seed}
	pictures := map[string]*file{}
	var ratio float64
	reverse := false

	tmp, err := os.MkdirTemp("", "batiyao-comfyui-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	switch m.Kind {
	case "video.animate":
		if len(r.ReferenceImages) > 0 || r.AspectRatio != "" {
			return nil, invalid("video.animate takes image, end_image, frame, prompt, duration_s and seed")
		}
		img, err := decodePicture(r.Image, "image")
		if err != nil {
			return nil, &errInput{sentence(err.Error())}
		}
		if r.EndImage != nil {
			if !m.takes("end_image") {
				return nil, invalid("this tool doesn't take end_image")
			}
			if _, err := decodePicture(r.EndImage, "end_image"); err != nil {
				return nil, &errInput{sentence(err.Error())}
			}
		}
		switch r.Frame {
		case "", "first":
			pictures["first_image"] = r.Image
			if r.EndImage != nil {
				pictures["last_image"] = r.EndImage
			}
		case "last":
			if r.EndImage != nil {
				return nil, invalid("with end_image, frame is first")
			}
			if m.endOnly() {
				pictures["last_image"] = r.Image
			} else {
				pictures["first_image"] = r.Image
				reverse = true
			}
		default:
			return nil, invalid("frame is first or last")
		}
		p := filepath.Join(tmp, "picture"+extFor[r.Image.MimeType])
		if err := os.WriteFile(p, img, 0o600); err != nil {
			return nil, err
		}
		pm, err := a.tools.probe(ctx, p)
		if err != nil {
			return nil, invalid("image can't be read as a picture")
		}
		ratio = float64(pm.W) / float64(pm.H)
		values["width"], values["height"] = workflowSize(pm.W, pm.H, m.LongSide)
	case "video.generate":
		if r.Image != nil || r.EndImage != nil || r.Frame != "" {
			return nil, invalid("video.generate takes prompt, reference_images, duration_s, aspect_ratio and seed")
		}
		wh, ok := m.Sizes[r.AspectRatio]
		if !ok {
			return nil, invalid("this tool makes %s videos only; the request has aspect_ratio %q", strings.Join(m.Shapes(), ", "), r.AspectRatio)
		}
		values["width"], values["height"] = wh[0], wh[1]
		ratio = shape(r.AspectRatio)
		if len(r.ReferenceImages) > 0 && !m.takes("reference_images") {
			return nil, invalid("this tool doesn't take reference_images")
		}
		if n := min(m.RefSlots(), 4); len(r.ReferenceImages) > n {
			return nil, invalid("this tool takes at most %d reference pictures; the request has %d", n, len(r.ReferenceImages))
		}
		for i := range r.ReferenceImages {
			f := &r.ReferenceImages[i]
			if _, err := decodePicture(f, fmt.Sprintf("reference picture %d", i+1)); err != nil {
				return nil, &errInput{sentence(err.Error())}
			}
			pictures[fmt.Sprintf("reference_images[%d]", i)] = f
		}
	}

	sub := "batiyao-" + randomID()
	var (
		promptID string
		hist     *history
	)
	defer func() {
		if promptID != "" && ctx.Err() != nil {
			a.c.stop(promptID)
		}
		if err := a.c.forget(sub, promptID, hist); err != nil {
			log.Printf("%s: couldn't delete every file of a call from ComfyUI: %v", m.Name, err)
		}
	}()
	for from, f := range pictures {
		data, _ := base64.StdEncoding.DecodeString(f.Data)
		name := strings.NewReplacer("[", "", "]", "").Replace(from) + extFor[f.MimeType]
		up, err := a.c.upload(ctx, sub, name, data)
		if err != nil {
			return nil, err
		}
		values[from] = up
	}
	g, err := m.prepare(values, sub)
	if err != nil {
		return nil, err
	}
	if promptID, err = a.c.queue(ctx, g); err != nil {
		return nil, err
	}
	if hist, err = a.c.wait(ctx, promptID); err != nil {
		return nil, err
	}
	var made *outFile
	for _, f := range hist.files(m.Output) {
		switch strings.ToLower(filepath.Ext(f.Filename)) {
		case ".mp4", ".webm", ".mov", ".mkv", ".m4v", ".avi", ".gif":
			if made == nil {
				f := f
				made = &f
			}
		}
	}
	if made == nil {
		return nil, fmt.Errorf("node %s made no video: give the node that saves the video as --output", m.Output)
	}
	src := filepath.Join(tmp, "made"+filepath.Ext(made.Filename))
	if err := a.c.fetch(ctx, *made, src); err != nil {
		return nil, err
	}
	dst := filepath.Join(tmp, "video.mp4")
	got, err := a.tools.normalise(ctx, src, dst, ratio, reverse)
	if err != nil {
		return nil, err
	}
	if math.Abs(got.Dur-float64(r.DurationS)) > 1 {
		return nil, fmt.Errorf("the workflow made a %.1f-second video for %d seconds: change the frames for %d (now %d)", got.Dur, r.DurationS, r.DurationS, frames)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": []any{map[string]any{"type": "resource", "resource": map[string]any{
			"uri": "batiyao:result/1", "mimeType": "video/mp4", "blob": base64.StdEncoding.EncodeToString(data)}}},
		"_meta": map[string]any{"batiyao/model": map[string]any{"name": m.Model}},
	}, nil
}

func joinInts(v []int) string {
	var s []string
	for _, n := range v {
		s = append(s, fmt.Sprint(n))
	}
	return strings.Join(s, ", ")
}
