package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanCheck(t *testing.T) {
	samples := filepath.Join("..", "..", "spec", "v1", "samples", "plans")
	check := func(args ...string) (string, error) {
		var out strings.Builder
		err := planCommand(args, strings.NewReader(`{"title": 7}`), &out)
		return out.String(), err
	}
	got, err := check("check", filepath.Join(samples, "valid", "photo-says-it.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The plan is fine", "1. script: text.generate\n   its maker sees: topic\n   later steps are chosen and priced for at most 400 characters of it\n   (say the length", "before the steps after it are made", "3. talking: video.speak\n   its maker sees: photo, voice\n", "Results: talking"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q isn't in:\n%s", want, got)
		}
	}
	if got, err = check("check", filepath.Join(samples, "invalid", "two-at-once.json")); !errors.Is(err, errPlan) || !strings.HasPrefix(got, "3 to fix:\n- Slot photo") || !strings.Contains(got, "\n- Step script: A later step") {
		t.Errorf("%v:\n%s", err, got)
	}
	if got, err = check("check", "-"); !errors.Is(err, errPlan) || !strings.Contains(got, `"steps" is missing`) {
		t.Errorf("standard input: %v:\n%s", err, got)
	}
	big := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(big, make([]byte, maxPlan+1), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"check"}, {"send", "x"}, {"check", "a", "b"}, {"check", filepath.Join(samples, "none.json")}, {"check", big}} {
		if got, err := check(args...); err == nil || errors.Is(err, errPlan) || got != "" {
			t.Errorf("%v: %v, %q", args, err, got)
		}
	}
}
