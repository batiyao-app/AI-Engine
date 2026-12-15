package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

// Setup writes config.json from the AI servers Discover finds on this
// machine (Ollama or an OpenAI-compatible server for text, ComfyUI for
// pictures), whatever ports they use. It never overwrites a config unless
// Force is set.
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
	found := Discover()

	// Text: the first Ollama or OpenAI-compatible server, unless given.
	text := adapters.Config{Type: "openai", URL: o.TextURL, Model: o.TextModel, APIKeyEnv: o.TextKeyEnv}
	if text.URL == "" {
		for _, f := range found {
			if f.Kind == "comfyui" {
				continue
			}
			text.URL = f.URL
			if text.Model == "" {
				text.Model = f.Models[0]
			}
			name := "an OpenAI-compatible server (llama.cpp or similar)"
			if f.Kind == "ollama" {
				name = "Ollama"
			}
			say(fmt.Sprintf("Found %s at %s with %s for text.", name, f.URL, text.Model))
			break
		}
	}
	if text.URL != "" && text.Model != "" {
		cfg.Adapters = append(cfg.Adapters, text)
	}

	// Pictures.
	comfy := adapters.Config{Type: "comfyui", URL: o.ComfyURL, Workflow: o.ComfyWorkflow, Model: o.ComfyModel}
	if comfy.URL == "" {
		for _, f := range found {
			if f.Kind == "comfyui" {
				comfy.URL = f.URL
				say("Found ComfyUI at " + f.URL + " for pictures.")
				break
			}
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
		return errors.New("no AI server found on this machine. Start Ollama, a llama.cpp server or ComfyUI and run setup again")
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
