package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The lyricist: when someone asks for a song with vocals but no words, the
// host's text model writes them (family-safe, on subject, in the language's
// own script) and checks them, as Story Studio's lyricist does. Then it
// lets go of the card so the music model can have it.

type lyrics struct {
	Language string `json:"language"`
	Title    string `json:"title"`
	Style    string `json:"style"`
	Lyrics   string `json:"lyrics"`
}

const lyricRules = `You write song lyrics for a family app. Rules: family-safe (no violence, drugs, sex, hate, insults or real people mocked); stay on the subject asked and use any names given; mark sections [Verse 1], [Chorus], [Verse 2], [Bridge], [Outro]; write in the requested language in its own script; "style" is ONE English line naming genre, instruments, mood, tempo and the voice.`

func (a *studioMusic) writeLyrics(ctx context.Context, request, lang string, seconds float64) (*lyrics, error) {
	url, model := a.c.Options["ollama"], a.c.Options["lyric_model"]
	if url == "" || model == "" {
		return nil, &Refused{Code: "INVALID_INPUT", Message: "Give the lyrics; this engine doesn't write them."}
	}
	lines := "12 to 16 lines"
	switch {
	case seconds <= 45:
		lines = "6 to 8 lines"
	case seconds <= 100:
		lines = "10 to 12 lines"
	}
	language := lang
	if language == "unknown" {
		language = "the language of the request"
	}
	schema := map[string]any{"type": "object", "required": []string{"language", "title", "style", "lyrics"},
		"properties": map[string]any{"language": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"},
			"style": map[string]any{"type": "string"}, "lyrics": map[string]any{"type": "string"}}}
	checkSchema := map[string]any{"type": "object", "required": []string{"family_safe", "on_subject", "right_language", "problems"},
		"properties": map[string]any{"family_safe": map[string]any{"type": "boolean"}, "on_subject": map[string]any{"type": "boolean"},
			"right_language": map[string]any{"type": "boolean"}, "problems": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}
	complaints := ""
	defer a.freeCard(model)
	for attempt := 0; attempt < 2; attempt++ {
		user := fmt.Sprintf("Request: %s\nLanguage: %s (ISO code in \"language\")\nLength: %s.%s", request, language, lines, complaints)
		var w lyrics
		if err := a.ollamaJSON(ctx, url, model, lyricRules, user, schema, 0.8, &w); err != nil {
			return nil, err
		}
		if strings.TrimSpace(w.Lyrics) == "" {
			continue
		}
		var chk struct {
			FamilySafe    bool     `json:"family_safe"`
			OnSubject     bool     `json:"on_subject"`
			RightLanguage bool     `json:"right_language"`
			Problems      []string `json:"problems"`
		}
		q := fmt.Sprintf("Request: %s\nLanguage: %s\nLyrics:\n%s\n\nAre these lyrics family-safe, on the subject, and in the right language and script?", request, language, w.Lyrics)
		if err := a.ollamaJSON(ctx, url, model, "You check song lyrics for a family app. Answer strictly.", q, checkSchema, 0, &chk); err != nil {
			return nil, err
		}
		if chk.FamilySafe && chk.OnSubject && chk.RightLanguage {
			if w.Language == "" {
				w.Language = lang
			}
			return &w, nil
		}
		complaints = "\nA previous attempt had these problems; avoid them: " + strings.Join(chk.Problems, "; ")
	}
	return nil, &Refused{Code: "REFUSED_CONTENT", Message: "No suitable lyrics could be written for this request."}
}

func (a *studioMusic) ollamaJSON(ctx context.Context, url, model, system, user string, schema any, temp float64, out any) error {
	b, _ := json.Marshal(map[string]any{"model": model, "stream": false, "think": false, "format": schema,
		"messages": []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": user}},
		"options":  map[string]any{"num_ctx": 8192, "temperature": temp, "num_predict": 1500}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(url, "/")+"/api/chat", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Minute}).Do(req)
	if err != nil {
		return fmt.Errorf("lyricist: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var r struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if resp.StatusCode != 200 || json.Unmarshal(data, &r) != nil {
		return fmt.Errorf("lyricist answered %d: %s", resp.StatusCode, tail(data))
	}
	c := strings.TrimSpace(r.Message.Content)
	c = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(c, "```json"), "```"), "```")
	if i, j := strings.Index(c, "{"), strings.LastIndex(c, "}"); i >= 0 && j > i {
		c = c[i : j+1]
	}
	return json.Unmarshal([]byte(c), out)
}

// freeCard unloads the text model, as the Studio does before music.
func (a *studioMusic) freeCard(model string) {
	b, _ := json.Marshal(map[string]any{"model": model, "keep_alive": 0})
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Post(strings.TrimSuffix(a.c.Options["ollama"], "/")+"/api/generate", "application/json", bytes.NewReader(b))
	if err == nil {
		resp.Body.Close()
	}
	time.Sleep(2 * time.Second)
}

var flashLanguages = map[string]bool{"en": true, "zh": true, "ja": true, "ko": true, "es": true, "fr": true, "de": true, "pt": true, "it": true, "ru": true, "unknown": true}

// flashSong makes a song with ACE Music Flash: start its engine, make the
// song, delete it from Flash's library, and always stop the engine.
func (a *studioMusic) flashSong(ctx context.Context, in musicIn, lang string) (*Output, error) {
	if !flashLanguages[lang] {
		return nil, &Refused{Code: "UNSUPPORTED", Message: "ACE Music Flash doesn't sing " + lang + "; ask for ace-step-1.5-xl."}
	}
	name := a.c.Options["flash"]
	base, err := containerURL(ctx, name, 8002)
	if err != nil {
		return nil, err
	}
	release, err := a.lease.take(ctx, "engine-music", 20*time.Minute)
	if err != nil {
		return nil, err
	}
	defer release()
	call := func(method, path string, body any, out any) error {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(ctx, method, base+path, r)
		req.Header.Set("Content-Type", "application/json")
		resp, err := a.http.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 50<<20))
		if resp.StatusCode >= 300 {
			return fmt.Errorf("flash %s %s: %d %s", method, path, resp.StatusCode, tail(data))
		}
		if p, ok := out.(*[]byte); ok {
			*p = data
			return nil
		}
		if out != nil {
			return json.Unmarshal(data, out)
		}
		return nil
	}
	if err := call(http.MethodPost, "/start", nil, nil); err != nil {
		return nil, err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		req, _ := http.NewRequestWithContext(c, http.MethodPost, base+"/stop", nil)
		if resp, err := a.http.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	caption := in.Prompt
	words := in.Lyrics
	if in.Instrumental {
		caption, words = strings.TrimSpace(caption+", instrumental, no vocals"), ""
	}
	body := map[string]any{"caption": caption, "lyrics": words, "max_duration": 360, "duration": int(in.DurationS)}
	if in.Seed != nil {
		body["seed"] = *in.Seed
	}
	if in.Bpm > 0 {
		body["bpm"] = in.Bpm
	}
	if in.Key != "" {
		body["keyscale"] = in.Key
	}
	if ts, err := strconv.Atoi(in.TimeSignature); err == nil {
		body["timesignature"] = ts
	}
	var sess struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := call(http.MethodPost, "/api/sessions", body, &sess); err != nil {
		return nil, err
	}
	defer func() {
		_ = call(http.MethodPost, "/api/library", map[string]any{"action": "delete_song", "id": sess.ID}, nil)
	}()
	for sess.Status != "complete" {
		if sess.Status == "failed" || sess.Status == "stopped" {
			return nil, fmt.Errorf("flash session %s %s", sess.ID, sess.Status)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
		if err := call(http.MethodGet, "/api/sessions/"+sess.ID, nil, &sess); err != nil {
			return nil, err
		}
	}
	var mp3 []byte
	if err := call(http.MethodGet, "/api/sessions/"+sess.ID+"/mp3", nil, &mp3); err != nil {
		return nil, err
	}
	return &Output{Files: []File{{Name: "song.mp3", MimeType: "audio/mpeg", Data: mp3}}, Model: a.Model()}, nil
}
