package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/batiyao-app/AI-Engine/adapters"
	"github.com/batiyao-app/AI-Engine/protocol"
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

	loadEnv(filepath.Join(home, "env")) // WIS_KEY and other servers' keys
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
		case a.Lite != "":
			state = "can run " + a.Lite
		case a.Studio:
			state = "can run here with the Studio bundle (installed separately)"
		}
		say(fmt.Sprintf("  %d. %-42s %s", i+1, a.Feature.Name, state))
		if a.Hint != "" {
			say(fmt.Sprintf("     %-42s (%s)", "", a.Hint))
		}
	}
	say("")
	var usable []string
	for i, a := range av {
		if a.Usable() {
			usable = append(usable, fmt.Sprint(i+1))
		}
	}
	if len(usable) == 0 {
		return errors.New("nothing can run on this machine yet")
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
		case "pictures", "video":
			if w := firstFound(found, func(f Found) bool { return f.Kind == "wis" && len(f.WIS) > 0 }); w.URL != "" {
				cfg.Adapters = append(cfg.Adapters, wisAdapters(w, a.Feature.ID)...)
				continue
			}
			if a.Feature.ID == "video" {
				continue
			}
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

	// Speech with Story Studio's voice models, when they run here and WIS
	// can lend the card.
	if want["speech"] && sys.Studio.speechReady() && sys.FFmpeg {
		w := firstFound(found, func(f Found) bool { return f.Kind == "wis" })
		cfg.Adapters = append(cfg.Adapters, adapters.Config{Type: "studio-speech", Model: "studio-voices", Options: map[string]string{
			"tts": sys.Studio.TTS, "tts_my": sys.Studio.TTSMy, "higgs": sys.Studio.Higgs, "vagdhenu": sys.Studio.Vagdhenu,
			"wis": w.URL, "ffmpeg": sys.FFmpegPath}})
		if sys.Studio.Vagdhenu != "" && os.Getenv("VAGDHENU_KEY") == "" {
			say("Sanskrit chant needs Vagdhenu's key in the env file as VAGDHENU_KEY.")
		}
	}

	// Songs with Story Studio's music engines; the lyricist is the text model.
	if want["songs"] && sys.Studio.Music != "" && sys.FFmpeg {
		w := firstFound(found, func(f Found) bool { return f.Kind == "wis" })
		opts := map[string]string{"music": sys.Studio.Music, "tts": sys.Studio.TTS, "wis": w.URL, "ffmpeg": sys.FFmpegPath}
		if t := firstFound(found, func(f Found) bool { return f.Kind == "ollama" }); t.URL != "" {
			opts["ollama"], opts["lyric_model"] = t.URL, t.Models[0]
		}
		cfg.Adapters = append(cfg.Adapters, adapters.Config{Type: "studio-music", Model: "ace-step-1.5-xl", Options: opts})
		if sys.Studio.Flash != "" {
			f := map[string]string{}
			for k, v := range opts {
				f[k] = v
			}
			delete(f, "music")
			f["flash"] = sys.Studio.Flash
			cfg.Adapters = append(cfg.Adapters, adapters.Config{Type: "studio-flash", Model: "ace-music-flash", Options: f})
		}
	}

	// Speech and transcription on this CPU: the engine fetches what it runs.
	for _, a := range av {
		if !want[a.Feature.ID] || a.Ready != "" || a.Lite == "" {
			continue
		}
		ad, err := installLite(home, a.Feature.ID, say)
		if err != nil {
			return err
		}
		cfg.Adapters = append(cfg.Adapters, ad)
	}

	cfg.MaxConcurrent = protocol.MaxConcurrent(DetectHardware())
	if cfg.MaxConcurrent == 1 {
		say("Requests at once: 1 (consumer hardware never takes more).")
	} else {
		say(fmt.Sprintf("Requests at once: %d (one per data centre GPU).", cfg.MaxConcurrent))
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
		if want[a.Feature.ID] && a.Ready == "" && a.Lite == "" {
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

// installLite downloads what the engine needs to run a feature on this CPU
// and returns its adapter.
func installLite(home, feature string, say func(string)) (adapters.Config, error) {
	if feature == "text" {
		lr, ok := LlamaRuntime()
		if !ok {
			return adapters.Config{}, errors.New("no CPU build for this system")
		}
		rtDir, err := Ensure(home, lr, say)
		if err != nil {
			return adapters.Config{}, err
		}
		m, err := Ensure(home, TextModelSmall, say)
		if err != nil {
			return adapters.Config{}, err
		}
		return adapters.Config{Type: "llamacpp", Model: "qwen3-1.7b", ModelHash: TextModelSmall.SHA256,
			Options: map[string]string{"runtime": rtDir, "model": filepath.Join(m, TextModelSmall.File)}}, nil
	}
	rt, ok := SherpaRuntime()
	if !ok {
		return adapters.Config{}, errors.New("no CPU build for this system")
	}
	rtDir, err := Ensure(home, rt, say)
	if err != nil {
		return adapters.Config{}, err
	}
	switch feature {
	case "speech":
		m, err := Ensure(home, SpeechModel, say)
		if err != nil {
			return adapters.Config{}, err
		}
		return adapters.Config{Type: "sherpa-tts", Model: SpeechModel.Name, ModelHash: SpeechModel.SHA256,
			Options: map[string]string{"runtime": rtDir, "model": m}}, nil
	case "transcription":
		m, err := Ensure(home, TranscribeModel, say)
		if err != nil {
			return adapters.Config{}, err
		}
		vad, err := Ensure(home, VADModel, say)
		if err != nil {
			return adapters.Config{}, err
		}
		ff, err := exec.LookPath("ffmpeg")
		if err != nil {
			return adapters.Config{}, errors.New("transcription needs ffmpeg")
		}
		return adapters.Config{Type: "sherpa-asr", Model: TranscribeModel.Name, ModelHash: TranscribeModel.SHA256,
			Options: map[string]string{"runtime": rtDir, "model": m, "vad": filepath.Join(vad, VADModel.File), "ffmpeg": ff}}, nil
	}
	return adapters.Config{}, fmt.Errorf("no CPU version of %s", feature)
}

// wisAdapters is one adapter per WIS model serving a feature, each offering
// the kinds that model can run.
func wisAdapters(w Found, feature string) []adapters.Config {
	kinds := map[string][]string{"pictures": {"image.generate", "image.edit"}, "video": {"video.generate", "video.animate", "video.speak", "video.motion"}}[feature]
	var out []adapters.Config
	for _, m := range preferredWIS(w.WIS) {
		var ks []string
		for _, k := range kinds {
			for _, id := range WISModelsFor(&w, k) {
				if id == m.ID {
					ks = append(ks, k)
				}
			}
		}
		if len(ks) > 0 {
			out = append(out, adapters.Config{Type: "wis", URL: w.URL, APIKeyEnv: "WIS_KEY", Model: m.ID, Kinds: ks,
				Options: map[string]string{"capabilities": strings.Join(m.Capabilities, ",")}})
		}
	}
	return out
}

// wisPreference is the order the Studio picks WIS models in; the first is
// each kind's default. Anything else follows in WIS's own order.
var wisPreference = []string{"minimax-h3-image", "flux-2-klein-9b", "qwen-image-2.1-turbo", "qwen-image-2.1",
	"nemotron-image", "qwen-image-edit-2511", "qwen-image-2512", "minimax-h3-i2v", "minimax-h3-ref2v", "infinitetalk", "wan2.2-s2v", "wan-animate-2"}

func preferredWIS(models []WISModel) []WISModel {
	rank := func(id string) int {
		for i, p := range wisPreference {
			if p == id {
				return i
			}
		}
		return len(wisPreference)
	}
	out := append([]WISModel(nil), models...)
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].ID) < rank(out[j].ID) })
	return out
}
