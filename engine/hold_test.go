package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/gorilla/websocket"
)

// fakeBatiyao accepts engine connections: a challenge, the hello, a
// welcome, then it records every frame. hellos gets one value per hello.
func fakeBatiyao(t *testing.T) (*httptest.Server, chan struct{}, func() []string) {
	t.Helper()
	hellos := make(chan struct{}, 10)
	var mu sync.Mutex
	var frames []string
	up := websocket.Upgrader{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/engine/connect" {
			http.NotFound(w, r)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameChallenge, Nonce: "nonce"})
		var hello protocol.Frame
		if c.ReadJSON(&hello) != nil || hello.Type != protocol.FrameHello {
			return
		}
		hellos <- struct{}{}
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameWelcome, Name: "Batiyao-TEST"})
		for {
			var f protocol.Frame
			if c.ReadJSON(&f) != nil {
				mu.Lock()
				frames = append(frames, "closed")
				mu.Unlock()
				return
			}
			mu.Lock()
			frames = append(frames, f.Type)
			mu.Unlock()
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	batiyaoRoots = pool
	t.Cleanup(func() { batiyaoRoots = nil })
	return srv, hellos, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), frames...) }
}

// A self-test's hold drains the connection (Batiyao sends nothing new),
// keeps the engine away while it lasts, and reconnects it at once after.
func TestHoldPausesBatiyao(t *testing.T) {
	srv, hellos, frames := fakeBatiyao(t)
	home := t.TempDir()
	cert, _ := json.Marshal(protocol.EnrolPollReply{Status: "approved", Certificate: &protocol.SignedCertificate{}})
	os.WriteFile(filepath.Join(home, "certificate.json"), cert, 0o600)
	os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"server":"`+srv.URL+`","servers":[{"name":"s","command":["true"]}],"tools":[{"server":"s","name":"t","kind":"text.generate","model":"m-1"}]}`), 0o600)
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.run(ctx)
	wait := func(what string) {
		t.Helper()
		select {
		case <-hellos:
		case <-time.After(10 * time.Second):
			t.Fatalf("no hello %s; frames %v", what, frames())
		}
	}
	wait("at first")

	var said []string
	release := e.Hold(ctx, func(s string) { said = append(said, s) })
	deadline := time.Now().Add(5 * time.Second)
	for e.State() != StatePaused && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if e.State() != StatePaused {
		t.Fatalf("state %s while held", e.State())
	}
	if got := strings.Join(frames(), " "); got != "drain closed" {
		t.Errorf("Batiyao saw %q; want a drain, then the close", got)
	}
	if len(said) == 0 {
		t.Error("the person wasn't told")
	}
	select {
	case <-hellos:
		t.Fatal("reconnected while held")
	case <-time.After(300 * time.Millisecond):
	}
	second := e.Hold(ctx, func(string) {}) // two self-tests: both must end
	release()
	release() // twice is harmless
	select {
	case <-hellos:
		t.Fatal("reconnected while the second hold lasts")
	case <-time.After(300 * time.Millisecond):
	}
	second()
	wait("after the holds ended")
	for end := time.Now().Add(5 * time.Second); e.State() != StateConnected && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if e.State() != StateConnected {
		t.Errorf("state %s after the hold", e.State())
	}
}
