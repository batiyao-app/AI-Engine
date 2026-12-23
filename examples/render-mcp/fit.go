package main

import (
	"math"
	"strings"
)

// Fitting words to a box, as the apps do (README, Drawing a layout): the
// largest size from max_px down to min_px on one line, then on two, up to
// max_lines (or within max_lines first, with fit wrap); failing that,
// min_px on max_lines with the last line cut short with "…".
//
// Widths come from libass itself (measure in draw.go): each word is drawn
// alone once at refPX and its ink measured, so shaping (Devanagari
// conjuncts, Myanmar stacking) is the font's own. Widths scale with size.

const refPX = 48.0

// measured holds one font's word widths at refPX.
type measured struct {
	width map[string]float64
	space float64
}

func (m *measured) w(word string, size float64) float64 { return m.width[word] * size / refPX }

// lineWidth is a line's width at size: its words and the spaces between.
func (m *measured) lineWidth(words []string, size float64) float64 {
	if len(words) == 0 {
		return 0
	}
	w := m.space * size / refPX * float64(len(words)-1)
	for _, x := range words {
		w += m.w(x, size)
	}
	return w
}

// fitted is a text layer's words laid out in its box.
type fitted struct {
	size       float64
	lines      []string
	lineH      float64
	top        float64 // the first line's top, from the box's top
	overflowed bool
}

// paragraphs are the words of each line the person broke themselves.
func paragraphs(text string) [][]string {
	var out [][]string
	for _, p := range strings.Split(text, "\n") {
		out = append(out, strings.Fields(p))
	}
	return out
}

// tokens are the words measure draws for text.
func tokens(text string) []string {
	var out []string
	for _, p := range paragraphs(text) {
		out = append(out, p...)
	}
	return append(out, "…")
}

// wrap lays text at size into lines no wider than width, breaking at
// spaces; tooWide says a word alone is wider than a line.
func wrap(m *measured, text string, size, width float64) (lines [][]string, tooWide bool) {
	for _, p := range paragraphs(text) {
		var cur []string
		for _, word := range p {
			if m.w(word, size) > width+0.5 {
				tooWide = true
			}
			if len(cur) > 0 && m.lineWidth(append(cur[:len(cur):len(cur)], word), size) > width+0.5 {
				lines = append(lines, cur)
				cur = nil
			}
			cur = append(cur, word)
		}
		lines = append(lines, cur)
	}
	return lines, tooWide
}

func fitWords(l layer, text string, f *fontInfo, m *measured, width, height float64) fitted {
	room := math.Max(1, height-float64(l.PadTop)-float64(l.PadBottom))
	fits := func(size float64, lines int) bool {
		ls, tooWide := wrap(m, text, size, width)
		return !tooWide && len(ls) <= lines && float64(len(ls))*f.lineHeight(size) <= room+0.5
	}
	largest := func(lines int, lo, hi float64) (float64, bool) {
		if fits(hi, lines) {
			return hi, true
		}
		if !fits(lo, lines) {
			return 0, false
		}
		good, a, b := lo, lo, hi
		for i := 0; i < 12 && b-a > 0.25; i++ {
			mid := (a + b) / 2
			if fits(mid, lines) {
				good, a = mid, mid
			} else {
				b = mid
			}
		}
		return good, true
	}
	lo, hi := float64(l.MinPX), float64(l.MaxPX)
	size, ok := 0.0, false
	if l.Fit == "wrap" {
		size, ok = largest(l.MaxLines, lo, hi)
	} else {
		size, ok = largest(1, lo, hi)
		for lines := 2; !ok && lines <= l.MaxLines; lines++ {
			size, ok = largest(lines, lo, hi)
		}
	}
	out := fitted{size: size}
	if !ok {
		out.size, out.overflowed = lo, true
	}
	ls, _ := wrap(m, text, out.size, width)
	if out.overflowed {
		ls = cutShort(m, ls, out.size, width, l.MaxLines)
	}
	for _, words := range ls {
		out.lines = append(out.lines, strings.Join(words, " "))
	}
	out.lineH = f.lineHeight(out.size)
	block := out.lineH * float64(len(out.lines))
	out.top = float64(l.PadTop) + math.Min(math.Max((room-block)/2, 0), room)
	return out
}

// cutShort keeps maxLines lines, breaking words wider than a line, and ends
// the last with "…" where words were left out or it is too wide. A part of
// a word is taken as wide as its share of the word's letters.
func cutShort(m *measured, lines [][]string, size, width float64, maxLines int) [][]string {
	var out [][]string
	for _, words := range lines {
		var cur []string
		for _, word := range words {
			for m.w(word, size) > width+0.5 && len(graphemes(word)) > 1 {
				g := graphemes(word)
				keep := max(1, int(float64(len(g))*width/m.w(word, size)))
				head := strings.Join(g[:keep], "")
				m.width[head] = m.width[word] * float64(keep) / float64(len(g))
				rest := strings.Join(g[keep:], "")
				m.width[rest] = m.width[word] - m.width[head]
				if len(cur) > 0 {
					out = append(out, cur)
				}
				out, cur, word = append(out, []string{head}), nil, rest
			}
			if len(cur) > 0 && m.lineWidth(append(cur[:len(cur):len(cur)], word), size) > width+0.5 {
				out = append(out, cur)
				cur = nil
			}
			cur = append(cur, word)
		}
		out = append(out, cur)
	}
	if len(out) <= maxLines && !wider(m, out, size, width) {
		return out
	}
	if len(out) > maxLines {
		out = out[:maxLines]
	}
	last := strings.Join(out[len(out)-1], " ")
	g := graphemes(last)
	full := m.lineWidth(out[len(out)-1], size)
	for n := len(g); n > 0; n-- {
		part := strings.TrimRight(strings.Join(g[:n], ""), " ")
		w := full*float64(n)/float64(len(g)) + m.w("…", size)
		if w <= width+0.5 || n == 1 {
			m.width[part+"…"] = (full*float64(n)/float64(len(g)) + m.w("…", size)) * refPX / size
			out[len(out)-1] = []string{part + "…"}
			break
		}
	}
	return out
}

func wider(m *measured, lines [][]string, size, width float64) bool {
	for _, l := range lines {
		if m.lineWidth(l, size) > width+0.5 {
			return true
		}
	}
	return false
}
