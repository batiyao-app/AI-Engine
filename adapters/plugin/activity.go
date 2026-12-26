package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// The list of what a plugin tried to reach, as phones keep it: each request,
// live connection, sign-in and file, when, whether it was let go or why
// not, and how many bytes went each way. Never what was in them.

// Activity is one line of it.
type Activity struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"` // fetch, websocket, sign-in or file
	Host     string    `json:"host"` // the site, or a file's name
	Allowed  bool      `json:"allowed"`
	Refused  string    `json:"refused,omitempty"` // why it wasn't let go
	Note     string    `json:"note,omitempty"`    // what happened on the way, or a file's kind
	Sent     int64     `json:"sent"`
	Received int64     `json:"received"`
}

const maxActivity = 500

// trimmed is the list without its oldest lines over maxActivity. Those let
// go and those refused each keep half: a plugin that is refused again and
// again doesn't push out what it did.
func trimmed(list []*Activity) []*Activity {
	refused := 0
	for _, a := range list {
		if !a.Allowed {
			refused++
		}
	}
	out := []*Activity{}
	over := len(list) - maxActivity
	drop := min(over, max(0, refused-maxActivity/2)) // of those refused
	let := over - drop
	for _, a := range list {
		switch {
		case !a.Allowed && drop > 0:
			drop--
		case a.Allowed && let > 0:
			let--
		default:
			out = append(out, a)
		}
	}
	return out
}

// The running plugin writes one file, and signing in, which is done outside
// it, the other.
const (
	activityFile       = "activity.json"
	signInActivityFile = "activity-sign-in.json"
)

func readActivity(file string) []*Activity {
	var out []*Activity
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func writeActivity(file string, list []*Activity) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	if b, err := json.Marshal(trimmed(list)); err == nil {
		_ = writeFile(file, b)
	}
}

// LoadActivity is a plugin's list, the newest first.
func LoadActivity(home, name string) []*Activity {
	out := []*Activity{}
	if checkName(name) != nil {
		return out
	}
	for _, f := range []string{activityFile, signInActivityFile} {
		for _, a := range readActivity(filepath.Join(Folder(home, name), f)) {
			if a != nil {
				out = append(out, a)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	out = trimmed(out)
	slices.Reverse(out)
	return out
}

// activityLog is the list of one run, added to the one kept in file.
type activityLog struct {
	file string // "" keeps none

	mu      sync.Mutex
	was     []*Activity
	now     []*Activity
	changed bool
	saving  *time.Timer
}

func newActivityLog(file string) *activityLog {
	l := &activityLog{file: file}
	if file != "" {
		l.was = readActivity(file)
	}
	return l
}

// add begins a line. It is changed only through the log.
func (l *activityLog) add(kind, host string) *Activity {
	a := &Activity{At: time.Now().UTC(), Kind: kind, Host: clip(host, 200), Allowed: true}
	l.change(func() {
		if l.now = append(l.now, a); len(l.now) >= 2*maxActivity {
			l.now = trimmed(l.now)
		}
	})
	return a
}

func (l *activityLog) change(f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f()
	l.changed = true
	if l.file != "" && l.saving == nil {
		l.saving = time.AfterFunc(2*time.Second, l.save)
	}
}

func (l *activityLog) refuse(a *Activity, why string) {
	l.change(func() { a.Allowed, a.Refused = false, clip(why, 300) })
}

func (l *activityLog) note(a *Activity, s string) {
	l.change(func() {
		if a.Note != "" {
			s = a.Note + "; " + s
		}
		a.Note = clip(s, 300)
	})
}

func (l *activityLog) moved(a *Activity, sent, received int) {
	l.change(func() { a.Sent, a.Received = a.Sent+int64(sent), a.Received+int64(received) })
}

func (l *activityLog) save() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.saving != nil {
		l.saving.Stop()
		l.saving = nil
	}
	if l.file == "" || !l.changed {
		return
	}
	l.changed = false
	writeActivity(l.file, append(append([]*Activity{}, l.was...), l.now...))
}
