// Package adapters turns a Tool Spec v1 request into a call to software the
// host already runs (an OpenAI-compatible text server, ComfyUI) or that the
// engine downloaded itself (sherpa-onnx speech and transcription on the CPU),
// and its answer into a result.
package adapters

import (
	"context"
	"encoding/json"
	"fmt"
)

// Output is what an adapter produced.
type Output struct {
	Text  string
	Files []File
	Model Model
}

// File is one output file.
type File struct {
	Name     string
	MimeType string
	Data     []byte
	Stem     string
}

// Model names what made the output.
type Model struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Hash    string `json:"hash"` // sha256:...
}

// Adapter runs requests for the kinds it serves.
type Adapter interface {
	Kinds() []string
	Model() Model
	Run(ctx context.Context, kind string, inputs json.RawMessage) (*Output, error)
}

// Config is one adapter as the host configures it.
type Config struct {
	Type      string            `json:"type"` // "openai", "comfyui", "sherpa-tts" or "sherpa-asr"
	URL       string            `json:"url"`
	APIKeyEnv string            `json:"api_key_env,omitempty"`
	Model     string            `json:"model"`
	ModelHash string            `json:"model_hash,omitempty"` // sha256 of the weights file, if known
	Workflow  string            `json:"workflow,omitempty"`   // ComfyUI: path to an API-format workflow with placeholders
	Kinds     []string          `json:"kinds,omitempty"`
	Options   map[string]string `json:"options,omitempty"`
}

// New builds an adapter from its config.
func New(c Config) (Adapter, error) {
	switch c.Type {
	case "openai":
		return newOpenAI(c)
	case "comfyui":
		return newComfyUI(c)
	case "wis":
		return newWIS(c)
	case "studio-speech":
		return newStudioSpeech(c)
	case "llamacpp":
		return newLlamaLocal(c)
	case "studio-music":
		return newStudioMusic(c, false)
	case "studio-flash":
		return newStudioMusic(c, true)
	case "sherpa-tts":
		return newSherpa(c, true)
	case "sherpa-asr":
		return newSherpa(c, false)
	}
	return nil, fmt.Errorf("unknown adapter type %q", c.Type)
}

// Refused is an error the person should hear about: the request was not
// allowed (content policy) or not possible on this host.
type Refused struct {
	Code    string // a Tool Spec v1 error code
	Message string
}

func (r *Refused) Error() string { return r.Message }
