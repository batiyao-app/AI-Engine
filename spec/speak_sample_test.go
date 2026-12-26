package spec

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"
)

// A self-test never asks a talking video to be longer than the sound it
// sends: duration_s is "at most the audio's length" (Tool Spec 1.2).
func TestSpeakSampleFitsItsAudio(t *testing.T) {
	s, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	schema := json.RawMessage(`{"type":"object","properties":{"image":{},"audio":{},"prompt":{},"duration_s":{}}}`)
	cases, err := s.Cases("video.speak", "en", schema)
	if err != nil || len(cases) == 0 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	for _, c := range cases {
		var in struct {
			Duration float64 `json:"duration_s"`
			Audio    struct {
				Data string `json:"data"`
				Mime string `json:"mime_type"`
			} `json:"audio"`
		}
		if err := json.Unmarshal(c.Arguments, &in); err != nil {
			t.Fatal(err)
		}
		wav, err := base64.StdEncoding.DecodeString(in.Audio.Data)
		if err != nil || in.Audio.Mime != "audio/wav" || len(wav) < 44 {
			t.Fatalf("%s: audio %q, %d bytes, %v", c.Name, in.Audio.Mime, len(wav), err)
		}
		long := float64(len(wav)-44) / float64(binary.LittleEndian.Uint32(wav[28:32]))
		if in.Duration > long {
			t.Errorf("%s: duration_s %g with %.1f s of audio", c.Name, in.Duration, long)
		}
	}
}
