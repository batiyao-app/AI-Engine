// Package spec is Batiyao AI Engine Tool Spec v1: the tool kinds every
// instance speaks, with the same inputs and outputs on every host. The JSON
// schemas under v1/ are the spec; this package loads them and checks
// requests, results and offers against them.
package spec

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Version is the newest Tool Spec version this package reads. 1.1 added an
// optional "model" to every kind; 1.2 added video.speak and video.motion;
// 1.3 added music.repaint, music.layer, music.accompany and music details.
const Version = "1.3"

//go:embed v1
var files embed.FS

// Base is where the v1 schemas live by id.
const Base = "https://batiyao.com/spec/ai-engine/v1/"

// Kind is one tool kind as the index lists it.
type Kind struct {
	Kind      string `json:"kind"`
	Family    string `json:"family"`
	Reference bool   `json:"reference"`
	PriceUnit string `json:"price_unit"`
	Schema    string `json:"schema"`
}

// Spec is the loaded, compiled v1 spec.
type Spec struct {
	Version string
	kinds   map[string]Kind
	request map[string]*jsonschema.Schema
	result  *jsonschema.Schema
	offer   *jsonschema.Schema
	errSch  *jsonschema.Schema
}

// Load compiles every schema in v1.
func Load() (*Spec, error) {
	c := jsonschema.NewCompiler()
	err := fs.WalkDir(files, "v1", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") || strings.HasPrefix(path, "v1/samples/") {
			return err
		}
		raw, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return c.AddResource(Base+strings.TrimPrefix(path, "v1/"), doc)
	})
	if err != nil {
		return nil, err
	}
	var index struct {
		Spec  string `json:"spec"`
		Kinds []Kind `json:"kinds"`
	}
	raw, err := files.ReadFile("v1/index.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, err
	}
	s := &Spec{Version: index.Spec, kinds: map[string]Kind{}, request: map[string]*jsonschema.Schema{}}
	for _, k := range index.Kinds {
		sch, err := c.Compile(Base + k.Schema)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k.Kind, err)
		}
		s.kinds[k.Kind], s.request[k.Kind] = k, sch
	}
	for name, dst := range map[string]**jsonschema.Schema{"result.json": &s.result, "offer.json": &s.offer, "error.json": &s.errSch} {
		if *dst, err = c.Compile(Base + name); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return s, nil
}

// Kinds lists the tool kinds, sorted.
func (s *Spec) Kinds() []Kind {
	out := make([]Kind, 0, len(s.kinds))
	for _, k := range s.kinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// CheckRequest validates a request ({"kind", "spec", "inputs"}) against its kind.
func (s *Spec) CheckRequest(raw []byte) error {
	var head struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	sch, ok := s.request[head.Kind]
	if !ok {
		return fmt.Errorf("unknown tool kind %q", head.Kind)
	}
	return validate(sch, raw)
}

// CheckResult validates a result an instance returned.
func (s *Spec) CheckResult(raw []byte) error { return validate(s.result, raw) }

// CheckOffer validates an offer an instance publishes.
func (s *Spec) CheckOffer(raw []byte) error { return validate(s.offer, raw) }

// CheckError validates an error an instance returned.
func (s *Spec) CheckError(raw []byte) error { return validate(s.errSch, raw) }

func validate(sch *jsonschema.Schema, raw []byte) error {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return fmt.Errorf("not JSON: %w", err)
	}
	return sch.Validate(doc)
}
