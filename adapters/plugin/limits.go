package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// Limits are the numbers Batiyao publishes for plugins, the same on phones
// and computers.
type Limits struct {
	File              int `json:"mcp_file_max_bytes"`   // one file given to a tool
	Answer            int `json:"mcp_answer_max_bytes"` // one answer, as JSON
	Files             int `json:"plugin_files_max_bytes"`
	Entry             int `json:"plugin_entry_max_bytes"`
	Icon              int `json:"plugin_icon_max_bytes"`
	IconMinPixels     int `json:"plugin_icon_min_pixels"`
	IconMaxPixels     int `json:"plugin_icon_max_pixels"`
	CallSeconds       int `json:"plugin_call_seconds"`     // one call, and again at each progress
	CallMaxSeconds    int `json:"plugin_call_max_seconds"` // one call in all
	FetchSend         int `json:"plugin_fetch_send_max_bytes"`
	FetchAnswer       int `json:"plugin_fetch_answer_max_bytes"`
	Fetches           int `json:"plugin_fetch_concurrent"`
	Sockets           int `json:"plugin_ws_concurrent"`
	Message           int `json:"plugin_ws_message_max_bytes"`
	SocketReceive     int `json:"plugin_ws_receive_max_bytes_per_call"`
	SocketIdleSeconds int `json:"plugin_ws_idle_seconds"`
	Storage           int `json:"plugin_storage_max_bytes"`
	OutFile           int `json:"plugin_output_file_max_bytes"`
	OutFiles          int `json:"plugin_output_files_max_bytes_per_call"`
	OutCount          int `json:"plugin_output_files_per_call"`
}

// builtIn are the numbers used until Batiyao has said others.
var builtIn = Limits{
	File: 8 << 20, Answer: 16 << 20,
	Files: 20 << 20, Entry: 5 << 20, Icon: 256 << 10, IconMinPixels: 256, IconMaxPixels: 1024,
	CallSeconds: 60, CallMaxSeconds: 300,
	FetchSend: 20 << 20, FetchAnswer: 50 << 20, Fetches: 6,
	Sockets: 4, Message: 1 << 20, SocketReceive: 50 << 20, SocketIdleSeconds: 300,
	Storage: 64 << 10,
	OutFile: 100 << 20, OutFiles: 200 << 20, OutCount: 10,
}

var current atomic.Pointer[Limits]

// limits are the numbers that hold now.
func limits() Limits {
	if l := current.Load(); l != nil {
		return *l
	}
	return builtIn
}

func limitsFile(home string) string { return filepath.Join(home, "plugins", "limits.json") }

// UseLimits takes up the numbers last heard from Batiyao, kept in home.
func UseLimits(home string) {
	if b, err := os.ReadFile(limitsFile(home)); err == nil {
		if l, ok := parseLimits(b); ok {
			current.Store(&l)
		}
	}
}

// KeepLimits takes up numbers just heard from Batiyao, and keeps them for
// when it can't be reached.
func KeepLimits(home string, raw []byte) bool {
	l, ok := parseLimits(raw)
	if !ok {
		return false
	}
	current.Store(&l)
	b, _ := json.MarshalIndent(l, "", "  ")
	if os.MkdirAll(filepath.Dir(limitsFile(home)), 0o700) == nil {
		_ = writeFile(limitsFile(home), b)
	}
	return true
}

// LimitsFrom is where Batiyao publishes them, on its server.
const LimitsFrom = "/api/v1/ai/limits/plugins"

// LimitsOld says whether the numbers kept were heard longer ago than d.
func LimitsOld(home string, d time.Duration) bool {
	fi, err := os.Stat(limitsFile(home))
	return err != nil || time.Since(fi.ModTime()) > d
}

// parseLimits reads the numbers in raw over the built-in ones. One far out
// of their range is a mistake somewhere, and is left at the built-in.
func parseLimits(raw []byte) (Limits, bool) {
	var got, own map[string]json.RawMessage
	if json.Unmarshal(raw, &got) != nil {
		return Limits{}, false
	}
	b, _ := json.Marshal(builtIn)
	_ = json.Unmarshal(b, &own)
	some := false
	for k, v := range own {
		var n, was int
		_ = json.Unmarshal(v, &was)
		if json.Unmarshal(got[k], &n) == nil && n >= max(1, was/20) && n <= was*10 {
			own[k], some = got[k], true
		}
	}
	b, _ = json.Marshal(own)
	var l Limits
	return l, json.Unmarshal(b, &l) == nil && some
}
