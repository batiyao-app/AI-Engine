package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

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
	w, h, secs, err := probeVideo(ctx, ffprobe, path)
	switch {
	case err != nil:
		return "the video can't be read: " + err.Error(), ""
	case w != width || h != height:
		return fmt.Sprintf("the video is %d by %d; the card's output is %d by %d", w, h, width, height), ""
	case secs > float64(maxSeconds)+0.5:
		return fmt.Sprintf("the video is %.1f s; the card's max_seconds is %d", secs, maxSeconds), ""
	}
	return "", ""
}

// probeVideo reads a video's first video stream's size and its length.
func probeVideo(ctx context.Context, ffprobe, path string) (w, h int, secs float64, err error) {
	out, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height:format=duration", "-of", "json", path).Output()
	if err != nil {
		return 0, 0, 0, err
	}
	var p struct {
		Streams []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &p); err != nil || len(p.Streams) == 0 {
		return 0, 0, 0, fmt.Errorf("no video stream")
	}
	secs, err = strconv.ParseFloat(strings.TrimSpace(p.Format.Duration), 64)
	if err != nil || math.IsNaN(secs) {
		return 0, 0, 0, fmt.Errorf("no length")
	}
	return p.Streams[0].Width, p.Streams[0].Height, secs, nil
}
