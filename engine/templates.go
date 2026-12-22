package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/batiyao-app/AI-Engine/spec"
)

// Template tools (Tool Spec 1.7): a supplier offers a template as one MCP
// tool of kind template. Its card rides in _meta batiyao/template, its
// inputSchema is the card's slots and its batiyao/model the card's id. The
// engine checks the card, sends Batiyao the card with the tool, and
// checks each sample result against the card's output.

// checkTemplateResult checks a template tool's result against its card:
// the file and its type (and a picture's size) in the spec, then a video's
// size and length with ffprobe, if installed.
func checkTemplateResult(ctx context.Context, card json.RawMessage, result json.RawMessage, files []spec.ResultFile) (problem, warning string) {
	s, err := spec.Load()
	if err != nil {
		return err.Error(), ""
	}
	if err := s.CheckTemplateOutput(card, result, files); err != nil {
		return err.Error(), ""
	}
	if files[0].MimeType != "video/mp4" {
		return "", ""
	}
	_, width, height, maxSeconds, _ := s.TemplateOutput(card)
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		return "", "ffprobe isn't installed here, so the video's size and length weren't checked"
	}
	dir, err := os.MkdirTemp("", "batiyao-template-")
	if err != nil {
		return "", ""
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "result.mp4")
	if os.WriteFile(path, files[0].Data, 0o600) != nil {
		return "", ""
	}
	v, err := probeVideo(ctx, ffprobe, path)
	switch {
	case err != nil:
		return "the video can't be read: " + err.Error(), ""
	case v.width != width || v.height != height:
		return fmt.Sprintf("the video is %d by %d; the card's output is %d by %d", v.width, v.height, width, height), ""
	case v.seconds > float64(maxSeconds)+0.5:
		return fmt.Sprintf("the video is %.1f s; the card's max_seconds is %d", v.seconds, maxSeconds), ""
	case len(v.audio) > 0 && s.TemplateMusic(card) == "none":
		return "the card's music is none, which means no sound track at all; this video has one", ""
	}
	return encodingProblem(v, files[0].Data), ""
}

// listsModel says whether a tool's inputSchema takes model.
func listsModel(schema json.RawMessage) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	_, ok := s.Properties["model"]
	return ok
}

// withModel adds model to a call's arguments.
func withModel(args json.RawMessage, model string) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(args, &m) != nil {
		return args
	}
	m["model"] = model
	b, _ := json.Marshal(m)
	return b
}
