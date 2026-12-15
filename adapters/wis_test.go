package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestWISGenerateDownloadsAndPurges(t *testing.T) {
	var mu sync.Mutex
	var sent map[string]any
	var purged, polls int
	png := []byte("\x89PNG\r\n\x1a\nfake")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/images":
			b, _ := io.ReadAll(r.Body)
			json.Unmarshal(b, &sent)
			w.WriteHeader(202)
			io.WriteString(w, `{"id":"img_1","status":"queued"}`)
		case r.Method == "GET" && r.URL.Path == "/v1/images/img_1":
			polls++
			io.WriteString(w, `{"id":"img_1","status":"succeeded","artifacts":[{"url":"/v1/images/img_1/artifacts/a1","content_type":"image/png"}]}`)
		case r.URL.Path == "/v1/images/img_1/artifacts/a1":
			w.Write(png)
		case r.Method == "DELETE" && r.URL.Path == "/v1/images/img_1" && r.URL.Query().Get("purge") == "true":
			purged++
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	t.Setenv("WIS_KEY", "k")
	a, err := New(Config{Type: "wis", URL: srv.URL, APIKeyEnv: "WIS_KEY", Model: "minimax-h3-image", Kinds: []string{"image.generate"}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.Run(context.Background(), "image.generate", json.RawMessage(`{"prompt":"a kite","aspect_ratio":"9:16","count":2,"seed":7,"model":"minimax-h3-image"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Files) != 1 || string(out.Files[0].Data) != string(png) || out.Files[0].MimeType != "image/png" {
		t.Fatalf("files: %+v", out.Files)
	}
	if sent["model"] != "minimax-h3-image" || sent["width"] != float64(768) || sent["height"] != float64(1344) || sent["n"] != float64(2) || sent["seed"] != float64(7) {
		t.Fatalf("sent %v", sent)
	}
	if purged != 1 {
		t.Fatalf("purged %d times", purged)
	}
}

func TestWISBadRequestIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"code":"invalid_request","message":"prompt is empty"}}`)
	}))
	defer srv.Close()
	t.Setenv("WIS_KEY", "k")
	a, _ := New(Config{Type: "wis", URL: srv.URL, APIKeyEnv: "WIS_KEY", Model: "m", Kinds: []string{"image.generate"}})
	_, err := a.Run(context.Background(), "image.generate", json.RawMessage(`{"prompt":"x","aspect_ratio":"1:1"}`))
	var r *Refused
	if !errors.As(err, &r) || r.Code != "INVALID_INPUT" || !strings.Contains(r.Message, "empty") {
		t.Fatalf("got %v", err)
	}
}

func TestWISNeedsItsKey(t *testing.T) {
	t.Setenv("WIS_KEY", "")
	if _, err := New(Config{Type: "wis", URL: "http://x", APIKeyEnv: "WIS_KEY", Model: "m", Kinds: []string{"image.generate"}}); err == nil {
		t.Fatal("built without a key")
	}
}

func TestDecodeInputsAndFit(t *testing.T) {
	var in struct {
		AspectRatio string
		DurationS   int
	}
	if err := decodeInputs(json.RawMessage(`{"aspect_ratio":"16:9","duration_s":10}`), &in); err != nil || in.AspectRatio != "16:9" || in.DurationS != 10 {
		t.Fatalf("%+v %v", in, err)
	}
	if w, h := fitPixels(4000, 3000, 1<<21); w*h > 1<<21 || w%32 != 0 || h%32 != 0 {
		t.Fatalf("%d x %d", w, h)
	}
}

func TestWISSpeakOneSpeakerModelRefusesTwo(t *testing.T) {
	t.Setenv("WIS_KEY", "k")
	a, _ := New(Config{Type: "wis", URL: "http://127.0.0.1:1", APIKeyEnv: "WIS_KEY", Model: "wan2.2-s2v", Kinds: []string{"video.speak"},
		Options: map[string]string{"capabilities": "speech_to_video,image_to_video"}})
	if a.(*wis).has("two_speakers") {
		t.Fatal("s2v claims two speakers")
	}
	b, _ := New(Config{Type: "wis", URL: "http://x", APIKeyEnv: "WIS_KEY", Model: "infinitetalk", Kinds: []string{"video.speak"},
		Options: map[string]string{"capabilities": "speech_to_video,two_speakers"}})
	if !b.(*wis).has("two_speakers") {
		t.Fatal("infinitetalk lost two speakers")
	}
	if s := videoSize("", []byte("not a picture")); s != wisVideoSizes["9:16"] {
		t.Fatalf("default size %v", s)
	}
}
