package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
)

// fakeReleases is Batiyao's list of signed releases and GitHub's files for
// them, with one new program signed for v99.0.0.
func fakeReleases(t *testing.T, list []map[string]any) (*httptest.Server, []byte) {
	t.Helper()
	signer, _ := protocol.NewReleaseSigner(make([]byte, 32))
	oldKey := protocol.ReleaseKey
	protocol.ReleaseKey = signer.PublicKey()
	t.Cleanup(func() { protocol.ReleaseKey = oldKey })
	bin := []byte("new program")
	h := sha256.Sum256(bin)
	sums := hex.EncodeToString(h[:]) + "  " + AssetName() + "\n"
	sr, _ := signer.Sign("v99.0.0", []byte(sums))
	sig, _ := json.Marshal(sr)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/engine/releases":
			json.NewEncoder(w).Encode(map[string]any{"releases": list})
		case "/download/v99.0.0/SHA256SUMS":
			w.Write([]byte(sums))
		case "/download/v99.0.0/SHA256SUMS.sig":
			w.Write(sig)
		case "/download/v99.0.0/" + AssetName():
			w.Write(bin)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := ReleaseDownload
	ReleaseDownload = srv.URL + "/download/"
	t.Cleanup(func() { ReleaseDownload = old })
	return srv, bin
}

// rel is one entry of Batiyao's list, each program with the hash of
// fakeReleases' "new program".
func rel(tag string, assets ...string) map[string]any {
	h := sha256.Sum256([]byte("new program"))
	files := map[string]string{}
	for _, a := range assets {
		files[a] = hex.EncodeToString(h[:])
	}
	return map[string]any{"tag": tag, "files": files}
}

// The newest release with this machine's program; never a pre-release.
func TestCheckSigned(t *testing.T) {
	srv, _ := fakeReleases(t, []map[string]any{
		rel("v0.29.5", AssetName()), rel("v0.30.0", AssetName()),
		rel("v0.31.0-rc1", AssetName()), rel("v0.32.0", "batiyao-engine-plan9-386"),
	})
	l, err := CheckSigned(context.Background(), srv.URL+"/")
	if err != nil || l.Version != "0.30.0" || !l.Newer {
		t.Fatalf("%+v %v", l, err)
	}
	if want := srv.URL + "/download/v0.30.0/" + AssetName(); l.asset != want || !strings.HasSuffix(l.sig, "/v0.30.0/SHA256SUMS.sig") {
		t.Errorf("files at %s and %s", l.asset, l.sig)
	}
	if _, err := CheckSigned(context.Background(), srv.URL+"/nothing-here"); err == nil {
		t.Error("an unreachable list was taken")
	}
}

// AutoUpdate installs what Batiyao signed, keeps the old program beside it,
// and does nothing when the owner pinned the engine or it is a
// development build.
func TestAutoUpdate(t *testing.T) {
	srv, bin := fakeReleases(t, []map[string]any{rel("v99.0.0", AssetName())})
	oldV, oldP, oldE, oldF := Version, programPath, UpdateEvery, UpdateFirst
	t.Cleanup(func() { Version, programPath, UpdateEvery, UpdateFirst = oldV, oldP, oldE, oldF })
	UpdateEvery, UpdateFirst = 12*time.Millisecond, time.Millisecond
	exe := filepath.Join(t.TempDir(), "batiyao-engine")
	programPath = func() (string, error) { return exe, nil }

	var mu sync.Mutex
	var logs []string
	logf := func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }
	said := func(s string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range logs {
			if strings.Contains(l, s) {
				return true
			}
		}
		return false
	}
	runFor := func(on bool, d time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		AutoUpdate(ctx, func() (string, bool) { return srv.URL, on }, logf)
	}

	Version = "0.20.1"
	os.WriteFile(exe, []byte("old program"), 0o755)
	runFor(false, 150*time.Millisecond)
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("updated although the owner turned it off")
	}

	runFor(true, 10*time.Second)
	if b, _ := os.ReadFile(exe); string(b) != string(bin) {
		t.Fatalf("not updated: %q; log %q", b, logs)
	}
	if !said("installed engine 99.0.0") {
		t.Errorf("the update wasn't logged: %q", logs)
	}
	if runtime.GOOS != "windows" {
		if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old program" {
			t.Errorf("the old program wasn't kept: %q", b)
		}
	}

	Version = "99.0.0" // up to date: looks, installs nothing
	os.WriteFile(exe, []byte("current"), 0o755)
	runFor(true, 150*time.Millisecond)
	if b, _ := os.ReadFile(exe); string(b) != "current" {
		t.Error("reinstalled the same version")
	}

	Version = "0.21.0-dev"
	runFor(true, 150*time.Millisecond)
	if !said("development build") {
		t.Errorf("a development build looked for updates: %q", logs)
	}
	Version = "0.21.0"
	exe = "/Applications/Batiyao.app/Contents/Resources/batiyao-engine-darwin-arm64"
	if why := NoAutoUpdate(); !strings.Contains(why, "inside an app") {
		t.Errorf("a program inside an app would update itself: %q", why)
	}
}

func TestUpdateSettings(t *testing.T) {
	home := t.TempDir()
	if s, on := UpdateSettings(home); s != "https://api.batiyao.com" || !on {
		t.Errorf("default: %s %v", s, on)
	}
	os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"server":"https://example.test","no_auto_update":true}`), 0o600)
	if s, on := UpdateSettings(home); s != "https://example.test" || on {
		t.Errorf("pinned: %s %v", s, on)
	}
}
