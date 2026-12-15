package adapters

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

// wis serves pictures and video through a WIS (Batiyao Image Service) the
// host runs. WIS keeps its own GPU queue, so the card is shared safely with
// whatever else uses it. One adapter is one WIS model; setup makes one for
// each model WIS has ready. After the result is downloaded the job is
// deleted from WIS (purge on delivery).
type wis struct {
	c      Config
	key    string
	client *http.Client
}

func newWIS(c Config) (Adapter, error) {
	if c.URL == "" || c.Model == "" || len(c.Kinds) == 0 {
		return nil, fmt.Errorf("wis adapter needs url, model and kinds")
	}
	key := os.Getenv(c.APIKeyEnv)
	if c.APIKeyEnv == "" || key == "" {
		return nil, fmt.Errorf("wis adapter needs its key in %s (the env file beside config.json)", c.APIKeyEnv)
	}
	return &wis{c: c, key: key, client: &http.Client{Timeout: 2 * time.Minute}}, nil
}

func (a *wis) Kinds() []string { return a.c.Kinds }

func (a *wis) Model() Model {
	h := sha256.Sum256([]byte("wis:" + a.c.Model))
	return Model{Name: a.c.Model, Version: "wis", Hash: "sha256:" + hex.EncodeToString(h[:])}
}

// Picture sizes per aspect ratio (multiples of 16, about 1 MP), and the
// video models' native buckets.
var (
	wisImageSizes = map[string][2]int{"1:1": {1024, 1024}, "4:5": {896, 1120}, "9:16": {768, 1344}, "16:9": {1344, 768}}
	wisVideoSizes = map[string][2]int{"1:1": {640, 640}, "4:5": {640, 640}, "9:16": {480, 864}, "16:9": {864, 480}}
)

type wisFileIn struct {
	URL      string `json:"url"`
	MimeType string `json:"mime_type"`
}

func (a *wis) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	body := map[string]any{"model": a.c.Model}
	path := "/v1/images"
	switch kind {
	case "image.generate":
		var in struct {
			Prompt, NegativePrompt, AspectRatio, Style string
			Count                                      int
			Seed                                       *int64
		}
		if err := decodeInputs(raw, &in); err != nil {
			return nil, err
		}
		size := wisImageSizes[in.AspectRatio]
		prompt := in.Prompt
		if in.Style != "" {
			prompt += "\nStyle: " + in.Style
		}
		body["prompt"], body["width"], body["height"] = prompt, size[0], size[1]
		if in.NegativePrompt != "" {
			body["negative_prompt"] = in.NegativePrompt
		}
		if in.Count > 0 {
			body["n"] = in.Count
		}
		if in.Seed != nil {
			body["seed"] = *in.Seed
		}
	case "image.edit":
		var in struct {
			Images    []wisFileIn
			Prompt    string
			Operation string
			Mask      *wisFileIn
			Seed      *int64
		}
		if err := decodeInputs(raw, &in); err != nil {
			return nil, err
		}
		if in.Mask != nil || in.Operation == "extend" || in.Operation == "upscale" {
			return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine edits by description; masks, extending and upscaling aren't offered."}
		}
		var refs []map[string]any
		var w, h int
		for i, f := range in.Images {
			data, err := fetchBytes(ctx, f.URL)
			if err != nil {
				return nil, err
			}
			if i == 0 {
				cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
				if err != nil {
					return nil, &Refused{Code: "INVALID_INPUT", Message: "The first picture could not be read."}
				}
				w, h = fitPixels(cfg.Width, cfg.Height, 1<<21)
			}
			refs = append(refs, map[string]any{"b64": base64.StdEncoding.EncodeToString(data), "mime": f.MimeType, "kind": "subject", "role": fmt.Sprintf("picture %d", i+1)})
		}
		prompt := in.Prompt
		if in.Operation == "restyle" {
			prompt = "Redraw picture 1 in this style, keeping its content and composition: " + prompt
		}
		body["prompt"], body["width"], body["height"] = prompt, w, h
		body["reference_images"], body["use_references"] = refs, true
		if in.Operation == "remove_background" {
			body["background"] = "transparent"
		}
		if in.Seed != nil {
			body["seed"] = *in.Seed
		}
	case "video.generate", "video.animate":
		path = "/v1/videos"
		var in struct {
			Prompt, AspectRatio, Frame string
			DurationS                  int
			Image                      *wisFileIn
			Seed                       *int64
		}
		if err := decodeInputs(raw, &in); err != nil {
			return nil, err
		}
		size, ok := wisVideoSizes[in.AspectRatio]
		if !ok {
			size = wisVideoSizes["9:16"]
		}
		body["prompt"], body["seconds"] = in.Prompt, in.DurationS
		if in.Image != nil {
			if in.Frame == "last" {
				return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine animates from a first frame only."}
			}
			data, err := fetchBytes(ctx, in.Image.URL)
			if err != nil {
				return nil, err
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err == nil && in.AspectRatio == "" {
				switch {
				case cfg.Width > cfg.Height*11/10:
					size = wisVideoSizes["16:9"]
				case cfg.Height > cfg.Width*11/10:
					size = wisVideoSizes["9:16"]
				default:
					size = wisVideoSizes["1:1"]
				}
			}
			body["image"] = map[string]any{"b64": base64.StdEncoding.EncodeToString(data), "mime": in.Image.MimeType}
		}
		body["width"], body["height"] = size[0], size[1]
		if in.Seed != nil {
			body["seed"] = *in.Seed
		}
	case "video.speak", "video.motion":
		path = "/v1/videos"
		var in struct {
			Image, Audio, SecondAudio, Video *wisFileIn
			Prompt, AspectRatio              string
			Speakers, Layout                 string
			DurationS                        float64
			Seed                             *int64
		}
		if err := decodeInputs(raw, &in); err != nil {
			return nil, err
		}
		img, err := fetchBytes(ctx, in.Image.URL)
		if err != nil {
			return nil, err
		}
		size := videoSize(in.AspectRatio, img)
		body["prompt"], body["width"], body["height"] = in.Prompt, size[0], size[1]
		body["image"] = map[string]any{"b64": base64.StdEncoding.EncodeToString(img), "mime": in.Image.MimeType}
		if in.DurationS > 0 {
			body["seconds"] = in.DurationS
		}
		if in.Seed != nil {
			body["seed"] = *in.Seed
		}
		if kind == "video.motion" {
			vid, err := fetchBytes(ctx, in.Video.URL)
			if err != nil {
				return nil, err
			}
			body["reference_videos"] = []map[string]any{{"b64": base64.StdEncoding.EncodeToString(vid), "mime": in.Video.MimeType}}
			break
		}
		tracks := []*wisFileIn{in.Audio}
		if in.SecondAudio != nil {
			if !a.has("two_speakers") {
				return nil, &Refused{Code: "UNSUPPORTED", Message: a.c.Model + " lip-syncs one speaker; ask for a model with two."}
			}
			tracks = append(tracks, in.SecondAudio)
			if in.Speakers != "" {
				body["speaker_mode"] = in.Speakers
			}
			if in.Layout != "" {
				body["speaker_layout"] = in.Layout
			}
		}
		var audio []map[string]any
		for _, t := range tracks {
			data, err := fetchBytes(ctx, t.URL)
			if err != nil {
				return nil, err
			}
			audio = append(audio, map[string]any{"b64": base64.StdEncoding.EncodeToString(data), "mime": t.MimeType})
		}
		body["reference_audio"] = audio
	default:
		return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine doesn't offer " + kind + " through WIS."}
	}

	var job wisJob
	if err := a.call(ctx, http.MethodPost, path, body, &job); err != nil {
		return nil, err
	}
	defer a.purge(job.ID)
	for job.Status != "succeeded" {
		switch job.Status {
		case "failed", "cancelled":
			msg := "The picture or video could not be made."
			if job.Error != nil && job.Error.Message != "" {
				msg = job.Error.Message
			}
			return nil, fmt.Errorf("wis job %s %s: %s", job.ID, job.Status, msg)
		}
		select {
		case <-ctx.Done():
			a.cancel(job.ID)
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
		if err := a.call(ctx, http.MethodGet, "/v1/images/"+job.ID, nil, &job); err != nil {
			return nil, err
		}
	}
	out := &Output{Model: a.Model()}
	for i, art := range job.Artifacts {
		data, err := a.download(ctx, art.URL)
		if err != nil {
			return nil, err
		}
		ext := "png"
		if strings.HasPrefix(art.ContentType, "video/") {
			ext = "mp4"
		}
		out.Files = append(out.Files, File{Name: fmt.Sprintf("%s-%d.%s", strings.SplitN(kind, ".", 2)[0], i+1, ext), MimeType: art.ContentType, Data: data})
	}
	if len(out.Files) == 0 {
		return nil, errors.New("wis job finished with nothing to deliver")
	}
	return out, nil
}

// has is whether this WIS model has a capability (from setup's options).
func (a *wis) has(c string) bool {
	for _, x := range strings.Split(a.c.Options["capabilities"], ",") {
		if x == c {
			return true
		}
	}
	return false
}

// videoSize is the native bucket for an aspect ratio, or for the picture's
// own shape when none is asked.
func videoSize(aspect string, img []byte) [2]int {
	if size, ok := wisVideoSizes[aspect]; ok {
		return size
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(img))
	switch {
	case err != nil:
		return wisVideoSizes["9:16"]
	case cfg.Width > cfg.Height*11/10:
		return wisVideoSizes["16:9"]
	case cfg.Height > cfg.Width*11/10:
		return wisVideoSizes["9:16"]
	}
	return wisVideoSizes["1:1"]
}

type wisJob struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Artifacts []struct {
		URL         string `json:"url"`
		ContentType string `json:"content_type"`
	} `json:"artifacts"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// call sends one request to WIS. Its errors become Refused when WIS says
// the request itself was wrong, so the engine isn't benched for them.
func (a *wis) call(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(a.c.URL, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("wis: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if resp.StatusCode == 400 || resp.StatusCode == 413 || resp.StatusCode == 422 {
			return &Refused{Code: "INVALID_INPUT", Message: e.Error.Message}
		}
		return fmt.Errorf("wis %s %s answered %d: %s %s", method, path, resp.StatusCode, e.Error.Code, e.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (a *wis) download(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(a.c.URL, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.key)
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("wis artifact %s: %s", path, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 50<<20))
}

func (a *wis) cancel(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = a.call(ctx, http.MethodDelete, "/v1/images/"+id, nil, nil)
}

// purge deletes the finished job and its files from WIS, so nothing the
// person asked for stays on this machine after delivery.
func (a *wis) purge(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.call(ctx, http.MethodDelete, "/v1/images/"+id+"?purge=true", nil, nil); err != nil {
		log.Printf("wis: could not purge job %s: %v", id, err)
	}
}

// decodeInputs reads a request's inputs, whose keys are snake_case, into a
// struct whose fields are their CamelCase names.
func decodeInputs(raw json.RawMessage, out any) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	camel := map[string]json.RawMessage{}
	for k, v := range m {
		parts := strings.Split(k, "_")
		for i := range parts {
			if parts[i] != "" {
				parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
			}
		}
		camel[strings.Join(parts, "")] = v
	}
	b, _ := json.Marshal(camel)
	return json.Unmarshal(b, out)
}

// fitPixels scales w×h down to at most max pixels, keeping its shape, in
// multiples of 32 (what every WIS model accepts).
func fitPixels(w, h, max int) (int, int) {
	for w*h > max {
		w, h = w*9/10, h*9/10
	}
	w, h = w/32*32, h/32*32
	if w < 256 {
		w = 256
	}
	if h < 256 {
		h = 256
	}
	return w, h
}

// fetchBytes reads a file Batiyao gave (always on api.batiyao.com).
func fetchBytes(ctx context.Context, url string) ([]byte, error) {
	f, err := os.CreateTemp("", "batiyao-input-")
	if err != nil {
		return nil, err
	}
	name := f.Name()
	f.Close()
	defer os.Remove(name)
	if err := fetch(ctx, &http.Client{Timeout: 2 * time.Minute}, url, name); err != nil {
		return nil, err
	}
	return os.ReadFile(name)
}
