// Package comfyui is the engine's built-in adapter for a ComfyUI on the
// supplier's own machine (standard: MCP-INTERFACE, "ComfyUI"). It runs one
// of the owner's own workflows as one Batiyao tool: the owner says which
// node takes the prompt, the pictures, the seed, the length and the size,
// and which gives the video, and ticks only the optional inputs the
// workflow really takes. Each call uploads the pictures, runs the
// workflow, makes the result meet Batiyao's video rules with ffmpeg, and
// deletes everything the call left in ComfyUI. Batiyao ships no models:
// the workflow and its weights are the owner's.
package comfyui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// DefaultName is the first ComfyUI workflow's server; another is
// "comfyui-<label>".
const DefaultName = "comfyui"

var nameRe = regexp.MustCompile(`^comfyui(-[a-z0-9][a-z0-9-]{0,30})?$`)

// IsServerName says whether name is one of this adapter's servers.
func IsServerName(name string) bool { return nameRe.MatchString(name) }

// modelRe is a model tag as the standard asks: lowercase, the real model.
var modelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.:/-]{1,79}$`)

// Kinds are what the adapter offers, so far.
var Kinds = []string{"video.animate", "video.generate"}

// Mapping is one workflow as one tool, kept in the engine's home.
type Mapping struct {
	Name     string          `json:"name"`  // its server: comfyui or comfyui-<label>
	URL      string          `json:"url"`   // ComfyUI on this machine
	Dir      string          `json:"dir"`   // ComfyUI's folder (input/, output/, temp/)
	Kind     string          `json:"kind"`  // a Batiyao kind
	Model    string          `json:"model"` // the real model, as batiyao/model
	Workflow json.RawMessage `json:"workflow"`
	Bind     []Bind          `json:"bind"`
	Unlink   []Unlink        `json:"unlink,omitempty"`
	Output   string          `json:"output"` // the node whose file is the result
	// Frames is how many frames to ask for each length offered, in
	// seconds ({"5": 81}); only those lengths are offered.
	Frames map[string]int `json:"frames"`
	// Sizes (video.generate) is the size to ask for each shape offered
	// ({"9:16": [480, 832]}); only those shapes are offered.
	Sizes map[string][2]int `json:"sizes,omitempty"`
	// LongSide (video.animate) is the long side to ask for; the other
	// follows the picture's shape.
	LongSide int `json:"long_side,omitempty"`
	// Takes are the optional inputs the owner ticked.
	Takes []string `json:"takes,omitempty"`
	// Time is how long the workflow usually takes, as the owner says it
	// (batiyao/time, Tool Spec 1.19); nil: a call ends at CallLimit.
	Time *spec.Time `json:"time,omitempty"`
}

// Bind puts a request's value in a node's input. From is prompt, seed,
// frames, width or height; for video.animate first_image (the picture
// when the video opens on it) or last_image (end_image, or the picture
// when it closes on it); for video.generate reference_images[N].
type Bind struct {
	Node  string `json:"node"`
	Input string `json:"input"`
	From  string `json:"from"`
}

// Unlink removes a node's input (a link from another node) when a value
// is absent: the start-frame input of a first-and-last-frame node when
// the video only closes on its picture, for example.
type Unlink struct {
	Node   string `json:"node"`
	Input  string `json:"input"`
	Unless string `json:"unless"`
}

var refRe = regexp.MustCompile(`^reference_images\[([0-9])\]$`)

func validFrom(kind, from string) bool {
	switch from {
	case "prompt", "seed", "frames", "width", "height":
		return true
	case "first_image", "last_image":
		return kind == "video.animate"
	}
	return kind == "video.generate" && refRe.MatchString(from)
}

// nodes is a workflow in ComfyUI's API format.
type nodes map[string]struct {
	Class  string                     `json:"class_type"`
	Inputs map[string]json.RawMessage `json:"inputs"`
}

func (m *Mapping) graph() (nodes, error) {
	var g nodes
	if err := json.Unmarshal(m.Workflow, &g); err != nil || len(g) == 0 {
		return nil, errors.New("the workflow isn't in ComfyUI's API format (in ComfyUI: Workflow → Export (API))")
	}
	for id, n := range g {
		if n.Class == "" {
			return nil, fmt.Errorf("node %s has no class_type: export the workflow with Export (API)", id)
		}
	}
	return g, nil
}

// bound is what the request values are bound to, by From.
func (m *Mapping) bound(from string) bool {
	for _, b := range m.Bind {
		if b.From == from {
			return true
		}
	}
	return false
}

// RefSlots is how many reference pictures the workflow takes: the
// reference_images[N] binds, counted from 0.
func (m *Mapping) RefSlots() int {
	n := 0
	for m.bound(fmt.Sprintf("reference_images[%d]", n)) {
		n++
	}
	return n
}

func (m *Mapping) takes(input string) bool {
	for _, t := range m.Takes {
		if t == input {
			return true
		}
	}
	return false
}

// Durations are the lengths offered, sorted.
func (m *Mapping) Durations() []int {
	var out []int
	for k := range m.Frames {
		if d, err := strconv.Atoi(k); err == nil {
			out = append(out, d)
		}
	}
	sort.Ints(out)
	return out
}

// Shapes are the aspect ratios offered (video.generate), in the spec's order.
func (m *Mapping) Shapes() []string {
	var out []string
	for _, a := range []string{"1:1", "4:5", "9:16", "16:9"} {
		if _, ok := m.Sizes[a]; ok {
			out = append(out, a)
		}
	}
	return out
}

// Check says what is wrong with a mapping, before anything is saved.
func (m *Mapping) Check() error {
	if !IsServerName(m.Name) {
		return fmt.Errorf("%q isn't a ComfyUI server name (comfyui, or comfyui-<label> in lowercase letters, digits and -)", m.Name)
	}
	if err := checkURL(m.URL); err != nil {
		return err
	}
	if m.Dir == "" {
		return errors.New("give ComfyUI's folder (--dir, the one with input/ and output/): each call's pictures and video are deleted from it")
	}
	for _, sub := range []string{"input", "output"} {
		if fi, err := os.Stat(filepath.Join(m.Dir, sub)); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s has no %s folder: give ComfyUI's own folder", m.Dir, sub)
		}
	}
	known := false
	for _, k := range Kinds {
		known = known || k == m.Kind
	}
	if !known {
		return fmt.Errorf("the ComfyUI adapter offers %s, not %q", strings.Join(Kinds, " and "), m.Kind)
	}
	if !modelRe.MatchString(m.Model) || strings.Contains(m.Model, "batiyao") {
		return fmt.Errorf("model %q: name the real model and version in lowercase letters, digits, . : / and - (for example wan2.2-flf2v-a14b)", m.Model)
	}
	g, err := m.graph()
	if err != nil {
		return err
	}
	has := func(node, input string) error {
		n, ok := g[node]
		if !ok {
			return fmt.Errorf("the workflow has no node %s", node)
		}
		if _, ok := n.Inputs[input]; !ok {
			return fmt.Errorf("node %s (%s) has no input %q", node, n.Class, input)
		}
		return nil
	}
	for _, b := range m.Bind {
		if !validFrom(m.Kind, b.From) {
			return fmt.Errorf("%s can't take %q (%s takes prompt, seed, frames, width, height%s)", b.Node, b.From, m.Kind, map[bool]string{true: ", first_image, last_image", false: ", reference_images[N]"}[m.Kind == "video.animate"])
		}
		if err := has(b.Node, b.Input); err != nil {
			return err
		}
	}
	for _, u := range m.Unlink {
		if err := has(u.Node, u.Input); err != nil {
			return err
		}
		if !validFrom(m.Kind, u.Unless) {
			return fmt.Errorf("unlink %s.%s unless %q: not a value of %s", u.Node, u.Input, u.Unless, m.Kind)
		}
	}
	if _, ok := g[m.Output]; !ok {
		return fmt.Errorf("the output node %q isn't in the workflow", m.Output)
	}
	need := []string{"prompt", "frames", "width", "height"}
	if m.Kind == "video.animate" {
		need = append(need, "first_image")
	}
	for _, f := range need {
		if !m.bound(f) {
			return fmt.Errorf("nothing takes %s: bind it to a node's input", f)
		}
	}
	if len(m.Durations()) == 0 {
		return errors.New("say how many frames each length takes (--frames 5=81)")
	}
	for k, n := range m.Frames {
		d, err := strconv.Atoi(k)
		if err != nil || (d != 5 && d != 10 && d != 15) || n < 1 {
			return fmt.Errorf("frames %s=%d: lengths are 5, 10 or 15 seconds, and a count of frames", k, n)
		}
	}
	switch m.Kind {
	case "video.animate":
		if m.LongSide < 64 {
			return errors.New("say the long side to ask the workflow for (--long-side 832)")
		}
		for _, t := range m.Takes {
			if t != "end_image" {
				return fmt.Errorf("video.animate's optional input is end_image, not %q", t)
			}
		}
		if m.takes("end_image") && !m.bound("last_image") {
			return errors.New("end_image is ticked, but nothing takes last_image: bind the workflow's end-frame picture to last_image")
		}
		if m.endOnly() && !m.bound("last_image") {
			return errors.New("first_image can be unlinked, so frame last gives the picture as the last frame, but nothing takes last_image")
		}
	case "video.generate":
		if len(m.Shapes()) == 0 {
			return errors.New("say the size to ask for each shape (--size 9:16=480x832)")
		}
		for a, wh := range m.Sizes {
			if wh[0] < 64 || wh[1] < 64 {
				return fmt.Errorf("size for %s: give width x height", a)
			}
		}
		for _, t := range m.Takes {
			if t != "reference_images" {
				return fmt.Errorf("video.generate's optional input is reference_images, not %q", t)
			}
		}
		if m.takes("reference_images") && m.RefSlots() == 0 {
			return errors.New("reference_images is ticked, but nothing takes reference_images[0]")
		}
	}
	return nil
}

// checkURL allows only a ComfyUI on this machine, for now.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return fmt.Errorf("ComfyUI's address %q: give http://127.0.0.1:<port>", raw)
	}
	h := u.Hostname()
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("ComfyUI must run on this machine (127.0.0.1), not %s, so each call's files can be deleted", h)
	}
	return nil
}

func mappingPath(home, name string) string {
	return filepath.Join(home, "comfyui", name+".json")
}

// Save keeps a checked mapping, readable by the owner only.
func Save(home string, m *Mapping) error {
	if err := m.Check(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(home, "comfyui"), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := mappingPath(home, m.Name) + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, mappingPath(home, m.Name))
}

// Load reads a saved mapping.
func Load(home, name string) (*Mapping, error) {
	if !IsServerName(name) {
		return nil, fmt.Errorf("%q isn't a ComfyUI server name", name)
	}
	b, err := os.ReadFile(mappingPath(home, name))
	if err != nil {
		return nil, fmt.Errorf("no ComfyUI workflow %s: add it with batiyao-engine add comfyui", name)
	}
	var m Mapping
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %v", mappingPath(home, name), err)
	}
	return &m, nil
}

// Delete forgets a mapping.
func Delete(home, name string) error {
	if !IsServerName(name) {
		return nil
	}
	err := os.Remove(mappingPath(home, name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
