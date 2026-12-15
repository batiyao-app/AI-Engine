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
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// studioSpeech serves speech with Story Studio's voice models, the way the
// Studio does: Qwen3-TTS for most languages, VoxCPM2 for Burmese and native
// Hindi, Higgs TTS for a person's own voice, Vagdhenu for Sanskrit chant.
// It calls their containers by name (no ports), takes a WIS GPU lease
// around every job (as the Studio's gpuqueue does), and never changes what
// the containers hold beyond what one render does.
//
// Options: "tts", "tts_my", "higgs", "vagdhenu" (container names, any may be
// empty), "wis" (WIS URL for the lease), "ffmpeg" (its path).
// Keys from the env file: WIS_KEY, VAGDHENU_KEY.
type studioSpeech struct {
	c     Config
	lease *gpuLease
	http  *http.Client
}

func newStudioSpeech(c Config) (Adapter, error) {
	if c.Options["ffmpeg"] == "" || (c.Options["tts"] == "" && c.Options["tts_my"] == "") {
		return nil, fmt.Errorf("studio-speech adapter needs options.ffmpeg and options.tts or options.tts_my")
	}
	return &studioSpeech{c: c, lease: newGPULease(c.Options["wis"], "WIS_KEY"), http: &http.Client{Timeout: 6 * time.Minute}}, nil
}

func (a *studioSpeech) Kinds() []string { return []string{"audio.speech", "audio.voice"} }

func (a *studioSpeech) Model() Model { return namedModel("studio-voices") }

func namedModel(name string) Model {
	return Model{Name: name, Version: "studio", Hash: "sha256:" + hexSHA([]byte("studio:"+name))}
}

// Qwen3-TTS's language names, by BCP 47 primary tag.
var qwenLanguages = map[string]string{"en": "English", "zh": "Chinese", "ja": "Japanese", "ko": "Korean", "de": "German",
	"fr": "French", "ru": "Russian", "pt": "Portuguese", "es": "Spanish", "it": "Italian"}

// Batiyao's voice list as each model's speakers.
var (
	qwenVoices    = map[string]string{"female-1": "Serena", "female-2": "Vivian", "female-3": "Ono_Anna", "female-4": "Sohee", "male-1": "Ryan", "male-2": "Aiden", "male-3": "Eric", "male-4": "Dylan", "male-5": "Uncle_Fu"}
	hindiVoices   = map[string]string{"female-1": "Meera", "female-2": "Anaya", "male-1": "Arjun", "male-2": "Vikram"}
	burmeseVoices = map[string]string{"female-1": "Thiri", "female-2": "Nandar", "male-1": "Kyaw", "male-2": "U_Ba"}
)

func (a *studioSpeech) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	var in struct {
		Text        string
		Voice       string
		Language    string
		Speed       float64
		VoiceSample *wisFileIn
	}
	if err := decodeInputs(raw, &in); err != nil {
		return nil, err
	}
	lang := strings.ToLower(strings.SplitN(in.Language, "-", 2)[0])
	instruct := ""
	switch {
	case in.Speed > 0 && in.Speed < 0.9:
		instruct = "Speak slowly and clearly."
	case in.Speed > 1.1:
		instruct = "Speak at a brisk pace."
	}

	release, err := a.lease.take(ctx, "engine-speech", 5*time.Minute)
	if err != nil {
		return nil, err
	}
	defer release()

	var wav []byte
	var model string
	if kind == "audio.voice" {
		ref, err := a.reference(ctx, in.VoiceSample)
		if err != nil {
			return nil, err
		}
		wav, model, err = a.clone(ctx, in.Text, lang, instruct, ref)
		if err != nil {
			return nil, err
		}
	} else {
		wav, model, err = a.speak(ctx, in.Text, in.Voice, lang, instruct)
		if err != nil {
			return nil, err
		}
	}
	mp3, err := a.toMP3(ctx, wav)
	if err != nil {
		return nil, err
	}
	return &Output{Files: []File{{Name: "speech.mp3", MimeType: "audio/mpeg", Data: mp3}}, Model: namedModel(model)}, nil
}

func (a *studioSpeech) speak(ctx context.Context, text, voice, lang, instruct string) ([]byte, string, error) {
	switch {
	case lang == "sa":
		return a.chant(ctx, text)
	case lang == "my":
		sp, ok := burmeseVoices[voice]
		if !ok || a.c.Options["tts_my"] == "" {
			return nil, "", &Refused{Code: "UNSUPPORTED", Message: "Burmese is spoken by female-1, female-2, male-1 and male-2."}
		}
		return a.speakJSON(ctx, a.c.Options["tts_my"], 8098, map[string]any{"text": text, "speaker": sp, "language": "Burmese", "instruct": nz(instruct)}, "voxcpm2")
	case lang == "hi":
		if sp, ok := hindiVoices[voice]; ok && a.c.Options["tts_my"] != "" {
			return a.speakJSON(ctx, a.c.Options["tts_my"], 8098, map[string]any{"text": text, "speaker": sp, "language": "Hindi", "instruct": nz(instruct)}, "voxcpm2")
		}
		sp, ok := qwenVoices[voice]
		if !ok || a.c.Options["tts"] == "" {
			return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine has no voice " + voice + " in Hindi."}
		}
		return a.speakJSON(ctx, a.c.Options["tts"], 8097, map[string]any{"text": text, "speaker": sp, "language": "Auto", "instruct": nz(instruct)}, "qwen3-tts")
	}
	ql, ok := qwenLanguages[lang]
	if !ok {
		return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine doesn't speak " + lang + "."}
	}
	sp, ok := qwenVoices[voice]
	if !ok || a.c.Options["tts"] == "" {
		return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine has no voice " + voice + "."}
	}
	return a.speakJSON(ctx, a.c.Options["tts"], 8097, map[string]any{"text": text, "speaker": sp, "language": ql, "instruct": nz(instruct)}, "qwen3-tts")
}

func nz(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (a *studioSpeech) speakJSON(ctx context.Context, container string, port int, body map[string]any, model string) ([]byte, string, error) {
	base, err := containerURL(ctx, container, port)
	if err != nil {
		return nil, "", err
	}
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/speak", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	wav, err := a.audioCall(req, container)
	return wav, model, err
}

// clone speaks in the person's own voice: Higgs (then Qwen3-TTS if Higgs
// fails), or VoxCPM2 for Hindi and Burmese, as the Studio routes it.
func (a *studioSpeech) clone(ctx context.Context, text, lang, instruct string, ref []byte) ([]byte, string, error) {
	fields := map[string]string{"text": text, "seed": strconv.Itoa(int(time.Now().UnixNano() % 2147483647))}
	if instruct != "" {
		fields["instruct"] = instruct
	}
	switch lang {
	case "sa":
		return nil, "", &Refused{Code: "UNSUPPORTED", Message: "Sanskrit chant has one voice and can't be spoken in yours."}
	case "my", "hi":
		if a.c.Options["tts_my"] == "" {
			return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine can't speak Hindi or Burmese in your voice."}
		}
		fields["language"] = map[string]string{"my": "Burmese", "hi": "Hindi"}[lang]
		return a.multipart(ctx, a.c.Options["tts_my"], 8098, "/clone", fields, ref, "voxcpm2")
	}
	if h := a.c.Options["higgs"]; h != "" {
		f := map[string]string{"takes": "2", "temperature": "0.5"}
		for k, v := range fields {
			f[k] = v
		}
		wav, model, err := a.multipart(ctx, h, 8099, "/clone", f, ref, "higgs-audio-v3")
		var r *Refused
		if err == nil || errors.As(err, &r) || errors.Is(err, errBusy) {
			return wav, model, err
		}
	}
	if a.c.Options["tts"] == "" {
		return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine can't speak in your voice."}
	}
	if ql, ok := qwenLanguages[lang]; ok {
		fields["language"] = ql
	} else {
		fields["language"] = "Auto"
	}
	fields["mode"], fields["temperature"] = "style", "0.5"
	delete(fields, "instruct")
	return a.multipart(ctx, a.c.Options["tts"], 8097, "/clone", fields, ref, "qwen3-tts")
}

var errBusy = errors.New("the card is busy")

func (a *studioSpeech) multipart(ctx context.Context, container string, port int, path string, fields map[string]string, ref []byte, model string) ([]byte, string, error) {
	for attempt := 0; ; attempt++ {
		base, err := containerURL(ctx, container, port)
		if err != nil {
			return nil, "", err
		}
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = w.WriteField(k, v)
		}
		fw, _ := w.CreateFormFile("reference_audio", "reference.wav")
		_, _ = fw.Write(ref)
		_ = w.Close()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+path, &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		wav, err := a.audioCall(req, container)
		// Higgs exits when idle and Docker brings it back: once, after 4 s.
		var ne interface{ Timeout() bool }
		if err != nil && attempt == 0 && (errors.As(err, &ne) || strings.Contains(err.Error(), "connection refused")) {
			forgetContainer(container)
			time.Sleep(4 * time.Second)
			continue
		}
		return wav, model, err
	}
}

// audioCall sends a render and reads the WAV it answers.
func (a *studioSpeech) audioCall(req *http.Request, container string) ([]byte, error) {
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", container, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
	if resp.StatusCode == 200 {
		return data, nil
	}
	var e struct {
		Detail any `json:"detail"`
	}
	_ = json.Unmarshal(data, &e)
	msg := fmt.Sprint(e.Detail)
	switch resp.StatusCode {
	case 413, 415, 422:
		return nil, &Refused{Code: "INVALID_INPUT", Message: msg}
	case 503:
		return nil, fmt.Errorf("%s: %w (%s)", container, errBusy, msg)
	}
	return nil, fmt.Errorf("%s answered %d: %s", container, resp.StatusCode, msg)
}

// reference is the person's live sample as the models want it: mono 24 kHz
// WAV, at most 30 s.
func (a *studioSpeech) reference(ctx context.Context, f *wisFileIn) ([]byte, error) {
	if f == nil {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "A voice sample is needed."}
	}
	data, err := fetchBytes(ctx, f.URL)
	if err != nil {
		return nil, err
	}
	return a.ffmpeg(ctx, data, "-ac", "1", "-ar", "24000", "-t", "30", "-f", "wav")
}

// toMP3 is the Studio's delivery: loudness-normalised, 44.1 kHz MP3.
func (a *studioSpeech) toMP3(ctx context.Context, wav []byte) ([]byte, error) {
	return a.ffmpeg(ctx, wav, "-af", "loudnorm=I=-18:TP=-1.5:LRA=11", "-ar", "44100", "-c:a", "libmp3lame", "-q:a", "2", "-f", "mp3")
}

func (a *studioSpeech) ffmpeg(ctx context.Context, in []byte, args ...string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "batiyao-audio-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "in")
	if err := os.WriteFile(src, in, 0o600); err != nil {
		return nil, err
	}
	dst := filepath.Join(dir, "out")
	full := append([]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", src}, args...)
	cmd := exec.CommandContext(ctx, a.c.Options["ffmpeg"], append(full, dst)...)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "The audio could not be read: " + tail(msg)}
	}
	return os.ReadFile(dst)
}

var verseNumber = regexp.MustCompile(`॥\s*[०-९0-9]+\s*॥`)

// chant sings Sanskrit with Vagdhenu, one śloka at a time (a leading
// "... उवाच" line as prose), joined with 0.8 s between, then unloads it.
func (a *studioSpeech) chant(ctx context.Context, text string) ([]byte, string, error) {
	name := a.c.Options["vagdhenu"]
	if name == "" {
		return nil, "", &Refused{Code: "UNSUPPORTED", Message: "This engine doesn't chant Sanskrit."}
	}
	base, err := containerURL(ctx, name, 8095)
	if err != nil {
		return nil, "", err
	}
	key := os.Getenv("VAGDHENU_KEY")
	text = verseNumber.ReplaceAllString(text, "॥")
	var pieces []struct{ text, meter string }
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > 0 && strings.HasSuffix(strings.TrimSpace(lines[0]), "उवाच") {
		pieces = append(pieces, struct{ text, meter string }{strings.TrimSpace(lines[0]), "gadya"})
		lines = lines[1:]
	}
	for _, s := range strings.SplitAfter(strings.Join(lines, "\n"), "॥") {
		if s = strings.TrimSpace(s); strings.Trim(s, "॥ \n") != "" {
			pieces = append(pieces, struct{ text, meter string }{s, "auto"})
		}
	}
	defer func() {
		req, _ := http.NewRequest(http.MethodPost, base+"/unload", nil)
		req.Header.Set("X-API-Key", key)
		if resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	dir, err := os.MkdirTemp("", "batiyao-chant-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	var inputs []string
	for i, p := range pieces {
		b, _ := json.Marshal(map[string]any{"text": p.text, "meter": p.meter, "seed": 60 + i, "format": "wav", "encoding": "base64"})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/tts", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", key)
		resp, err := a.http.Do(req)
		if err != nil {
			return nil, "", fmt.Errorf("vagdhenu: %w", err)
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
		resp.Body.Close()
		var out struct {
			Audio  string `json:"audio_base64"`
			Detail any    `json:"detail"`
		}
		_ = json.Unmarshal(data, &out)
		if resp.StatusCode != 200 || out.Audio == "" {
			return nil, "", fmt.Errorf("vagdhenu answered %d: %v", resp.StatusCode, out.Detail)
		}
		wav, err := base64.StdEncoding.DecodeString(out.Audio)
		if err != nil {
			return nil, "", err
		}
		p := filepath.Join(dir, fmt.Sprintf("%03d.wav", i))
		if err := os.WriteFile(p, wav, 0o600); err != nil {
			return nil, "", err
		}
		inputs = append(inputs, p)
	}
	if len(inputs) == 0 {
		return nil, "", &Refused{Code: "INVALID_INPUT", Message: "There is no śloka to chant."}
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error"}
	var filter strings.Builder
	for i, p := range inputs {
		args = append(args, "-i", p)
		fmt.Fprintf(&filter, "[%d:a]apad=pad_dur=0.8[a%d];", i, i)
	}
	for i := range inputs {
		fmt.Fprintf(&filter, "[a%d]", i)
	}
	fmt.Fprintf(&filter, "concat=n=%d:v=0:a=1[out]", len(inputs))
	out := filepath.Join(dir, "chant.wav")
	args = append(args, "-filter_complex", filter.String(), "-map", "[out]", out)
	if msg, err := exec.CommandContext(ctx, a.c.Options["ffmpeg"], args...).CombinedOutput(); err != nil {
		return nil, "", fmt.Errorf("joining the chant: %s", tail(msg))
	}
	wav, err := os.ReadFile(out)
	return wav, "vagdhenu", err
}

func hexSHA(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
