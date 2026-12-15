package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	Features      string // "text,songs" or "1,4"; empty asks, or takes all with Yes
	Yes           bool   // don't ask: offer every feature that can run here
	Force         bool
}

// Setup looks at this machine and the AI servers running on it, lists the
// features (text, pictures, speech, songs, video) with whether each can run
// here, lets the host choose among those that can, and writes config.json.
// It never overwrites a config unless Force is set.
func Setup(home string, o SetupOptions, say func(string)) error {
	path := filepath.Join(home, "config.json")
	if _, err := os.Stat(path); err == nil && !o.Force {
		say("Keeping the existing " + path + " (use --force to choose again).")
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
	if o.TextURL != "" {
		found = append([]Found{{Kind: "openai", URL: o.TextURL, Models: []string{o.TextModel}}}, found...)
	}
	if o.ComfyURL != "" {
		found = append([]Found{{Kind: "comfyui", URL: o.ComfyURL}}, found...)
	}
	sys := DetectSystem(home)
	av := Assess(sys, found)

	say("This machine: " + sys.Describe())
	say("")
	for i, a := range av {
		state := "no: " + a.Why
		switch {
		case a.Ready != "":
			state = "ready: " + a.Ready
		case a.Studio:
			state = "can run here with the Studio bundle (installed separately)"
		}
		say(fmt.Sprintf("  %d. %-42s %s", i+1, a.Feature.Name, state))
	}
	say("")
	var usable []string
	for i, a := range av {
		if a.Usable() {
			usable = append(usable, fmt.Sprint(i+1))
		}
	}
	if len(usable) == 0 {
		return errors.New("nothing can run on this machine yet. Start Ollama, a llama.cpp server or ComfyUI and run setup again")
	}

	var chosen []string
	var err error
	if o.Features != "" || o.Yes {
		if chosen, err = Choose(av, o.Features); err != nil {
			return err
		}
	} else {
		question := fmt.Sprintf("Which should this engine offer? Numbers or names, separated by commas; Enter for all that can run [%s]: ", strings.Join(usable, ","))
		for try := 0; ; try++ {
			if chosen, err = Choose(av, ask(question)); err == nil {
				break
			} else if try == 2 {
				return err
			}
			say(err.Error() + ". Choose again.")
		}
	}
	cfg.Features = chosen
	want := map[string]bool{}
	for _, c := range chosen {
		want[c] = true
	}

	for _, a := range av {
		if !want[a.Feature.ID] || a.Ready == "" {
			continue
		}
		switch a.Feature.ID {
		case "text":
			f := firstFound(found, func(f Found) bool { return f.Kind != "comfyui" })
			model := o.TextModel
			if model == "" {
				model = f.Models[0]
			}
			cfg.Adapters = append(cfg.Adapters, adapters.Config{Type: "openai", URL: f.URL, Model: model, APIKeyEnv: o.TextKeyEnv})
		case "pictures":
			f := firstFound(found, func(f Found) bool { return f.Kind == "comfyui" })
			comfy := adapters.Config{Type: "comfyui", URL: f.URL, Workflow: o.ComfyWorkflow, Model: o.ComfyModel}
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
	}

	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	var kinds []string
	for _, a := range cfg.Adapters {
		if ad, err := adapters.New(a); err == nil {
			kinds = append(kinds, ad.Kinds()...)
		}
	}
	var later []string
	for _, a := range av {
		if want[a.Feature.ID] && a.Ready == "" {
			later = append(later, a.Feature.ID)
		}
	}
	say("Wrote " + path + ".")
	if len(later) > 0 {
		say("Chosen for the Studio bundle: " + strings.Join(later, ", ") + ". They are offered once the bundle is installed on this machine.")
	}
	if len(kinds) == 0 {
		return errors.New("nothing chosen can run yet, so there is nothing to offer. Choose a feature marked ready, or install the Studio bundle first")
	}
	say("This engine offers: " + strings.Join(kinds, ", ") + ".")
	return nil
}

func firstFound(found []Found, ok func(Found) bool) Found {
	for _, f := range found {
		if ok(f) {
			return f
		}
	}
	return Found{}
}

// ask reads one line from the terminal, even when the installer itself is
// being read from a pipe ("curl ... | sh"). With no terminal it answers "".
func ask(question string) string {
	name := "/dev/tty"
	if runtime.GOOS == "windows" {
		name = "CONIN$"
	}
	tty, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return ""
	}
	defer tty.Close()
	fmt.Fprint(tty, question)
	line, _ := bufio.NewReader(tty).ReadString('\n')
	return strings.TrimSpace(line)
}
