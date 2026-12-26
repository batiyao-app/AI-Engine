package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Every module built in, at its version, has its licence there.
func TestLicences(t *testing.T) {
	b, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range regexp.MustCompile(`(?m)^\s*(?:require )?([a-z]+\.[a-z./A-Z0-9-]+ v\S+)`).FindAllStringSubmatch(string(b), -1) {
		n++
		if !strings.Contains(thirdParty, "\n"+m[1]+"\n") {
			t.Errorf("no licence for %s", m[1])
		}
	}
	if n < 6 || !strings.Contains(thirdParty, "QuickJS") {
		t.Error("modules found: ", n)
	}
}
