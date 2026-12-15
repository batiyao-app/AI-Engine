package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestVADTranscript(t *testing.T) {
	out := "some log line\n0.000 -- 2.345: Hello there.\n2.900 -- 5.100: How are you?\n3.0 -- 3.1: \n"
	if got := vadTranscript(out); got != "Hello there. How are you?" {
		t.Fatalf("got %q", got)
	}
}

func TestSpeechRefusesWhatItCannot(t *testing.T) {
	a, err := New(Config{Type: "sherpa-tts", Model: "supertonic-3-int8", Options: map[string]string{"runtime": "/nope", "model": "/nope"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{
		`{"text":"hi","voice":"robot-9","language":"en"}`,
		`{"text":"hi","voice":"female-1","language":"ta"}`,
	} {
		_, err := a.Run(context.Background(), "audio.speech", json.RawMessage(in))
		var r *Refused
		if !errors.As(err, &r) || r.Code != "UNSUPPORTED" {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestFetchOnlyFromBatiyao(t *testing.T) {
	var r *Refused
	if err := fetch(context.Background(), nil, "https://evil.example/x", "/tmp/x"); !errors.As(err, &r) {
		t.Fatalf("fetched from elsewhere: %v", err)
	}
}
