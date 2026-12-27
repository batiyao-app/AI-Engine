package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/batiyao-app/AI-Engine/adapters/comfyui"
	"github.com/batiyao-app/AI-Engine/spec"
)

// parseComfyUI reads `add comfyui`'s flags into a mapping (checked when
// it is added).
func parseComfyUI(args []string) (*comfyui.Mapping, bool, error) {
	m := &comfyui.Mapping{URL: "http://127.0.0.1:8188", Frames: map[string]int{}}
	var label, workflow string
	live := true
	for len(args) > 0 {
		a := args[0]
		if a == "--no-try" {
			live, args = false, args[1:]
			continue
		}
		if len(args) < 2 || !strings.HasPrefix(a, "--") {
			return nil, false, fmt.Errorf("unknown argument %q", a)
		}
		v := args[1]
		args = args[2:]
		switch a {
		case "--label":
			label = v
		case "--url":
			m.URL = v
		case "--dir":
			m.Dir = v
		case "--workflow":
			workflow = v
		case "--kind":
			m.Kind = v
		case "--model":
			m.Model = v
		case "--output":
			m.Output = v
		case "--takes":
			m.Takes = append(m.Takes, v)
		case "--bind":
			target, from, ok := strings.Cut(v, "=")
			node, input, ok2 := strings.Cut(target, ".")
			if !ok || !ok2 {
				return nil, false, fmt.Errorf("--bind %q: give NODE.INPUT=VALUE, for example 6.text=prompt", v)
			}
			m.Bind = append(m.Bind, comfyui.Bind{Node: node, Input: input, From: from})
		case "--unlink":
			target, unless, ok := strings.Cut(v, ":")
			node, input, ok2 := strings.Cut(target, ".")
			if !ok || !ok2 {
				return nil, false, fmt.Errorf("--unlink %q: give NODE.INPUT:VALUE, for example 5.end_image:last_image", v)
			}
			m.Unlink = append(m.Unlink, comfyui.Unlink{Node: node, Input: input, Unless: unless})
		case "--frames":
			s, n, ok := strings.Cut(v, "=")
			count, err := strconv.Atoi(n)
			if !ok || err != nil {
				return nil, false, fmt.Errorf("--frames %q: give SECONDS=COUNT, for example 5=81", v)
			}
			m.Frames[s] = count
		case "--size":
			shape, wh, ok := strings.Cut(v, "=")
			w, h, ok2 := strings.Cut(wh, "x")
			wi, err1 := strconv.Atoi(w)
			hi, err2 := strconv.Atoi(h)
			if !ok || !ok2 || err1 != nil || err2 != nil {
				return nil, false, fmt.Errorf("--size %q: give SHAPE=WxH, for example 9:16=480x832", v)
			}
			if m.Sizes == nil {
				m.Sizes = map[string][2]int{}
			}
			m.Sizes[shape] = [2]int{wi, hi}
		case "--time":
			input, n, per := strings.Cut(v, "=")
			if !per {
				input, n = "", v
			}
			secs, err := strconv.ParseFloat(n, 64)
			if err != nil {
				return nil, false, fmt.Errorf("--time %q: give SECONDS, and INPUT=SECONDS for what grows with an input: --time 60 --time duration_s=12", v)
			}
			if m.Time == nil {
				m.Time = &spec.Time{}
			}
			if !per {
				m.Time.FixedS = secs
			} else {
				if m.Time.Per == nil {
					m.Time.Per = map[string]float64{}
				}
				m.Time.Per[input] = secs
			}
		case "--long-side":
			n, err := strconv.Atoi(v)
			if err != nil {
				return nil, false, fmt.Errorf("--long-side %q: give a number of pixels", v)
			}
			m.LongSide = n
		default:
			return nil, false, fmt.Errorf("unknown argument %q", a)
		}
	}
	name := comfyui.DefaultName
	if label != "" {
		name += "-" + label
	}
	m.Name = name
	if m.Dir != "" {
		if strings.HasPrefix(m.Dir, "~/") {
			home, _ := os.UserHomeDir()
			m.Dir = filepath.Join(home, m.Dir[2:])
		}
		m.Dir, _ = filepath.Abs(m.Dir)
	}
	if workflow == "" {
		return nil, false, errors.New("give the workflow: --workflow FILE (in ComfyUI: Workflow → Export (API))")
	}
	b, err := os.ReadFile(workflow)
	if err != nil {
		return nil, false, err
	}
	if !json.Valid(b) {
		return nil, false, fmt.Errorf("%s isn't JSON: export the workflow with Workflow → Export (API)", workflow)
	}
	m.Workflow = json.RawMessage(b)
	return m, live, nil
}
