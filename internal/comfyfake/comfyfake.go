// Package comfyfake is enough of ComfyUI's HTTP API for tests: uploads go
// to input/, a queued workflow makes a test video (ffmpeg's testsrc at 16
// fps, the size and length its node with "length" asks for) in output/,
// under its filename_prefix, and a preview in temp/.
package comfyfake

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Fake is a ComfyUI. Dir is its folder, URL its address.
type Fake struct {
	Dir, URL string

	t        testing.TB
	mu       sync.Mutex
	prompts  []json.RawMessage
	deleted  []string
	queueDel []string
	hang     bool
	refuse   []byte
	done     map[string][]byte
}

// New starts one, or skips the test without ffmpeg and ffprobe.
func New(t testing.TB) *Fake {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
	f := &Fake{t: t, Dir: t.TempDir(), done: map[string][]byte{}}
	for _, d := range []string{"input", "output", "temp"} {
		os.MkdirAll(filepath.Join(f.Dir, d), 0o755)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /system_stats", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"system": {"comfyui_version": "test"}, "devices": []}`))
	})
	mux.HandleFunc("POST /upload/image", func(w http.ResponseWriter, r *http.Request) {
		file, hdr, err := r.FormFile("image")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		sub := r.FormValue("subfolder")
		os.MkdirAll(filepath.Join(f.Dir, "input", sub), 0o755)
		b, _ := io.ReadAll(file)
		os.WriteFile(filepath.Join(f.Dir, "input", sub, hdr.Filename), b, 0o644)
		json.NewEncoder(w).Encode(map[string]string{"name": hdr.Filename, "subfolder": sub, "type": "input"})
	})
	mux.HandleFunc("POST /prompt", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Prompt json.RawMessage `json:"prompt"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.prompts = append(f.prompts, req.Prompt)
		id := fmt.Sprintf("p%d", len(f.prompts))
		hang, refuse := f.hang, f.refuse
		f.mu.Unlock()
		if refuse != nil {
			w.WriteHeader(400)
			w.Write(refuse)
			return
		}
		if !hang {
			f.make(id, req.Prompt)
		}
		json.NewEncoder(w).Encode(map[string]any{"prompt_id": id, "number": 1, "node_errors": map[string]any{}})
	})
	mux.HandleFunc("GET /history/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		h, ok := f.done[r.PathValue("id")]
		f.mu.Unlock()
		if !ok {
			w.Write([]byte("{}"))
			return
		}
		fmt.Fprintf(w, `{%q: %s}`, r.PathValue("id"), h)
	})
	mux.HandleFunc("GET /view", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		http.ServeFile(w, r, filepath.Join(f.Dir, q.Get("type"), q.Get("subfolder"), q.Get("filename")))
	})
	mux.HandleFunc("POST /history", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Delete []string }
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.deleted = append(f.deleted, req.Delete...)
		f.mu.Unlock()
	})
	mux.HandleFunc("POST /queue", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Delete []string }
		json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.queueDel = append(f.queueDel, req.Delete...)
		f.mu.Unlock()
	})
	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"queue_running": [], "queue_pending": []}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	return f
}

// Hang makes workflows never finish; Refuse answers /prompt with 400 and b.
func (f *Fake) Hang()           { f.mu.Lock(); f.hang = true; f.mu.Unlock() }
func (f *Fake) Refuse(b []byte) { f.mu.Lock(); f.refuse = b; f.mu.Unlock() }

// Prompts are the workflows queued, in order.
func (f *Fake) Prompts() []json.RawMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]json.RawMessage(nil), f.prompts...)
}

// Deleted are the history entries deleted; QueueDeleted those taken out
// of the queue.
func (f *Fake) Deleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

func (f *Fake) QueueDeleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queueDel...)
}

// Leftovers are the files in its folder.
func (f *Fake) Leftovers() []string {
	var left []string
	filepath.Walk(f.Dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(f.Dir, p)
			left = append(left, rel)
		}
		return nil
	})
	return left
}

func (f *Fake) make(id string, raw json.RawMessage) {
	var g map[string]struct {
		Inputs map[string]json.RawMessage `json:"inputs"`
	}
	json.Unmarshal(raw, &g)
	var w, h, frames int
	var prefix string
	for _, n := range g {
		if v, ok := n.Inputs["length"]; ok {
			json.Unmarshal(v, &frames)
			json.Unmarshal(n.Inputs["width"], &w)
			json.Unmarshal(n.Inputs["height"], &h)
		}
		if v, ok := n.Inputs["filename_prefix"]; ok {
			json.Unmarshal(v, &prefix)
		}
	}
	sub, name := filepath.Split(prefix)
	os.MkdirAll(filepath.Join(f.Dir, "output", sub), 0o755)
	video := name + "_00001.mp4"
	out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=%dx%d:rate=16", w, h),
		"-frames:v", fmt.Sprint(frames), "-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-metadata", "comment=the workflow and its prompt", filepath.Join(f.Dir, "output", sub, video)).CombinedOutput()
	if err != nil {
		f.t.Errorf("fake ComfyUI's ffmpeg: %v %s", err, out)
	}
	os.WriteFile(filepath.Join(f.Dir, "temp", "preview_"+id+".png"), []byte("png"), 0o644)
	h2, _ := json.Marshal(map[string]any{
		"outputs": map[string]any{"9": map[string]any{
			"gifs":   []any{map[string]string{"filename": video, "subfolder": strings.TrimSuffix(sub, "/"), "type": "output", "format": "video/h264-mp4"}},
			"images": []any{map[string]string{"filename": "preview_" + id + ".png", "subfolder": "", "type": "temp"}},
		}},
		"status": map[string]any{"status_str": "success", "completed": true, "messages": []any{}},
	})
	f.mu.Lock()
	f.done[id] = h2
	f.mu.Unlock()
}

// WanWorkflow is a first-and-last-frame workflow as ComfyUI's Export (API)
// gives it; node 9 saves the video.
const WanWorkflow = `{
 "1": {"class_type": "LoadImage", "inputs": {"image": "owner-start.png"}},
 "2": {"class_type": "LoadImage", "inputs": {"image": "owner-end.png"}},
 "3": {"class_type": "CLIPTextEncode", "inputs": {"text": "the owner's prompt", "clip": ["4", 0]}},
 "4": {"class_type": "CLIPLoader", "inputs": {"clip_name": "umt5.safetensors", "type": "wan"}},
 "5": {"class_type": "WanFirstLastFrameToVideo", "inputs": {"positive": ["3", 0], "start_image": ["1", 0], "end_image": ["2", 0], "width": 832, "height": 480, "length": 81}},
 "6": {"class_type": "KSampler", "inputs": {"seed": 1, "positive": ["5", 0], "latent_image": ["5", 2]}},
 "7": {"class_type": "VAEDecode", "inputs": {"samples": ["6", 0]}},
 "8": {"class_type": "SaveImage", "inputs": {"images": ["7", 0], "filename_prefix": "frames"}},
 "9": {"class_type": "VHS_VideoCombine", "inputs": {"images": ["7", 0], "frame_rate": 16, "filename_prefix": "Wan"}}
}`
