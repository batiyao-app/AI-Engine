package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters"
)

// SetupOptions override what Setup finds on its own.
type SetupOptions struct {
	Server        string
	TextURL       string
	TextModel     string
	TextKeyEnv    string
	ComfyURL      string
	ComfyWorkflow string
	ComfyModel    string
	Force         bool
}

// Setup writes config.json by looking for the AI servers a host usually
// runs: Ollama (11434) or llama.cpp (8080) for text, ComfyUI (8188) for
// pictures. It never overwrites a config unless Force is set.
func Setup(home string, o SetupOptions, say func(string)) error {
	path := filepath.Join(home, "config.json")
	if _, err := os.Stat(path); err == nil && !o.Force {
		say("Keeping the existing " + path + " (use --force to write a new one).")
		return nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	cfg := Config{Server: o.Server}
	if cfg.Server == "" {
		cfg.Server = "https://api.batiyao.com"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	getJSON := func(u string, out any) bool {
		resp, err := client.Get(u)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(out) == nil
	}

	// Text.
	text := adapters.Config{Type: "openai", URL: o.TextURL, Model: o.TextModel, APIKeyEnv: o.TextKeyEnv}
	if text.URL == "" {
		var tags struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		var models struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		switch {
		case getJSON("http://127.0.0.1:11434/api/tags", &tags) && len(tags.Models) > 0:
			text.URL = "http://127.0.0.1:11434"
			if text.Model == "" {
				text.Model = tags.Models[0].Name
			}
			say("Found Ollama with " + text.Model + " for text.")
		case getJSON("http://127.0.0.1:8080/v1/models", &models) && len(models.Data) > 0:
			text.URL = "http://127.0.0.1:8080"
			if text.Model == "" {
				text.Model = models.Data[0].ID
			}
			say("Found a llama.cpp server with " + text.Model + " for text.")
		}
	}
	if text.URL != "" && text.Model != "" {
		cfg.Adapters = append(cfg.Adapters, text)
	}

	// Pictures.
	comfy := adapters.Config{Type: "comfyui", URL: o.ComfyURL, Workflow: o.ComfyWorkflow, Model: o.ComfyModel}
	if comfy.URL == "" {
		var stats map[string]any
		if getJSON("http://127.0.0.1:8188/system_stats", &stats) {
			comfy.URL = "http://127.0.0.1:8188"
			say("Found ComfyUI for pictures.")
		}
	}
	if comfy.URL != "" {
		if comfy.Workflow == "" {
			comfy.Workflow = filepath.Join(home, "workflow-image.json")
		}
		if comfy.Model == "" {
			comfy.Model = "comfyui"
		}
		if _, err := os.Stat(comfy.Workflow); err == nil {
			cfg.Adapters = append(cfg.Adapters, comfy)
		} else {
			say(fmt.Sprintf("ComfyUI pictures are off until you save an API-format workflow at %s, with {{prompt}}, \"{{seed}}\", \"{{width}}\", \"{{height}}\" and \"{{count}}\" in it, then run setup --force.", comfy.Workflow))
		}
	}

	if len(cfg.Adapters) == 0 {
		return errors.New("no AI server found on this machine. Start Ollama, a llama.cpp server or ComfyUI, or give one with --text-url and --text-model")
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	var kinds []string
	for _, a := range cfg.Adapters {
		ad, err := adapters.New(a)
		if err == nil {
			kinds = append(kinds, ad.Kinds()...)
		}
	}
	say("Wrote " + path + ". This engine offers: " + strings.Join(kinds, ", ") + ".")
	return nil
}
