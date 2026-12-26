package plugin

import (
	"context"
	"testing"
)

// Where a system lets no program make code, the sandbox interprets: slower,
// and the same.
func TestSlow(t *testing.T) {
	v, err := newVM(context.Background(), vmOptions{Memory: 256 << 20, Slow: true})
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	r, err := v.eval(`[1, 2, 3].map((x) => x * 2).join() + new URL('https://a.b/c?d=1').searchParams.get('d')`, "x.js")
	if err != nil {
		t.Fatal(err)
	}
	if s, err := v.text(r); err != nil || s != "2,4,61" {
		t.Error(s, err)
	}
}
