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

// update installs only what Batiyao signed.
func TestUpdateOnlySigned(t *testing.T) {
	signer, _ := protocol.NewReleaseSigner(make([]byte, 32))
	oldKey := protocol.ReleaseKey
	protocol.ReleaseKey = signer.PublicKey()
	defer func() { protocol.ReleaseKey = oldKey }()
	bin := []byte("new program")
	h := sha256.Sum256(bin)
	sums := hex.EncodeToString(h[:]) + "  " + AssetName() + "\n"
	sign := func(tag, s string) []byte { sr, _ := signer.Sign(tag, []byte(s)); b, _ := json.Marshal(sr); return b }
	sig := sign("v99.0.0", sums)
	withSig := true
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			assets := []any{
				map[string]any{"name": AssetName(), "browser_download_url": srv.URL + "/bin"},
				map[string]any{"name": "SHA256SUMS", "browser_download_url": srv.URL + "/sums"},
			}
			if withSig {
				assets = append(assets, map[string]any{"name": "SHA256SUMS.sig", "browser_download_url": srv.URL + "/sig"})
			}
			json.NewEncoder(w).Encode(map[string]any{"tag_name": "v99.0.0", "assets": assets})
		case "/sig":
			w.Write(sig)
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
	// Everything below must fail before touching the program: Update
	// would replace the test binary, so each case breaks a check.
	refuse := func(what string) {
		t.Helper()
		l, err := CheckLatest(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Update(context.Background(), l); err == nil {
			t.Fatalf("installed %s", what)
		}
	}
	good := sums
	bin = []byte("tampered program") // the list is signed, the file isn't on it
	refuse("a file not on the signed list")
	bin = []byte("new program")
	sums = good + "0000000000000000000000000000000000000000000000000000000000000000  extra\n"
	refuse("a SHA256SUMS that isn't the signed one")
	sums, sig = good, sign("v98.0.0", good)
	refuse("a signature for another tag")
	other, _ := protocol.NewReleaseSigner(append(make([]byte, 31), 1))
	sr, _ := other.Sign("v99.0.0", []byte(good))
	sig, _ = json.Marshal(sr)
	refuse("a release signed by another key")
	withSig = false
	refuse("an unsigned release")
}

// Batiyao refusing an unsigned build says what to do.
func TestRefusedUnsigned(t *testing.T) {
	err := refusal(protocol.Frame{Type: "refused", Error: json.RawMessage(`{"code":"UNSIGNED_BUILD","message":"x"}`)})
	if r, ok := err.(*Refused); !ok || r.Code != CodeUnsignedBuild || err.Error() != "this build isn't one Batiyao signed; run batiyao-engine update" {
		t.Errorf("%v", err)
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
		select { // watch sends the reason, then stops the engine
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Error("engine not stopped")
		}
		stop()
	}
}
