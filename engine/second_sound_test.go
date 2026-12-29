package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/spec"
)

// A tool that lists a second sound for the band and answers the same file
// whatever it gets is told so; one that makes something else, or that
// repeats itself without a second sound, isn't.
func TestUnmoved(t *testing.T) {
	file := func(s string) []spec.ResultFile { return []spec.ResultFile{{MimeType: "audio/mpeg", Data: []byte(s)}} }
	plain, second := json.RawMessage(`{"prompt":"soft"}`), json.RawMessage(`{"prompt":"soft","reference":{"url":"x"},"reference_use":"melody"}`)
	var made []string
	for i, c := range []struct {
		args json.RawMessage
		file string
		says bool
	}{
		{plain, "a", false},
		{plain, "a", false},  // the same request twice may give the same
		{second, "b", false}, // it did something with it
		{second, "a", true},  // as without one
		{second, "b", true},  // as with another one
		{plain, "b", false},
	} {
		if w := unmoved(c.args, file(c.file), &made); (w != "") != c.says {
			t.Errorf("answer %d: %q", i, w)
		}
	}
	if w := unmoved(second, nil, &made); w != "" {
		t.Errorf("no files: %q", w)
	}
}

func TestSeconds(t *testing.T) {
	for s, want := range map[float64]string{0.2: "0.2", 0.04: "0", 4: "4", 4.26: "4.3", 9.96: "10", 61.4: "61"} {
		if got := seconds(s); got != want {
			t.Errorf("%v: %s, want %s", s, got, want)
		}
	}
	if w := timeWarning([]float64{0.5}, []float64{40}); !strings.Contains(w, "says 0.5 s for a request that took 40 s") {
		t.Error(w)
	}
}
