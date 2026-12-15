package adapters

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// studioMusic makes songs with Story Studio's music engines, as the Studio
// does: ACE-Step 1.5 XL (turbo for songs, covers and repaints, base for
// stems, layers and accompaniment) or, as its own tool, ACE Music Flash.
// When someone asks for a song with vocals but gives no words, the lyricist
// (the host's Ollama model) writes and checks them first, then lets go of
// the card. Every render runs under a WIS GPU lease (1200 s, like the
// Studio's music queue). Audio goes over HTTP; nothing is shared on disk.
//
// Options: "music" or "flash" (container name), "tts" (for reading a
// source's lyrics), "ollama" (URL) and "lyric_model", "wis", "ffmpeg".
type studioMusic struct {
	c     Config
	flash bool
	lease *gpuLease
	http  *http.Client
	sp    *studioSpeech // its ffmpeg and multipart helpers
}

func newStudioMusic(c Config, flash bool) (Adapter, error) {
	name := "music"
	if flash {
		name = "flash"
	}
	if c.Options[name] == "" || c.Options["ffmpeg"] == "" {
		return nil, fmt.Errorf("%s adapter needs options.%s and options.ffmpeg", c.Type, name)
	}
	return &studioMusic{c: c, flash: flash, lease: newGPULease(c.Options["wis"], "WIS_KEY"),
		http: &http.Client{Timeout: 10 * time.Minute}, sp: &studioSpeech{c: c, http: &http.Client{Timeout: 10 * time.Minute}}}, nil
}

func (a *studioMusic) Kinds() []string {
	if a.flash {
		return []string{"music.generate"}
	}
	return []string{"music.generate", "music.extend", "music.restyle", "music.repaint", "music.layer", "music.accompany", "audio.separate"}
}

func (a *studioMusic) Model() Model {
	if a.flash {
		return namedModel("ace-music-flash")
	}
	return namedModel("ace-step-1.5-xl")
}

const (
	aceTurbo = "acestep-v15-xl-turbo"
	aceBase  = "acestep-v15-xl-base"
)

type musicIn struct {
	Prompt        string
	Lyrics        string
	Instrumental  bool
	DurationS     float64
	Language      string
	Bpm           int
	Key           string
	TimeSignature string
	Seed          *int64
	Track         *wisFileIn
	Audio         *wisFileIn
	Strength      *float64
	StartS, EndS  float64
	Part          string
	Instruments   []string
	Stems         []string
}

func (a *studioMusic) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	var in musicIn
	if err := decodeInputs(raw, &in); err != nil {
		return nil, err
	}
	lang := in.Language
	if lang == "" {
		lang = "unknown"
	}
	// Words first, on the host's text model, before the card is taken.
	if kind == "music.generate" && !in.Instrumental && strings.TrimSpace(in.Lyrics) == "" {
		w, err := a.writeLyrics(ctx, in.Prompt, lang, in.DurationS)
		if err != nil {
			return nil, err
		}
		in.Lyrics = w.Lyrics
		in.Prompt = w.Style
		if lang == "unknown" {
			lang = w.Language
		}
	}
	if a.flash {
		return a.flashSong(ctx, in, lang)
	}

	var src []byte
	var srcSeconds float64
	if in.Track != nil || in.Audio != nil {
		f := in.Track
		if f == nil {
			f = in.Audio
		}
		data, err := fetchBytes(ctx, f.URL)
		if err != nil {
			return nil, err
		}
		if src, err = a.sp.ffmpeg(ctx, data, "-vn", "-t", "360", "-ac", "2", "-ar", "48000", "-f", "wav"); err != nil {
			return nil, err
		}
		srcSeconds = wavSeconds(src)
	}
	// A source's own words, when it is re-sung and none were given.
	needsWords := map[string]bool{"music.restyle": true, "music.repaint": true, "music.extend": true}[kind]
	srcLyrics := ""
	if needsWords && strings.TrimSpace(in.Lyrics) == "" {
		srcLyrics = a.songWords(ctx, src)
	}

	form := map[string]string{"audio_format": "mp3", "batch_size": "1", "vocal_language": lang}
	if in.Seed != nil {
		form["use_random_seed"], form["seed"] = "false", strconv.FormatInt(*in.Seed, 10)
	}
	if in.Bpm > 0 {
		form["bpm"] = strconv.Itoa(in.Bpm)
	}
	if in.Key != "" {
		form["key_scale"] = in.Key
	}
	if in.TimeSignature != "" {
		form["time_signature"] = in.TimeSignature
	}
	orWords := func(own, fallback string) string {
		if strings.TrimSpace(own) != "" {
			return own
		}
		if strings.TrimSpace(fallback) != "" {
			return fallback
		}
		return "[Instrumental]"
	}
	var repeated map[string][]string
	switch kind {
	case "music.generate":
		form["thinking"], form["model"], form["prompt"] = "true", aceTurbo, in.Prompt
		form["lyrics"] = orWords(in.Lyrics, "")
		if in.Instrumental {
			form["lyrics"] = "[Instrumental]"
		}
		form["audio_duration"] = strconv.Itoa(int(in.DurationS))
	default:
		sourceForm(form, kind)
		switch kind {
		case "music.restyle":
			if strings.TrimSpace(in.Prompt) == "" {
				return nil, &Refused{Code: "INVALID_INPUT", Message: "Describe the new style for the cover."}
			}
			form["task_type"], form["prompt"], form["lyrics"] = "cover", in.Prompt, orWords(in.Lyrics, srcLyrics)
			strength := 0.5
			if in.Strength != nil {
				strength = *in.Strength
			}
			form["audio_cover_strength"] = strconv.FormatFloat(strength, 'f', 2, 64)
		case "music.repaint":
			if in.EndS-in.StartS < 3 || in.EndS-in.StartS > 90 || in.EndS > srcSeconds+0.5 {
				return nil, &Refused{Code: "INVALID_INPUT", Message: "Repaint a stretch of 3 to 90 seconds inside the track."}
			}
			form["task_type"], form["prompt"], form["lyrics"] = "repaint", styleOr(in.Prompt), orWords(in.Lyrics, srcLyrics)
			form["repainting_start"], form["repainting_end"] = fmt.Sprintf("%.2f", in.StartS), fmt.Sprintf("%.2f", in.EndS)
			form["chunk_mask_mode"], form["repaint_mode"] = "explicit", "balanced"
		case "music.extend":
			add := in.DurationS
			if add < 10 {
				add = 10
			}
			if srcSeconds+add > 360 {
				return nil, &Refused{Code: "TOO_LARGE", Message: "A song can be at most 360 seconds long."}
			}
			words := srcLyrics
			if strings.TrimSpace(in.Lyrics) != "" {
				words = strings.TrimSpace(srcLyrics + "\n\n" + in.Lyrics)
			}
			form["task_type"], form["prompt"], form["lyrics"] = "repaint", styleOr(in.Prompt), orWords(words, "")
			form["repainting_start"], form["repainting_end"] = fmt.Sprintf("%.2f", srcSeconds), fmt.Sprintf("%.2f", srcSeconds+add)
			form["chunk_mask_mode"], form["repaint_mode"] = "explicit", "balanced"
		case "music.layer":
			form["task_type"], form["prompt"], form["track_name"] = "lego", in.Prompt, in.Part
			if (in.Part == "vocals" || in.Part == "backing_vocals") && strings.TrimSpace(in.Lyrics) != "" {
				form["lyrics"] = in.Lyrics
			} else {
				form["lyrics"], form["vocal_language"] = "[Instrumental]", "unknown"
			}
		case "music.accompany":
			form["task_type"], form["prompt"], form["lyrics"] = "complete", in.Prompt, orWords(in.Lyrics, srcLyrics)
			repeated = map[string][]string{"track_classes": in.Instruments}
		case "audio.separate":
			return a.separate(ctx, form, src, in.Stems)
		}
	}

	release, err := a.lease.take(ctx, "engine-music", 20*time.Minute)
	if err != nil {
		return nil, err
	}
	defer release()
	mp3, err := a.render(ctx, form, repeated, src)
	if err != nil {
		return nil, err
	}
	return &Output{Files: []File{{Name: "song.mp3", MimeType: "audio/mpeg", Data: mp3}}, Model: a.Model()}, nil
}

func styleOr(s string) string {
	if strings.TrimSpace(s) == "" {
		return "in the same style as the rest of the song"
	}
	return s
}

// sourceForm is the Studio's settings for a task on someone's track.
func sourceForm(form map[string]string, kind string) {
	form["thinking"], form["use_cot_caption"], form["use_cot_language"] = "false", "false", "false"
	form["shift"], form["audio_cover_strength"], form["cover_noise_strength"] = "3.0", "1.0", "0.0"
	switch kind {
	case "music.layer", "music.accompany", "audio.separate":
		form["model"], form["inference_steps"], form["guidance_scale"] = aceBase, "50", "7.0"
	default:
		form["model"], form["inference_steps"] = aceTurbo, "8"
	}
}

// separate pulls each asked stem out with ACE-Step's extract.
func (a *studioMusic) separate(ctx context.Context, base map[string]string, src []byte, stems []string) (*Output, error) {
	for _, s := range stems {
		if s == "other" {
			return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine separates vocals, drums and bass, not \"other\"."}
		}
	}
	release, err := a.lease.take(ctx, "engine-music", 20*time.Minute)
	if err != nil {
		return nil, err
	}
	defer release()
	out := &Output{Model: a.Model()}
	for _, s := range stems {
		form := map[string]string{}
		for k, v := range base {
			form[k] = v
		}
		form["task_type"], form["prompt"], form["lyrics"], form["track_name"], form["vocal_language"] = "extract", s, "", s, "unknown"
		mp3, err := a.render(ctx, form, nil, src)
		if err != nil {
			return nil, err
		}
		out.Files = append(out.Files, File{Name: s + ".mp3", MimeType: "audio/mpeg", Data: mp3, Stem: s})
	}
	return out, nil
}

// render submits one ACE-Step task and waits for its MP3. A container
// that has just exited for being idle comes back on its own (Docker), so a
// refused connection is retried for up to three minutes.
func (a *studioMusic) render(ctx context.Context, form map[string]string, repeated map[string][]string, src []byte) ([]byte, error) {
	name := a.c.Options["music"]
	var base, taskID string
	deadline := time.Now().Add(3 * time.Minute)
	for {
		var err error
		if base, err = containerURL(ctx, name, 8001); err == nil {
			taskID, err = a.submit(ctx, base, form, repeated, src)
			if err == nil {
				break
			}
		}
		var r *Refused
		if errors.As(err, &r) || time.Now().After(deadline) {
			return nil, err
		}
		forgetContainer(name)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
		b, _ := json.Marshal(map[string]any{"task_id_list": []string{taskID}})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/query_result", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("music: %w", err)
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		var q struct {
			Data []struct {
				Status int             `json:"status"`
				Result json.RawMessage `json:"result"`
				Error  any             `json:"error"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &q) != nil || len(q.Data) == 0 {
			continue
		}
		item := q.Data[0]
		switch item.Status {
		case 2:
			return nil, fmt.Errorf("music task failed: %v %s", item.Error, tail(item.Result))
		case 1:
			var first struct {
				File     string `json:"file"`
				DitModel string `json:"dit_model"`
			}
			var list []json.RawMessage
			res := item.Result
			var s string
			if json.Unmarshal(res, &s) == nil {
				res = json.RawMessage(s)
			}
			if json.Unmarshal(res, &list) == nil && len(list) > 0 {
				res = list[0]
			}
			if err := json.Unmarshal(res, &first); err != nil || first.File == "" {
				return nil, fmt.Errorf("music task finished without a file: %s", tail(res))
			}
			if first.DitModel != "" && first.DitModel != form["model"] {
				return nil, fmt.Errorf("music ran %s instead of %s", first.DitModel, form["model"])
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+first.File, nil)
			resp, err := a.http.Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				return nil, fmt.Errorf("music file: %s", resp.Status)
			}
			return io.ReadAll(io.LimitReader(resp.Body, 50<<20))
		}
	}
}

func (a *studioMusic) submit(ctx context.Context, base string, form map[string]string, repeated map[string][]string, src []byte) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range form {
		_ = w.WriteField(k, v)
	}
	for k, vs := range repeated {
		for _, v := range vs {
			_ = w.WriteField(k, v)
		}
	}
	if src != nil {
		fw, _ := w.CreateFormFile("src_audio", "source.wav")
		_, _ = fw.Write(src)
	}
	_ = w.Close()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/release_task", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := a.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out struct {
		Code int `json:"code"`
		Data struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
		Error any `json:"error"`
	}
	_ = json.Unmarshal(data, &out)
	switch {
	case resp.StatusCode == 429:
		return "", errors.New("music engine busy")
	case resp.StatusCode == 422 || resp.StatusCode == 400:
		return "", &Refused{Code: "INVALID_INPUT", Message: fmt.Sprint(out.Error)}
	case resp.StatusCode != 200 || out.Code != 200 || out.Data.TaskID == "":
		return "", fmt.Errorf("music answered %d: %s", resp.StatusCode, tail(data))
	}
	return out.Data.TaskID, nil
}

// songWords reads a track's own lyrics (Whisper in the speech container);
// "" when there are none or it can't.
func (a *studioMusic) songWords(ctx context.Context, wav []byte) string {
	name := a.c.Options["tts"]
	if name == "" || wav == nil {
		return ""
	}
	base, err := containerURL(ctx, name, 8097)
	if err != nil {
		return ""
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("audio", "song.wav")
	_, _ = fw.Write(wav)
	_ = w.Close()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/transcribe_song", &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var out struct {
		Text string `json:"text"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil {
		return ""
	}
	return strings.TrimSpace(out.Text)
}

// wavSeconds is a 16-bit WAV's length from its header and size.
func wavSeconds(wav []byte) float64 {
	if len(wav) < 44 || string(wav[:4]) != "RIFF" {
		return 0
	}
	ch := float64(binary.LittleEndian.Uint16(wav[22:24]))
	rate := float64(binary.LittleEndian.Uint32(wav[24:28]))
	bits := float64(binary.LittleEndian.Uint16(wav[34:36]))
	if ch == 0 || rate == 0 || bits == 0 {
		return 0
	}
	return float64(len(wav)-44) / (rate * ch * bits / 8)
}
