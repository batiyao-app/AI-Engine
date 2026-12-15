package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestStudioSpeechRefusesWhatItCannot(t *testing.T) {
	a, err := New(Config{Type: "studio-speech", Model: "studio-voices", Options: map[string]string{"tts": "story-studio-tts", "ffmpeg": "/usr/bin/ffmpeg"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{
		`{"text":"hi","voice":"female-5","language":"en"}`, // Qwen has four female voices
		`{"text":"hi","voice":"female-1","language":"ta"}`, // not a language these models speak
		`{"text":"नमः","voice":"male-1","language":"sa"}`,  // no Vagdhenu here
		`{"text":"hi","voice":"female-1","language":"my"}`, // no VoxCPM2 here
	} {
		_, err := a.Run(context.Background(), "audio.speech", json.RawMessage(in))
		var r *Refused
		if !errors.As(err, &r) || r.Code != "UNSUPPORTED" {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestVoiceMaps(t *testing.T) {
	if qwenVoices["male-1"] != "Ryan" || hindiVoices["female-1"] != "Meera" || burmeseVoices["male-2"] != "U_Ba" {
		t.Fatal("voice maps changed")
	}
	if verseNumber.ReplaceAllString("धर्मक्षेत्रे ॥ १ ॥", "॥") != "धर्मक्षेत्रे ॥" {
		t.Fatal("verse numbers not stripped")
	}
}
