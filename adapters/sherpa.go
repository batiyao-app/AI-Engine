package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The sherpa adapters run speech and transcription on this machine's CPU
// with sherpa-onnx programs the engine downloaded itself (no server, no
// port): "sherpa-tts" reads text aloud with Supertonic 3, "sherpa-asr"
// transcribes with Whisper, split at pauses by Silero VAD.
//
// Options: "runtime" (the sherpa-onnx folder), "model" (the model folder),
// and for sherpa-asr "vad" (silero_vad.onnx) and "ffmpeg" (its path).

// Voices are Batiyao's voice list (spec/v1/voices.json) as Supertonic's
// speaker numbers: its styles F1-F5 then M1-M5.
var supertonicVoices = map[string]int{
	"female-1": 0, "female-2": 1, "female-3": 2, "female-4": 3, "female-5": 4,
	"male-1": 5, "male-2": 6, "male-3": 7, "male-4": 8, "male-5": 9,
}

// supertonicLangs are the languages Supertonic 3 speaks.
var supertonicLangs = map[string]bool{}

func init() {
	for _, l := range strings.Fields("en ko ja ar bg cs da de el es et fi fr hi hr hu id it lt lv nl pl pt ro ru sk sl sv tr uk vi") {
		supertonicLangs[l] = true
	}
}

type sherpa struct {
	c     Config
	tts   bool
	files *http.Client
}

func newSherpa(c Config, tts bool) (Adapter, error) {
	if c.Options["runtime"] == "" || c.Options["model"] == "" || c.Model == "" {
		return nil, fmt.Errorf("%s adapter needs options.runtime, options.model and model", c.Type)
	}
	if !tts && (c.Options["vad"] == "" || c.Options["ffmpeg"] == "") {
		return nil, fmt.Errorf("sherpa-asr adapter needs options.vad and options.ffmpeg")
	}
	return &sherpa{c: c, tts: tts, files: &http.Client{Timeout: 2 * time.Minute}}, nil
}

func (a *sherpa) Kinds() []string {
	if a.tts {
		return []string{"audio.speech"}
	}
	return []string{"audio.transcribe"}
}

func (a *sherpa) Model() Model {
	return Model{Name: a.c.Model, Version: "1", Hash: "sha256:" + strings.TrimPrefix(a.c.ModelHash, "sha256:")}
}

func (a *sherpa) Run(ctx context.Context, kind string, raw json.RawMessage) (*Output, error) {
	if a.tts {
		return a.speak(ctx, raw)
	}
	return a.transcribe(ctx, raw)
}

// program is a sherpa-onnx program, with the environment that lets it find
// its libraries.
func (a *sherpa) program(ctx context.Context, name string, args ...string) *exec.Cmd {
	rt := a.c.Options["runtime"]
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	cmd := exec.CommandContext(ctx, filepath.Join(rt, "bin", name), args...)
	lib := filepath.Join(rt, "lib")
	cmd.Env = append(os.Environ(),
		"LD_LIBRARY_PATH="+lib, "DYLD_LIBRARY_PATH="+lib,
		"PATH="+filepath.Join(rt, "bin")+string(os.PathListSeparator)+lib+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cmd
}

func (a *sherpa) speak(ctx context.Context, raw json.RawMessage) (*Output, error) {
	var in struct {
		Text     string  `json:"text"`
		Voice    string  `json:"voice"`
		Language string  `json:"language"`
		Speed    float64 `json:"speed"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	sid, ok := supertonicVoices[in.Voice]
	if !ok {
		return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine doesn't have the voice " + in.Voice + "."}
	}
	lang := strings.ToLower(strings.SplitN(in.Language, "-", 2)[0])
	if !supertonicLangs[lang] {
		return nil, &Refused{Code: "UNSUPPORTED", Message: "This engine doesn't speak " + in.Language + "."}
	}
	if in.Speed == 0 {
		in.Speed = 1
	}
	dir, err := os.MkdirTemp("", "batiyao-speech-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "speech.wav")
	m := a.c.Options["model"]
	text := in.Text
	if strings.HasPrefix(text, "-") {
		text = " " + text // never read as an option
	}
	cmd := a.program(ctx, "sherpa-onnx-offline-tts",
		"--supertonic-duration-predictor="+filepath.Join(m, "duration_predictor.int8.onnx"),
		"--supertonic-text-encoder="+filepath.Join(m, "text_encoder.int8.onnx"),
		"--supertonic-vector-estimator="+filepath.Join(m, "vector_estimator.int8.onnx"),
		"--supertonic-vocoder="+filepath.Join(m, "vocoder.int8.onnx"),
		"--supertonic-tts-json="+filepath.Join(m, "tts.json"),
		"--supertonic-unicode-indexer="+filepath.Join(m, "unicode_indexer.bin"),
		"--supertonic-voice-style="+filepath.Join(m, "voice.bin"),
		fmt.Sprintf("--sid=%d", sid), "--lang="+lang, fmt.Sprintf("--speed=%g", in.Speed),
		"--output-filename="+out, text)
	if msg, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("speech: %v: %s", err, tail(msg))
	}
	data, err := os.ReadFile(out)
	if err != nil || len(data) < 100 {
		return nil, fmt.Errorf("speech: no audio came out: %s", err)
	}
	return &Output{Files: []File{{Name: "speech.wav", MimeType: "audio/wav", Data: data}}, Model: a.Model()}, nil
}

func (a *sherpa) transcribe(ctx context.Context, raw json.RawMessage) (*Output, error) {
	var in struct {
		Audio struct {
			URL string `json:"url"`
		} `json:"audio"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "batiyao-transcribe-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "input")
	if err := fetch(ctx, a.files, in.Audio.URL, src); err != nil {
		return nil, err
	}
	wav := filepath.Join(dir, "input.wav")
	conv := exec.CommandContext(ctx, a.c.Options["ffmpeg"], "-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", src, "-ac", "1", "-ar", "16000", "-f", "wav", wav)
	if msg, err := conv.CombinedOutput(); err != nil {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "The recording could not be read: " + tail(msg)}
	}
	m := a.c.Options["model"]
	args := []string{
		"--silero-vad-model=" + a.c.Options["vad"],
		"--whisper-encoder=" + filepath.Join(m, "small-encoder.int8.onnx"),
		"--whisper-decoder=" + filepath.Join(m, "small-decoder.int8.onnx"),
		"--tokens=" + filepath.Join(m, "small-tokens.txt"),
		"--whisper-task=transcribe",
		fmt.Sprintf("--num-threads=%d", max(1, min(4, runtime.NumCPU()))),
	}
	if lang := strings.ToLower(strings.SplitN(in.Language, "-", 2)[0]); lang != "" {
		args = append(args, "--whisper-language="+lang)
	}
	cmd := a.program(ctx, "sherpa-onnx-vad-with-offline-asr", append(args, wav)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("transcribe: %v: %s", err, tail(stderr.Bytes()))
	}
	text := vadTranscript(stdout.String())
	return &Output{Text: text, Model: a.Model()}, nil
}

// vadTranscript joins the "start -- end: text" lines the program prints.
func vadTranscript(out string) string {
	var parts []string
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		i := strings.Index(line, " -- ")
		j := strings.Index(line, ": ")
		if i <= 0 || j < i {
			continue
		}
		if t := strings.TrimSpace(line[j+2:]); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " ")
}

// fetch saves a file Batiyao gave (always https://api.batiyao.com/, checked
// by the spec) to path, at most 50 MB.
func fetch(ctx context.Context, client *http.Client, url, path string) error {
	if !strings.HasPrefix(url, "https://api.batiyao.com/") {
		return &Refused{Code: "INVALID_INPUT", Message: "Files come only from api.batiyao.com."}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch input: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return &Refused{Code: "INVALID_INPUT", Message: fmt.Sprintf("The file could not be fetched (%s).", resp.Status)}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(resp.Body, 50<<20+1))
	if err != nil {
		return err
	}
	if n > 50<<20 {
		return &Refused{Code: "TOO_LARGE", Message: "The file is over 50 MB."}
	}
	return nil
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 300 {
		s = s[len(s)-300:]
	}
	return s
}
