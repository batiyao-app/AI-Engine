package engine

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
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

type lockedLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedLog) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

const sampleNotes = `[
 {"id":"n1","code":"INPUT_NOT_TAKEN","level":"info","state":"open","kind":"video.animate","about":{"input":"end_image"},
  "text":"No video.animate tool on this machine takes end_image.","more":"https://developer.batiyao.com/ai-engine/notes#INPUT_NOT_TAKEN",
  "since":"2026-12-24T12:13:48Z","last_at":"2026-12-24T12:13:48Z"},
 {"id":"n2","code":"SAME_MODEL_TWICE","level":"act","state":"open","kind":"text.generate","model":"m-1","tool":"s/t2","about":{"listed":"s/t"},
  "text":"s/t and s/t2 are both text.generate with model m-1, so only s/t is listed.","future_field":{"kept":true}},
 {"id":"n3","code":"SOMETHING_NEW","level":"urgent","state":"open","text":"A code this engine doesn't know."}
]`

// An engine that reads notes says so in its hello, keeps Batiyao's list
// (as sent, with when it came), logs each new note once, logs a rejected
// result's reason, and dismisses a note with note_state (§161.5).
func TestNotesFromBatiyao(t *testing.T) {
	var mu sync.Mutex
	var helloNotes string
	var got []protocol.Frame
	hellos := make(chan struct{}, 10)
	up := websocket.Upgrader{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		mu.Lock()
		helloNotes = string(hello.Notes)
		mu.Unlock()
		_ = c.WriteJSON(protocol.Frame{Type: protocol.FrameWelcome, Name: "Batiyao-TEST"})
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"notes","notes":`+sampleNotes+`}`))
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"ack","task_id":"x9","rejected":"file_type"}`))
		hellos <- struct{}{}
		for {
			var f protocol.Frame
			if c.ReadJSON(&f) != nil {
				return
			}
			mu.Lock()
			got = append(got, f)
			mu.Unlock()
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, CurvePreferences: []tls.CurveID{tls.X25519MLKEM768}}
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	batiyaoRoots = pool
	defer func() { batiyaoRoots = nil }()

	home := t.TempDir()
	cert, _ := json.Marshal(protocol.EnrolPollReply{Status: "approved", Certificate: &protocol.SignedCertificate{}})
	os.WriteFile(filepath.Join(home, "certificate.json"), cert, 0o600)
	os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"server":"`+srv.URL+`","servers":[{"name":"s","command":["true"]}],"tools":[{"server":"s","name":"t","kind":"text.generate","model":"m-1"}]}`), 0o600)
	e, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.Notes(); n != nil || err != nil {
		t.Fatalf("notes before any: %v %v", n, err)
	}
	logged := &lockedLog{}
	log.SetOutput(logged)
	defer log.SetOutput(os.Stderr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.run(ctx)
	select {
	case <-hellos:
	case <-time.After(10 * time.Second):
		t.Fatal("no hello")
	}
	var kept *BatiyaoNotes
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if kept, _ = e.Notes(); kept != nil && strings.Contains(logged.String(), "rejected") {
			break
		}
	}
	mu.Lock()
	if helloNotes != "1" {
		t.Errorf(`hello says notes %q; want 1`, helloNotes)
	}
	mu.Unlock()
	if kept == nil || len(kept.Notes) != 3 || len(kept.Heads()) != 3 || time.Since(kept.ReceivedAt) > time.Minute {
		t.Fatalf("kept %+v", kept)
	}
	if !strings.Contains(string(kept.Notes[1]), `"future_field"`) {
		t.Errorf("a note isn't kept as Batiyao sent it: %s", kept.Notes[1])
	}
	if fi, err := os.Stat(filepath.Join(home, notesFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("notes file: %v %v", fi, err)
	}
	for _, want := range []string{
		"Batiyao's note INPUT_NOT_TAKEN (info) about video.animate: No video.animate tool on this machine takes end_image.",
		"Batiyao's note SAME_MODEL_TWICE (act) about s/t2: s/t and s/t2",
		"Batiyao's note SOMETHING_NEW (info) about this machine: A code this engine doesn't know.",
		"task x9: Batiyao rejected its result (file_type)",
	} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logged.String())
		}
	}
	// The same list again (a reconnect) logs nothing new.
	e.receiveNotes(json.RawMessage(sampleNotes))
	if n := strings.Count(logged.String(), "Batiyao's note INPUT_NOT_TAKEN"); n != 1 {
		t.Errorf("logged %d times", n)
	}

	if err := e.DismissNote("nope"); !errors.Is(err, ErrUnknownNote) {
		t.Errorf("unknown note: %v", err)
	}
	if err := e.DismissNote("n2"); err != nil {
		t.Fatal(err)
	}
	var sent protocol.Frame
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		for _, f := range got {
			if f.Type == protocol.FrameNoteState {
				sent = f
			}
		}
		mu.Unlock()
		if sent.Type != "" {
			break
		}
	}
	if sent.ID != "n2" || sent.State != "dismissed" {
		t.Errorf("note_state %+v", sent)
	}
	if kept, _ = e.Notes(); len(kept.Heads()) != 2 {
		t.Errorf("the dismissed note is still kept: %d", len(kept.Heads()))
	}

	cancel()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.mu.Lock()
		gone := e.sendFrame == nil
		e.mu.Unlock()
		if gone {
			break
		}
	}
	if err := e.DismissNote("n1"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("dismiss offline: %v", err)
	}
}
