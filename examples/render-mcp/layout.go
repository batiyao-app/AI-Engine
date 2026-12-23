package main

import (
	"math"
	"regexp"
	"strings"
	"unicode"
)

// The layout (batiyao-layout/1, spec/v1/layout.json), as far as drawing
// needs it. Batiyao sends only layouts that pass its checks.

type box struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type layoutDoc struct {
	Format string `json:"format"`
	Canvas struct {
		Width      int  `json:"width"`
		Height     int  `json:"height"`
		FPS        int  `json:"fps"`
		DurationMS *int `json:"duration_ms"`
		StillAtMS  *int `json:"still_at_ms"`
	} `json:"canvas"`
	Background *struct {
		File string `json:"file"`
		Type string `json:"type"`
	} `json:"background"`
	Music *struct {
		File      string   `json:"file"`
		Gain      *float64 `json:"gain"`
		FadeInMS  int      `json:"fade_in_ms"`
		FadeOutMS int      `json:"fade_out_ms"`
		StartMS   int      `json:"start_ms"`
		EndMS     *int     `json:"end_ms"`
	} `json:"music"`
	Layers []layer `json:"layers"`
}

type layer struct {
	Type        string `json:"type"`
	Box         box    `json:"box"`
	StartMS     int    `json:"start_ms"`
	LengthMS    *int   `json:"length_ms"`
	In          string `json:"in"`
	Out         string `json:"out"`
	WhenMissing string `json:"when_missing"`
	Source      *struct {
		Slot string `json:"slot"`
		Step string `json:"step"`
		File string `json:"file"`
	} `json:"source"`
	Cutout        string `json:"cutout"`
	Frame         string `json:"frame"`
	FallbackFrame string `json:"fallback_frame"`
	Border        *struct {
		WidthPX int    `json:"width_px"`
		Color   string `json:"color"`
	} `json:"border"`
	Replacement *struct {
		File string `json:"file"`
		Text string `json:"text"`
	} `json:"replacement"`
	Text      string `json:"text"`
	Font      string `json:"font"`
	MinPX     int    `json:"min_px"`
	MaxPX     int    `json:"max_px"`
	MaxLines  int    `json:"max_lines"`
	Align     string `json:"align"`
	Fit       string `json:"fit"`
	Color     string `json:"color"`
	PadTop    int    `json:"pad_top"`
	PadBottom int    `json:"pad_bottom"`
	Shadow    *struct {
		Color  string `json:"color"`
		BlurPX int    `json:"blur_px"`
		DX     int    `json:"dx"`
		DY     int    `json:"dy"`
	} `json:"shadow"`
}

// defaults fills in what the layout may leave out, as the apps read it.
func (l *layer) defaults() {
	if l.In == "" {
		l.In = "none"
	}
	if l.Out == "" {
		l.Out = "none"
	}
	if l.Cutout == "" {
		l.Cutout = "preferred"
	}
	if l.Frame == "" {
		l.Frame = "none"
	}
	if l.FallbackFrame == "" {
		l.FallbackFrame = "none"
	}
	if l.MinPX == 0 || l.MinPX > l.MaxPX {
		l.MinPX = min(max(l.MinPX, 0), l.MaxPX)
		if l.MinPX == 0 {
			l.MinPX = l.MaxPX
		}
	}
	if l.MaxLines == 0 {
		l.MaxLines = 2
	}
	if l.Align == "" {
		l.Align = "center"
	}
	if l.Fit == "" {
		l.Fit = "shrink"
	}
	if l.Color == "" {
		l.Color = "#FFFFFF"
	}
}

// endMS is when the layer goes off: start + length, or the canvas's end.
func (l layer) endMS(durationMS int) int {
	if l.LengthMS == nil {
		return durationMS
	}
	return min(l.StartMS+*l.LengthMS, durationMS)
}

// rect is the layer's box in canvas pixels.
func (l layer) rect(w, h int) (x, y, bw, bh float64) {
	return l.Box.X * float64(w), l.Box.Y * float64(h), l.Box.W * float64(w), l.Box.H * float64(h)
}

// rgba reads #RRGGBB or #RRGGBBAA.
func rgba(c string) (r, g, b int, a float64) {
	c = strings.TrimPrefix(c, "#")
	hex := func(s string) int {
		v := 0
		for _, ch := range s {
			v <<= 4
			switch {
			case ch >= '0' && ch <= '9':
				v |= int(ch - '0')
			case ch >= 'a' && ch <= 'f':
				v |= int(ch-'a') + 10
			case ch >= 'A' && ch <= 'F':
				v |= int(ch-'A') + 10
			}
		}
		return v
	}
	if len(c) < 6 {
		return 255, 255, 255, 1
	}
	r, g, b, a = hex(c[0:2]), hex(c[2:4]), hex(c[4:6]), 1
	if len(c) == 8 {
		a = float64(hex(c[6:8])) / 255
	}
	return
}

// ---------------------------------------------------------------------------
// Words: a text layer's {key}s filled in, as the apps do it.

var placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]{0,31})\}`)

// values are the person's words and the steps' text, by key.
type values struct {
	words map[string]string
}

// wordsFor is a key's words, or "" when missing (left out or empty).
func (v values) wordsFor(key string) string { return strings.TrimSpace(v.words[key]) }

// wordsOf is what a text layer draws, or "" when it draws nothing.
func wordsOf(l layer, v values) string {
	missing := false
	fill := func(text string) string {
		return placeholder.ReplaceAllStringFunc(text, func(m string) string {
			w := v.wordsFor(m[1 : len(m)-1])
			if w == "" {
				missing = true
			}
			return w
		})
	}
	filled := fill(l.Text)
	if !missing {
		return tidy(filled)
	}
	switch l.WhenMissing {
	case "hide":
		return ""
	case "replace":
		if l.Replacement == nil || l.Replacement.Text == "" {
			return ""
		}
		return tidy(fill(l.Replacement.Text))
	}
	return tidy(filled) // not said: what is left, without the gap
}

var (
	manySpaces  = regexp.MustCompile(`[ \t]{2,}`)
	spaceBefore = regexp.MustCompile(`\s+([,.!?।])`)
	leading     = regexp.MustCompile(`^[\s,.\-–—।]+`)
	trailing    = regexp.MustCompile(`[\s,\-–—]+$`)
)

// tidy drops what a missing word leaves behind: "Good morning, " is
// "Good morning".
func tidy(s string) string {
	t := manySpaces.ReplaceAllString(s, " ")
	t = spaceBefore.ReplaceAllString(t, "$1")
	t = leading.ReplaceAllString(t, "")
	t = trailing.ReplaceAllString(t, "")
	return strings.TrimSpace(t)
}

// graphemes splits words into letters as a reader sees them (a base and its
// marks; a consonant joined through a virama to the next), which is what a
// typewriter counts.
func graphemes(s string) []string {
	var out []string
	rs := []rune(s)
	for i := 0; i < len(rs); {
		j := i + 1
		for j < len(rs) {
			r, prev := rs[j], rs[j-1]
			switch {
			case unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me), r == 0x200D, r == 0x200C, r >= 0xFE00 && r <= 0xFE0F:
				j++
				continue
			case prev == 0x200D, isVirama(prev) && unicode.IsLetter(r):
				j++
				continue
			}
			break
		}
		out = append(out, string(rs[i:j]))
		i = j
	}
	return out
}

func isVirama(r rune) bool {
	switch r {
	case 0x094D, 0x09CD, 0x0A4D, 0x0ACD, 0x0B4D, 0x0BCD, 0x0C4D, 0x0CCD, 0x0D4D, 0x1039:
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Motion: how a layer comes on and goes off (README, Drawing a layout).

// inMS is how long an entrance takes on a layer on for lengthMS.
func inMS(in string, lengthMS int) int {
	switch in {
	case "none", "typewriter", "":
		return 0
	case "pop":
		return min(450, lengthMS/3)
	}
	return min(400, lengthMS/3)
}

// outMS is how long an exit takes.
func outMS(out string, lengthMS int) int {
	if out == "none" || out == "" {
		return 0
	}
	return min(300, lengthMS/3)
}

// typingMS is how long words of letters take to type themselves out.
func typingMS(letters, lengthMS int) int {
	wanted := letters * 55
	most := min(1800, int(math.Round(float64(lengthMS)*0.6)))
	const least = 400
	if wanted < least {
		return min(least, most)
	}
	return min(wanted, most)
}

// lettersAt is how many of letters show t ms in, typed over typing ms.
func lettersAt(letters, t, typing int) int {
	if letters <= 0 {
		return 0
	}
	if typing <= 0 || t >= typing {
		return letters
	}
	if t <= 0 {
		return 0
	}
	step := max(1, int(math.Ceil(float64(letters)/60)))
	raw := letters * t / typing
	return min(letters, raw/step*step)
}
