package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.13.0", "0.12.0", true}, {"0.12.0", "0.12.0", false}, {"0.12.1", "0.13.0", false}, {"0.13.0", "0.1.0-dev", true}, {"1.0.0", "0.99.9", true}, {"0.13.0", "0.13.0-dev", true}} {
		if got := newer(c.a, c.b); got != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestUpdateChecksTheHash(t *testing.T) {
	bin := []byte("new program")
	h := sha256.Sum256(bin)
	sums := hex.EncodeToString(h[:]) + "  " + AssetName() + "\n"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v99.0.0", "assets": []any{
				map[string]any{"name": AssetName(), "browser_download_url": srv.URL + "/bin"},
				map[string]any{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/sums"},
			}})
		case "/bin":
			w.Write(bin)
		case "/sums":
			w.Write([]byte(sums))
		}
	}))
	defer srv.Close()
	old := ReleasesAPI
	ReleasesAPI = srv.URL + "/latest"
	defer func() { ReleasesAPI = old }()

	l, err := CheckLatest(context.Background())
	if err != nil || !l.Newer || l.Version != "99.0.0" {
		t.Fatalf("%+v %v", l, err)
	}
	exe := filepath.Join(t.TempDir(), "batiyao-engine")
	os.WriteFile(exe, []byte("old"), 0o755)
	if err := replaceProgram(exe, bin); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new program" {
		t.Error("not replaced")
	}
	// A download that doesn't match is refused.
	sums = "0000000000000000000000000000000000000000000000000000000000000000  " + AssetName() + "\n"
	if _, err := Update(context.Background(), l); err == nil {
		t.Error("accepted a mismatched download")
	}
}

// add/remove (config) and a second run (nudge) stop the running engine
// with a Reload.
func TestWatchReloads(t *testing.T) {
	old := WatchEvery
	WatchEvery = 20 * time.Millisecond
	defer func() { WatchEvery = old }()
	for _, change := range []func(home string){
		func(h string) { os.WriteFile(filepath.Join(h, "config.json"), []byte(`{"server":"x"}`), 0o600) },
		func(h string) { Nudge(h) },
	} {
		home := t.TempDir()
		os.WriteFile(filepath.Join(home, "config.json"), []byte(`{}`), 0o600)
		e := &Engine{home: home}
		ctx, stop := context.WithCancel(context.Background())
		why := make(chan *Reload, 1)
		go e.watch(ctx, stop, why)
		time.Sleep(50 * time.Millisecond)
		change(home)
		select {
		case r := <-why:
			if r.Program {
				t.Error("reported a program change")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no reload")
		}
		if ctx.Err() == nil {
			t.Error("engine not stopped")
		}
		stop()
	}
}
