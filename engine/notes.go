package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

// ListingNotes are the notes Batiyao works out about how this machine's
// tools are listed (spec.ListingNotes, PLATFORM_REQUIREMENTS §161 part A),
// worked out here with the same code: this machine's tools in the order
// its hello lists them, with the tools of with in place of their server's
// (a server tried before it is added comes last, as it would once added).
func (e *Engine) ListingNotes(with []EnrolledTool) []spec.ListingNote {
	replaced := map[string]bool{}
	for _, t := range with {
		replaced[t.Server] = true
	}
	var tools []spec.ListedTool
	for _, t := range append(append([]EnrolledTool(nil), e.cfg.Tools...), with...) {
		if replaced[t.Server] && !containsTool(with, t) {
			continue
		}
		tools = append(tools, spec.ListedTool{Name: t.ID(), Kind: t.Kind, Model: t.Model, InputSchema: t.InputSchema, Template: t.Template, Time: t.Time, LongestS: t.LongestS, Context: t.Context})
	}
	return e.spec.ListingNotes("", tools)
}

func containsTool(list []EnrolledTool, t EnrolledTool) bool {
	for _, x := range list {
		if x.Server == t.Server && x.Name == t.Name {
			return true
		}
	}
	return false
}

// BatiyaoNotes is the last list of notes Batiyao sent this machine about
// its tools (PLATFORM_REQUIREMENTS §161.5), with when it came: the engine
// keeps it so `batiyao-engine notes` and GET /v1/notes work offline. Each
// note is kept as Batiyao sent it ({id, code, level, state, kind, model,
// tool, about, text, more, since, last_at}; codes are only ever added).
type BatiyaoNotes struct {
	ReceivedAt time.Time         `json:"received_at"`
	Notes      []json.RawMessage `json:"notes"`
}

// NoteHead is what the engine itself reads of one of Batiyao's notes.
type NoteHead struct {
	ID    string `json:"id"`
	Code  string `json:"code"`
	Level string `json:"level"`
	Kind  string `json:"kind"`
	Tool  string `json:"tool"`
	Text  string `json:"text"`
	More  string `json:"more"`
}

// Subject is what the note is about: its tool, else its kind, else the
// whole machine.
func (n NoteHead) Subject() string {
	switch {
	case n.Tool != "":
		return n.Tool
	case n.Kind != "":
		return n.Kind
	}
	return "this machine"
}

const (
	notesFile = "notes.json"
	maxNotes  = 1000 // more than any machine has; a list beyond it is cut
)

var (
	// ErrNotConnected: a dismissal needs the connection to Batiyao.
	ErrNotConnected = errors.New("this engine isn't connected to Batiyao right now; try again once it is")
	// ErrUnknownNote: the id isn't in the last list Batiyao sent.
	ErrUnknownNote = errors.New("no open note has that id (batiyao-engine notes lists them)")
)

// Notes is the last list Batiyao sent, or nil if it has sent none yet.
func (e *Engine) Notes() (*BatiyaoNotes, error) {
	e.notesMu.Lock()
	defer e.notesMu.Unlock()
	return e.readNotes()
}

func (e *Engine) readNotes() (*BatiyaoNotes, error) {
	raw, err := os.ReadFile(filepath.Join(e.home, notesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var n BatiyaoNotes
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("%s: %v", notesFile, err)
	}
	return &n, nil
}

func (e *Engine) writeNotes(n *BatiyaoNotes) error {
	if n.Notes == nil {
		n.Notes = []json.RawMessage{}
	}
	b, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(e.home, notesFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(e.home, notesFile))
}

// Heads reads the engine's part of each note; a note it can't read is
// left out.
func (n *BatiyaoNotes) Heads() []NoteHead {
	var out []NoteHead
	for _, raw := range n.Notes {
		var h NoteHead
		if json.Unmarshal(raw, &h) == nil && h.ID != "" {
			out = append(out, h)
		}
	}
	return out
}

// receiveNotes keeps a notes frame's list, replacing the last one, and
// logs each note that wasn't in it (a reconnect resends the same list and
// logs nothing).
func (e *Engine) receiveNotes(raw json.RawMessage) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		log.Printf("Batiyao sent notes this engine can't read: %v", err)
		return
	}
	if len(list) > maxNotes {
		list = list[:maxNotes]
	}
	e.notesMu.Lock()
	defer e.notesMu.Unlock()
	seen := map[string]bool{}
	if old, err := e.readNotes(); err == nil && old != nil {
		for _, h := range old.Heads() {
			seen[h.ID] = true
		}
	}
	now := &BatiyaoNotes{ReceivedAt: time.Now().UTC().Truncate(time.Second), Notes: list}
	if err := e.writeNotes(now); err != nil {
		log.Printf("couldn't keep Batiyao's notes: %v", err)
	}
	for _, h := range now.Heads() {
		if !seen[h.ID] {
			log.Printf("Batiyao's note %s (%s) about %s: %s", h.Code, levelOf(h.Level), h.Subject(), h.Text)
		}
	}
}

// levelOf is a note's level, with one the engine doesn't know read as info
// (§161.5).
func levelOf(l string) string {
	switch l {
	case spec.LevelAct, spec.LevelAdvice:
		return l
	}
	return spec.LevelInfo
}

// DismissNote tells Batiyao the machine's owner dismissed an open note
// (note_state), and takes it off the kept list. Batiyao then sends the
// list again without it.
func (e *Engine) DismissNote(id string) error {
	e.notesMu.Lock()
	defer e.notesMu.Unlock()
	n, err := e.readNotes()
	if err != nil {
		return err
	}
	at := -1
	if n != nil {
		for i, raw := range n.Notes {
			var h NoteHead
			if json.Unmarshal(raw, &h) == nil && h.ID == id {
				at = i
			}
		}
	}
	if at < 0 {
		return ErrUnknownNote
	}
	e.mu.Lock()
	send := e.sendFrame
	e.mu.Unlock()
	if send == nil {
		return ErrNotConnected
	}
	if err := send(protocol.Frame{Type: protocol.FrameNoteState, ID: id, State: "dismissed"}); err != nil {
		return ErrNotConnected
	}
	n.Notes = append(n.Notes[:at], n.Notes[at+1:]...)
	if err := e.writeNotes(n); err != nil {
		return err
	}
	log.Printf("note %s dismissed on this machine", id)
	return nil
}
