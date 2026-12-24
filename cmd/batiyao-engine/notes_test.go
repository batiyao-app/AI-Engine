package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/batiyao-app/AI-Engine/engine"
)

func TestPrintBatiyaoNotes(t *testing.T) {
	var b strings.Builder
	printBatiyaoNotes(&b, nil)
	if !strings.Contains(b.String(), "hasn't sent this engine any notes yet") {
		t.Errorf("none yet: %s", b.String())
	}
	b.Reset()
	printBatiyaoNotes(&b, &engine.BatiyaoNotes{ReceivedAt: time.Now()})
	if !strings.Contains(b.String(), "no open notes") {
		t.Errorf("empty: %s", b.String())
	}
	b.Reset()
	n := &engine.BatiyaoNotes{ReceivedAt: time.Now(), Notes: []json.RawMessage{
		json.RawMessage(`{"id":"i1","code":"INPUT_NOT_TAKEN","level":"info","kind":"video.animate","text":"Nobody takes end_image.","more":"https://developer.batiyao.com/ai-engine/notes#INPUT_NOT_TAKEN"}`),
		json.RawMessage(`{"id":"a1","code":"SAME_MODEL_TWICE","level":"act","tool":"s/t2","text":"Only s/t is listed."}`),
		json.RawMessage(`{"id":"u1","code":"NEW_CODE","level":"loud","text":"Something new."}`),
	}}
	printBatiyaoNotes(&b, n)
	out := b.String()
	act, info, unknown := strings.Index(out, "act     s/t2: Only s/t is listed."), strings.Index(out, "info    video.animate: Nobody takes end_image."), strings.Index(out, "info    this machine: Something new.")
	if act < 0 || info < 0 || unknown < 0 || act > info {
		t.Errorf("order or words:\n%s", out)
	}
	for _, want := range []string{"How to fix it: https://developer.batiyao.com/ai-engine/notes#INPUT_NOT_TAKEN", "batiyao-engine notes dismiss a1"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}

func TestControlNotes(t *testing.T) {
	c, home, _ := startTestControl(t)
	e, err := engine.Open(c.home)
	if err != nil {
		t.Fatal(err)
	}
	c.cur.Store(e)
	if resp, body := call(t, c, "GET", "/v1/notes", "", nil); resp.StatusCode != 200 || strings.TrimSpace(body) != `{"notes":[]}` {
		t.Errorf("before any: %d %s", resp.StatusCode, body)
	}
	os.WriteFile(filepath.Join(home, "notes.json"), []byte(`{"received_at":"2026-12-24T15:46:00Z","notes":[{"id":"n1","code":"INPUT_NOT_TAKEN","level":"info","text":"t"}]}`), 0o600)
	if resp, body := call(t, c, "GET", "/v1/notes", "", nil); resp.StatusCode != 200 || !strings.Contains(body, `"received_at":"2026-12-24T15:46:00Z"`) || !strings.Contains(body, `"id":"n1"`) {
		t.Errorf("kept list: %d %s", resp.StatusCode, body)
	}
	if resp, _ := call(t, c, "PUT", "/v1/notes/n1", `{"state": "open"}`, nil); resp.StatusCode != 400 {
		t.Errorf("open from the engine: %d", resp.StatusCode)
	}
	if resp, _ := call(t, c, "PUT", "/v1/notes/zz", `{"state": "dismissed"}`, nil); resp.StatusCode != 404 {
		t.Errorf("unknown: %d", resp.StatusCode)
	}
	if resp, body := call(t, c, "PUT", "/v1/notes/n1", `{"state": "dismissed"}`, nil); resp.StatusCode != 409 || !strings.Contains(body, "isn't connected") {
		t.Errorf("not connected: %d %s", resp.StatusCode, body)
	}
}
