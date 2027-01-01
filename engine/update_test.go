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
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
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

// update installs only what Batiyao signed and lists as accepted.
func TestUpdateOnlySigned(t *testing.T) {
	signer, _ := protocol.NewReleaseSigner(make([]byte, 32))
	oldKey := protocol.ReleaseKey
	protocol.ReleaseKey = signer.PublicKey()
	defer func() { protocol.ReleaseKey = oldKey }()
	bin := []byte("new program")
	h := sha256.Sum256(bin)
	good := hex.EncodeToString(h[:])
	sums := good + "  " + AssetName() + "\n"
	sign := func(tag, s string) []byte { sr, _ := signer.Sign(tag, []byte(s)); b, _ := json.Marshal(sr); return b }
	sig := sign("v99.0.0", sums)
	withSig, listed := true, good
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/engine/releases":
			files := map[string]string{"batiyao-engine-plan9-386": good}
			if listed != "" {
				files[AssetName()] = listed
			}
			json.NewEncoder(w).Encode(map[string]any{"releases": []any{
				map[string]any{"tag": "v0.1.0", "files": map[string]string{AssetName(): good}},
				map[string]any{"tag": "v99.0.0", "files": files},
			}})
		case "/download/v99.0.0/SHA256SUMS.sig":
			if withSig {
				w.Write(sig)
			} else {
				http.NotFound(w, r)
			}
		case "/download/v99.0.0/" + AssetName():
			w.Write(bin)
		case "/download/v99.0.0/SHA256SUMS":
			w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := ReleaseDownload
	ReleaseDownload = srv.URL + "/download/"
	defer func() { ReleaseDownload = old }()

	l, err := CheckSigned(context.Background(), srv.URL)
	if err != nil || !l.Newer || l.Version != "99.0.0" || l.listed != good {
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
	// Everything below must fail before touching the program: Update
	// would replace the test binary, so each case breaks a check.
	refuse := func(what string) {
		t.Helper()
		l, err := CheckSigned(context.Background(), srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Update(context.Background(), l); err == nil {
			t.Fatalf("installed %s", what)
		}
	}
	goodSums := sums
	bin = []byte("tampered program") // the list is signed, the file isn't on it
	refuse("a file not on the signed list")
	bin = []byte("new program")
	sums = goodSums + "0000000000000000000000000000000000000000000000000000000000000000  extra\n"
	refuse("a SHA256SUMS that isn't the signed one")
	sums, sig = goodSums, sign("v98.0.0", goodSums)
	refuse("a signature for another tag")
	other, _ := protocol.NewReleaseSigner(append(make([]byte, 31), 1))
	sr, _ := other.Sign("v99.0.0", []byte(goodSums))
	sig, _ = json.Marshal(sr)
	refuse("a release signed by another key")
	sig = sign("v99.0.0", goodSums)
	withSig = false
	refuse("an unsigned release")
	withSig = true
	listed = strings.Repeat("0", 64)
	refuse("a build Batiyao's list carries with another hash")
	// Signed on GitHub, but not yet on Batiyao's list: the newest it
	// accepts is still the old release, so there is nothing to install.
	listed = ""
	l, err = CheckSigned(context.Background(), srv.URL)
	if err != nil || l.Version != "0.1.0" {
		t.Errorf("a release not yet on Batiyao's list was offered: %+v %v", l, err)
	}
	if _, err := Update(context.Background(), &Latest{Version: "99.0.0", Newer: true, tag: "v99.0.0",
		asset: ReleaseDownload + "v99.0.0/" + AssetName(), sums: ReleaseDownload + "v99.0.0/SHA256SUMS",
		sig: ReleaseDownload + "v99.0.0/SHA256SUMS.sig"}); err == nil || !strings.Contains(err.Error(), "doesn't list") {
		t.Errorf("installed a release Batiyao doesn't list: %v", err)
	}
}

// Batiyao refusing an unsigned build says what to do.
func TestRefusedUnsigned(t *testing.T) {
	err := refusal(protocol.Frame{Type: "refused", Error: json.RawMessage(`{"code":"UNSIGNED_BUILD","message":"x"}`)})
	if r, ok := err.(*Refused); !ok || r.Code != CodeUnsignedBuild || err.Error() != "this build isn't one Batiyao signed; run batiyao-engine update" {
		t.Errorf("%v", err)
	}
}

// While what was being made is kept for the line's return, an update or what
// an app opened waits; what the person changes doesn't.
func TestReloadWaitsForWhatIsKept(t *testing.T) {
	for _, c := range []struct {
		program, changed, offers, keeping bool
		want                              string
		later                             bool
	}{
		{},
		{keeping: true},
		{program: true, want: "program"},
		{program: true, keeping: true, later: true},
		{program: true, changed: true, keeping: true, want: "program"}, // the new program reads the change too
		{changed: true, want: "change"},
		{changed: true, offers: true, keeping: true, want: "change"},
		{offers: true, want: "offers"},
		{offers: true, keeping: true, later: true},
		{program: true, offers: true, want: "program"},
	} {
		r, later := reloadNow(c.program, c.changed, c.offers, c.keeping)
		got := ""
		switch {
		case r == nil:
		case r.Program:
			got = "program"
		case r.Offers:
			got = "offers"
		default:
			got = "change"
		}
		if got != c.want || later != c.later {
			t.Errorf("%+v: %q, later %v", c, got, later)
		}
	}
}

// add/remove (config) and enrol (certificate) stop the running engine
// with a Reload.
func TestWatchReloads(t *testing.T) {
	old := WatchEvery
	WatchEvery = 20 * time.Millisecond
	defer func() { WatchEvery = old }()
	for _, change := range []func(home string){
		func(h string) { os.WriteFile(filepath.Join(h, "config.json"), []byte(`{"server":"x"}`), 0o600) },
		func(h string) { os.WriteFile(filepath.Join(h, "certificate.json"), []byte(`{}`), 0o600) },
	} {
		home := t.TempDir()
		os.WriteFile(filepath.Join(home, "config.json"), []byte(`{}`), 0o600)
		e := &Engine{home: home}
		ctx, stop := context.WithCancel(context.Background())
		why := make(chan *Reload, 1)
		go e.watch(ctx, stop, why, nil)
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
		select { // watch sends the reason, then stops the engine
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Error("engine not stopped")
		}
		stop()
	}
}
