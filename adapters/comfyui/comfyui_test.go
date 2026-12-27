package comfyui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/internal/comfyfake"
	"github.com/batiyao-app/AI-Engine/spec"
)

func wanMapping(f *comfyfake.Fake) *Mapping {
	return &Mapping{
		Name: "comfyui", URL: f.URL, Dir: f.Dir, Kind: "video.animate", Model: "wan2.2-flf2v-a14b",
		Workflow: json.RawMessage(comfyfake.WanWorkflow),
		Bind: []Bind{{"3", "text", "prompt"}, {"6", "seed", "seed"}, {"5", "length", "frames"}, {"5", "width", "width"},
			{"5", "height", "height"}, {"1", "image", "first_image"}, {"2", "image", "last_image"}},
		Unlink: []Unlink{{"5", "end_image", "last_image"}, {"5", "start_image", "first_image"}},
		Output: "9", Frames: map[string]int{"5": 81}, LongSide: 832, Takes: []string{"end_image"},
	}
}

func prompt(t *testing.T, f *comfyfake.Fake, i int) nodes {
	t.Helper()
	p := f.Prompts()
	if len(p) <= i {
		t.Fatalf("%d workflows queued", len(p))
	}
	var g nodes
	json.Unmarshal(p[i], &g)
	return g
}

func picture(t *testing.T) map[string]string {
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{uint8(x / 3), uint8(y / 2), 128, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return map[string]string{"data": base64.StdEncoding.EncodeToString(b.Bytes()), "mime_type": "image/png", "name": "kite.png"}
}

// session runs Serve over pipes.
type session struct {
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan error
}

func serve(t *testing.T, home, name string) *session {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{in: inW, out: bufio.NewScanner(outR), done: make(chan error, 1)}
	s.out.Buffer(make([]byte, 1<<20), 64<<20)
	go func() { s.done <- Serve(context.Background(), home, name, inR, outW); outW.Close() }()
	t.Cleanup(func() { inW.Close() })
	return s
}

func (s *session) send(t *testing.T, v any) {
	b, _ := json.Marshal(v)
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

func (s *session) read(t *testing.T) map[string]any {
	t.Helper()
	got := make(chan map[string]any, 1)
	go func() {
		var m map[string]any
		if s.out.Scan() {
			json.Unmarshal(s.out.Bytes(), &m)
		}
		got <- m
	}()
	select {
	case m := <-got:
		return m
	case <-time.After(60 * time.Second):
		t.Fatal("no answer")
		return nil
	}
}

func (s *session) call(t *testing.T, id int, args map[string]any) map[string]any {
	t.Helper()
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": "animate", "arguments": args}})
	m := s.read(t)
	r, _ := m["result"].(map[string]any)
	if r == nil {
		t.Fatalf("no result: %v", m)
	}
	return r
}

func errCode(r map[string]any) string {
	if r["isError"] != true {
		return ""
	}
	sc, _ := r["structuredContent"].(map[string]any)
	return fmt.Sprint(sc["code"], ": ", sc["message"])
}

func TestCheck(t *testing.T) {
	f := comfyfake.New(t)
	good := wanMapping(f)
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what string
		edit func(m *Mapping)
		want string
	}{
		{"another machine", func(m *Mapping) { m.URL = "http://192.168.1.5:8188" }, "must run on this machine"},
		{"no folder", func(m *Mapping) { m.Dir = t.TempDir() }, "no input folder"},
		{"a made-up tag", func(m *Mapping) { m.Model = "Wan" }, "real model"},
		{"the UI format", func(m *Mapping) { m.Workflow = json.RawMessage(`{"nodes": [], "links": []}`) }, "Export (API)"},
		{"no prompt", func(m *Mapping) { m.Bind = m.Bind[1:] }, "nothing takes prompt"},
		{"a missing input", func(m *Mapping) { m.Bind[0].Input = "words" }, `no input "words"`},
		{"a length not offered", func(m *Mapping) { m.Frames = map[string]int{"7": 100} }, "5, 10 or 15"},
		{"reference_images on animate", func(m *Mapping) { m.Takes = []string{"reference_images"} }, "end_image, not"},
		{"a bad name", func(m *Mapping) { m.Name = "my-comfy" }, "isn't a ComfyUI server name"},
	} {
		m := *wanMapping(f)
		c.edit(&m)
		if err := m.Check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
	}
}

// The owner says how long the workflow takes (Tool Spec 1.19): the tool
// states it, and a call may take 5 minutes more, less half a minute for
// its answer.
func TestTime(t *testing.T) {
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	m := wanMapping(comfyfake.New(t))
	a := &adapter{m: m, spec: s}
	if a.limit([]byte(`{"duration_s":5}`)) != CallLimit {
		t.Error("without a time a call doesn't end at CallLimit")
	}
	m.Time = &spec.Time{FixedS: 60, Per: map[string]float64{"duration_s": 200}}
	if _, _, err := m.Schema(s); err != nil {
		t.Error(err)
	}
	if got, want := a.limit([]byte(`{"duration_s":5,"prompt":"a kite"}`)), 1330*time.Second; got != want {
		t.Errorf("a call may take %v, want %v", got, want)
	}
	for _, bad := range []spec.Time{{FixedS: -1}, {FixedS: 4000}, {FixedS: 1, Per: map[string]float64{"seed": 1}}} {
		m.Time = &bad
		if _, _, err := m.Schema(s); err == nil || !strings.Contains(err.Error(), "time: ") {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestToolStatesItsTime(t *testing.T) {
	home := t.TempDir()
	m := wanMapping(comfyfake.New(t))
	m.Time = &spec.Time{FixedS: 60, Per: map[string]float64{"duration_s": 12}}
	if err := Save(home, m); err != nil {
		t.Fatal(err)
	}
	c := serve(t, home, m.Name)
	c.send(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	b, _ := json.Marshal(c.read(t))
	if !strings.Contains(string(b), `"batiyao/time":{"fixed_s":60,"per":{"duration_s":12}}`) {
		t.Errorf("%s", b)
	}
}

func TestAnimate(t *testing.T) {
	f := comfyfake.New(t)
	home := t.TempDir()
	if err := Save(home, wanMapping(f)); err != nil {
		t.Fatal(err)
	}
	s := serve(t, home, "comfyui")
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{}})
	s.read(t)
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	list := s.read(t)
	tools := list["result"].(map[string]any)["tools"].([]any)
	tool := tools[0].(map[string]any)
	schema, _ := json.Marshal(tool["inputSchema"])
	meta, _ := json.Marshal(tool["_meta"])
	if tool["name"] != "animate" || !strings.Contains(string(schema), `"end_image"`) || !strings.Contains(string(schema), `"enum":[5]`) ||
		string(meta) != `{"batiyao/kind":"video.animate","batiyao/model":"wan2.2-flf2v-a14b"}` {
		t.Errorf("tool: %v %s %s", tool["name"], schema, meta)
	}

	// frame first, no end picture: the end picture's node goes, with its link.
	r := s.call(t, 3, map[string]any{"image": picture(t), "prompt": "The kite drifts left", "duration_s": 5})
	if c := errCode(r); c != "" {
		t.Fatal(c)
	}
	g := prompt(t, f, 0)
	if _, ok := g["2"]; ok {
		t.Error("the end picture's node (the owner's picture) is still in the workflow")
	}
	if _, ok := g["8"]; ok {
		t.Error("a node the output doesn't need is still there")
	}
	if _, ok := g["5"].Inputs["end_image"]; ok {
		t.Error("end_image is still linked")
	}
	if got := string(g["3"].Inputs["text"]); got != `"The kite drifts left"` {
		t.Errorf("prompt: %s", got)
	}
	if got := string(g["5"].Inputs["width"]) + "x" + string(g["5"].Inputs["height"]); got != "832x624" {
		t.Errorf("asked for %s; the picture is 4:3", got)
	}
	var img, prefix string
	json.Unmarshal(g["1"].Inputs["image"], &img)
	json.Unmarshal(g["9"].Inputs["filename_prefix"], &prefix)
	if !strings.HasPrefix(img, "batiyao-") || !strings.HasSuffix(img, "/first_image.png") || !strings.HasPrefix(prefix, strings.Split(img, "/")[0]+"/") {
		t.Errorf("picture %q, saved as %q", img, prefix)
	}
	content := r["content"].([]any)[0].(map[string]any)["resource"].(map[string]any)
	video, _ := base64.StdEncoding.DecodeString(content["blob"].(string))
	p := filepath.Join(t.TempDir(), "v.mp4")
	os.WriteFile(p, video, 0o600)
	tl, _ := findTools()
	m, err := tl.probe(context.Background(), p)
	if err != nil || m.W != 960 || m.H != 720 || m.FPS != 24 || m.Dur < 4.9 || m.Dur > 5.2 || m.Audio {
		t.Errorf("video %+v %v; want 960x720 at 24 fps, 5 s, no sound", m, err)
	}
	if out, _ := exec.Command("ffprobe", "-v", "error", "-show_entries", "format_tags", "-of", "json", p).Output(); strings.Contains(string(out), "prompt") {
		t.Errorf("the video kept ComfyUI's metadata: %s", out)
	}
	if left := f.Leftovers(); len(left) > 0 || len(f.Deleted()) != 1 {
		t.Errorf("left in ComfyUI: %v; history deleted %v", left, f.Deleted())
	}

	// frame last: this workflow runs without a first picture.
	r = s.call(t, 4, map[string]any{"image": picture(t), "prompt": "The kite lands", "duration_s": 5, "frame": "last"})
	if c := errCode(r); c != "" {
		t.Fatal(c)
	}
	g = prompt(t, f, 1)
	json.Unmarshal(g["2"].Inputs["image"], &img)
	if _, ok := g["1"]; ok || !strings.HasSuffix(img, "/last_image.png") {
		t.Errorf("frame last: first node kept %v, end picture %q", ok, img)
	}
	if _, ok := g["5"].Inputs["start_image"]; ok {
		t.Error("frame last: start_image is still linked")
	}

	// Asking for what it doesn't offer.
	if c := errCode(s.call(t, 5, map[string]any{"image": picture(t), "prompt": "x", "duration_s": 10})); !strings.HasPrefix(c, "INVALID_INPUT") {
		t.Errorf("10 s from a 5 s tool: %s", c)
	}
	if c := errCode(s.call(t, 6, map[string]any{"image": picture(t), "end_image": picture(t), "prompt": "x", "duration_s": 5, "frame": "last"})); !strings.HasPrefix(c, "INVALID_INPUT") {
		t.Errorf("end_image with frame last: %s", c)
	}
	if left := f.Leftovers(); len(left) > 0 {
		t.Errorf("left in ComfyUI: %v", left)
	}
}

// A workflow that makes the wrong length is the owner's to fix: INTERNAL,
// and it says which setting.
func TestWrongLength(t *testing.T) {
	f := comfyfake.New(t)
	home := t.TempDir()
	m := wanMapping(f)
	m.Frames = map[string]int{"5": 40}
	if err := Save(home, m); err != nil {
		t.Fatal(err)
	}
	s := serve(t, home, "comfyui")
	if c := errCode(s.call(t, 1, map[string]any{"image": picture(t), "prompt": "x", "duration_s": 5})); !strings.HasPrefix(c, "INTERNAL") || !strings.Contains(c, "change the frames for 5 (now 40)") {
		t.Errorf("got %q", c)
	}
}

// ComfyUI refusing the workflow: INTERNAL, naming the nodes but none of
// what ComfyUI quoted.
func TestRefused(t *testing.T) {
	f := comfyfake.New(t)
	f.Refuse([]byte(`{"error": {"type": "prompt_outputs_failed_validation", "message": "Prompt outputs failed validation"}, "node_errors": {"3": {"class_type": "CLIPTextEncode", "errors": [{"type": "value_not_valid", "details": "The kite drifts left"}]}}}`))
	home := t.TempDir()
	Save(home, wanMapping(f))
	s := serve(t, home, "comfyui")
	c := errCode(s.call(t, 1, map[string]any{"image": picture(t), "prompt": "The kite drifts left", "duration_s": 5}))
	if !strings.HasPrefix(c, "INTERNAL") || !strings.Contains(c, "node 3 (CLIPTextEncode) value_not_valid") || strings.Contains(c, "kite") {
		t.Errorf("got %q", c)
	}
	if left := f.Leftovers(); len(left) > 0 {
		t.Errorf("left in ComfyUI: %v", left)
	}
}

// A cancelled call gets no answer, leaves ComfyUI's queue, and deletes
// its pictures.
func TestCancelled(t *testing.T) {
	f := comfyfake.New(t)
	f.Hang()
	home := t.TempDir()
	Save(home, wanMapping(f))
	s := serve(t, home, "comfyui")
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "animate",
		"arguments": map[string]any{"image": picture(t), "prompt": "x", "duration_s": 5}}})
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if len(f.Prompts()) > 0 {
			break
		}
	}
	s.send(t, map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 7}})
	s.send(t, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "ping"})
	if m := s.read(t); fmt.Sprint(m["id"]) != "8" {
		t.Errorf("after the cancel, got %v first", m)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if len(f.QueueDeleted()) > 0 && len(f.Leftovers()) == 0 {
			return
		}
	}
	t.Errorf("queue deletes %v, left %v", f.QueueDeleted(), f.Leftovers())
}

func TestOutSize(t *testing.T) {
	for _, c := range []struct {
		ratio        float64
		short        int
		wantW, wantH int
	}{
		{9.0 / 16, 480, 720, 1280}, {16.0 / 9, 480, 1280, 720}, {1, 480, 720, 720}, {4.0 / 5, 480, 720, 900},
		{16.0 / 9, 1080, 1920, 1080}, {9.0 / 16, 1440, 1080, 1920},
	} {
		if w, h := outSize(c.ratio, c.short); w != c.wantW || h != c.wantH {
			t.Errorf("outSize(%.3f, %d) = %dx%d, want %dx%d", c.ratio, c.short, w, h, c.wantW, c.wantH)
		}
	}
}

// A reference-to-video workflow: its schema offers only its shapes,
// lengths and number of pictures; a picture this request hasn't got takes
// its node out (never the owner's picture), and a link still needing one
// says which --unlink is missing.
func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "input"), 0o755)
	os.MkdirAll(filepath.Join(dir, "output"), 0o755)
	m := &Mapping{
		Name: "comfyui-refs", URL: "http://127.0.0.1:8188", Dir: dir, Kind: "video.generate", Model: "wan2.1-vace-14b",
		Workflow: json.RawMessage(`{
 "1": {"class_type": "LoadImage", "inputs": {"image": "owner-a.png"}},
 "2": {"class_type": "LoadImage", "inputs": {"image": "owner-b.png"}},
 "3": {"class_type": "ImageBatch", "inputs": {"image1": ["1", 0], "image2": ["2", 0]}},
 "4": {"class_type": "CLIPTextEncode", "inputs": {"text": "x"}},
 "5": {"class_type": "WanVaceToVideo", "inputs": {"positive": ["4", 0], "reference_image": ["3", 0], "width": 480, "height": 832, "length": 81}},
 "9": {"class_type": "SaveVideo", "inputs": {"video": ["5", 0], "filename_prefix": "video/vace"}}
}`),
		Bind: []Bind{{"4", "text", "prompt"}, {"5", "length", "frames"}, {"5", "width", "width"}, {"5", "height", "height"},
			{"1", "image", "reference_images[0]"}, {"2", "image", "reference_images[1]"}},
		Unlink: []Unlink{{"3", "image2", "reference_images[1]"}},
		Output: "9", Frames: map[string]int{"5": 81, "10": 161}, Sizes: map[string][2]int{"9:16": {480, 832}, "16:9": {832, 480}},
		Takes: []string{"reference_images"},
	}
	if err := m.Check(); err != nil {
		t.Fatal(err)
	}
	s, err := spec.Load()
	if err != nil {
		t.Fatal(err)
	}
	schema, _, err := m.Schema(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"enum":["9:16","16:9"]`, `"enum":[5,10]`, `"maxItems":2`} {
		if !strings.Contains(string(schema), want) {
			t.Errorf("schema lacks %s: %s", want, schema)
		}
	}

	g, err := m.prepare(map[string]any{"prompt": "p", "frames": 81, "width": 480, "height": 832, "reference_images[0]": "batiyao-x/a.png"}, "batiyao-x")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g["2"]; ok {
		t.Error("the second picture's node (the owner's picture) is still there")
	}
	if _, ok := g["3"].Inputs["image2"]; ok {
		t.Error("image2 is still linked")
	}
	if got := string(g["9"].Inputs["filename_prefix"]); got != `"batiyao-x/batiyao"` {
		t.Errorf("saved as %s", got)
	}

	// No pictures: node 3 still needs node 1, and nothing unlinks it.
	_, err = m.prepare(map[string]any{"prompt": "p", "frames": 81, "width": 480, "height": 832}, "batiyao-x")
	if err == nil || !strings.Contains(err.Error(), "--unlink 3.image1:reference_images[0]") {
		t.Errorf("no pictures: %v", err)
	}
}
