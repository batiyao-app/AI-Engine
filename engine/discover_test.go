package engine

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDialable(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:11434":    "127.0.0.1:11434",
		"*:8188":           "127.0.0.1:8188",
		"[::]:9000":        "127.0.0.1:9000",
		"[::1]:9001":       "127.0.0.1:9001",
		"127.0.0.1:8080":   "127.0.0.1:8080",
		"192.168.1.5:7860": "192.168.1.5:7860",
		"0.0.0.0:22":       "",
		"garbage":          "",
	} {
		got, ok := dialable(in)
		if (want == "") == ok || got != want {
			t.Errorf("dialable(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestProcListeners(t *testing.T) {
	// 0100007F:2CAA is 127.0.0.1:11434 listening; 0A is LISTEN, 01 is ESTABLISHED.
	table := "  sl  local_address rem_address   st\n" +
		"   0: 0100007F:2CAA 00000000:0000 0A 00000000:00000000\n" +
		"   1: 0100007F:1F90 0100007F:D431 01 00000000:00000000\n"
	p := filepath.Join(t.TempDir(), "tcp")
	os.WriteFile(p, []byte(table), 0o600)
	got := procListeners(p)
	if len(got) != 1 || got[0] != "127.0.0.1:11434" {
		t.Fatalf("procListeners = %v", got)
	}
}

func TestIdentify(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tags" {
			json.NewEncoder(w).Encode(map[string]any{"models": []map[string]string{{"name": "qwen2.5:1.5b"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer ollama.Close()
	llama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "gemma"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer llama.Close()
	comfy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/system_stats" {
			json.NewEncoder(w).Encode(map[string]any{"system": map[string]any{"os": "posix"}})
			return
		}
		http.NotFound(w, r)
	}))
	defer comfy.Close()
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()

	c := &http.Client{}
	for url, want := range map[string]string{ollama.URL: "ollama", llama.URL: "openai", comfy.URL: "comfyui", other.URL: ""} {
		f, ok := identify(c, url)
		if want == "" {
			if ok {
				t.Errorf("%s identified as %s", url, f.Kind)
			}
			continue
		}
		if !ok || f.Kind != want {
			t.Errorf("%s = %q, want %q", url, f.Kind, want)
		}
	}
}
