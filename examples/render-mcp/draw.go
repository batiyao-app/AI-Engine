package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Drawing with ffmpeg and libass, the way the apps' export does it: each
// layer drawn on its own as a picture of its box (a little larger, for a
// pop's overshoot and a shadow), then laid over the background where its
// box is, coming on and going off as the layout says. People's words reach
// ffmpeg only inside ASS files, never on a command line.

// job is one call, ready to draw: every file on disk in its own folder.
type job struct {
	cfg      *config
	dir      string
	lay      layoutDoc
	files    map[string]string // the layout's files, by name
	media    map[string]string // a slot's or step's picture or video, by key
	fonts    map[string]*fontInfo
	fontsDir string
	vals     values
	output   string
}

// piece is one layer, drawn.
type piece struct {
	l          layer
	kind       string // png, seq (a typewriter's frames), video
	path       string
	stillPath  string // png: the layer fully on (for the picture version)
	x, y       int    // where its picture's top left goes on the canvas
	w, h       int    // its picture's size
	start, end int    // ms
}

func (j *job) canvas() (w, h, fps, dur int) {
	c := j.lay.Canvas
	w, h, fps = c.Width, c.Height, c.FPS
	if fps == 0 {
		fps = 30
	}
	if c.DurationMS != nil {
		dur = *c.DurationMS
	}
	return
}

func secs(ms int) string   { return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) }
func num(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }

// ff runs ffmpeg with the given arguments and a filter graph read from a
// file, so no graph text ever goes on the command line.
func (j *job) ff(ctx context.Context, name, graph string, args ...string) error {
	full := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-y"}
	if graph != "" {
		p := filepath.Join(j.dir, name+".graph")
		if err := os.WriteFile(p, []byte(graph), 0o600); err != nil {
			return err
		}
		// Inputs come first; the graph goes before the outputs.
		split := len(args)
		for i, a := range args {
			if a == "--graph-here--" {
				split = i
			}
		}
		full = append(full, args[:split]...)
		full = append(full, "-filter_complex_script", p)
		if split < len(args) {
			full = append(full, args[split+1:]...)
		}
	} else {
		full = append(full, args...)
	}
	res, err := run(ctx, j.cfg.ffmpeg, full...)
	if e := ctxErr(ctx); e != nil {
		return e
	}
	if err != nil {
		return fmt.Errorf("ffmpeg (%s): %v: %s", name, err, tail(res.stderr))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Words: measured, then drawn by libass into masks coloured afterwards.

var (
	bboxRe = regexp.MustCompile(`n:\s*(\d+) .*?x1:(-?\d+) x2:(-?\d+) y1:(-?\d+) y2:(-?\d+)`)
)

var assEscaper = strings.NewReplacer(
	`\`, "\\\u2060", // a word joiner after each backslash: no \N, \h or \t from people's words
	`{`, `\{`, // libass's escapes for literal braces: no override blocks
	`}`, `\}`,
	"\n", " ",
)

func assText(s string) string { return assEscaper.Replace(s) }

// assHead begins every script, the measuring one too. libass leaves a
// font's kerning off unless the script turns it on; HarfBuzz on the phones
// kerns, so it is on here (a var only so a test can compare).
var assHead = "[Script Info]\nScriptType: v4.00+\nPlayResX: %d\nPlayResY: %d\nWrapStyle: 2\nScaledBorderAndShadow: yes\nKerning: yes\nYCbCr Matrix: None\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n"

// assTime is a frame's span as ASS times (centiseconds): the event shows on
// frame k of a stream at fps, and on no other.
func assTime(k, fps int) (string, string) {
	c := func(cs int) string {
		return fmt.Sprintf("%d:%02d:%02d.%02d", cs/360000, cs/6000%60, cs/100%60, cs%100)
	}
	return c(k * 100 / fps), c((k + 1) * 100 / fps)
}

// assStyle is a style drawing white (a mask) in font f at an em of size px.
// It names the font by its full name: libass finds a TrueType font by its
// family or full name, and by its PostScript name only if it is CFF.
func assStyle(name string, f *fontInfo, size float64) string {
	return fmt.Sprintf("Style: %s,%s,%s,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,7,0,0,0,1\n", name, f.fullName, num(f.assSize(size)))
}

// fontSelectRe is libass's report of the font it chose for a style's font
// (at -loglevel verbose): "fontselect: (name, weight, italic) -> path,
// index, PostScript name". For a font from fontsdir the path is its name.
var fontSelectRe = regexp.MustCompile(`(?m)fontselect: \((.*), (\d+), (\d+)\) -> (.*), (-?\d+), ([^,\r\n]*)$`)

// checkFontSelect says whether libass drew each font with the file that was
// sent, as its log shows: a name it couldn't find falls back to a system
// font (Helvetica, DejaVu Sans) without an error, and every size and line
// is then measured in the wrong font.
func checkFontSelect(log string, fonts []*fontInfo, fontsDir string) error {
	got := map[string][]string{}
	for _, m := range fontSelectRe.FindAllStringSubmatch(log, -1) {
		got[m[1]] = append(got[m[1]], m[4]+"|"+m[5]+"|"+m[6])
	}
	for _, f := range fonts {
		ok, seen := false, ""
		for _, g := range got[f.fullName] {
			p := strings.SplitN(g, "|", 3)
			if seen == "" {
				seen = p[0] + " (" + p[2] + ")"
			}
			if p[2] == f.psName && p[1] != "-1" && (!filepath.IsAbs(p[0]) || strings.HasPrefix(p[0], fontsDir)) {
				ok = true
			}
		}
		switch {
		case ok:
		case seen == "":
			return fmt.Errorf("libass didn't say which font it drew %s (%q) with", f.id, f.fullName)
		default:
			return fmt.Errorf("libass drew %s (%q) with %s, not the font that was sent", f.id, f.fullName, seen)
		}
	}
	return nil
}

func (j *job) assFilter(path string) string {
	return "ass=filename=" + path + ":fontsdir=" + j.fontsDir + ":shaping=complex"
}

// measure draws every word of every text layer alone, once, at refPX, and
// gives each font's widths.
func (j *job) measure(ctx context.Context, texts map[string][]string) (map[string]*measured, error) {
	type item struct{ font, word string }
	var items []item
	var b strings.Builder
	const cw, ch = 6000, 240
	fmt.Fprintf(&b, assHead, cw, ch)
	fonts := sortedKeys(texts)
	for i, id := range fonts {
		b.WriteString(assStyle(fmt.Sprintf("F%d", i), j.fonts[id], refPX))
	}
	b.WriteString("\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	for i, id := range fonts {
		seen := map[string]bool{}
		words := texts[id]
		c := "x"
		if len(words) > 0 {
			if g := graphemes(words[0]); len(g) > 0 {
				c = g[0]
			}
		}
		for _, w := range append([]string{c + c, c + " " + c}, words...) {
			if seen[w] {
				continue
			}
			seen[w] = true
			items = append(items, item{id, w})
			s, e := assTime(len(items)-1, 25)
			fmt.Fprintf(&b, "Dialogue: 0,%s,%s,F%d,,0,0,0,,{\\an7\\pos(40,40)}%s\n", s, e, i, assText(w))
		}
	}
	path := filepath.Join(j.dir, "measure.ass")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	res, err := run(ctx, j.cfg.ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "verbose",
		"-f", "lavfi", "-i", fmt.Sprintf("color=c=black:s=%dx%d:r=25:d=%s", cw, ch, num(float64(len(items))/25+0.04)),
		"-vf", j.assFilter(path)+",bbox=min_val=16", "-frames:v", strconv.Itoa(len(items)), "-f", "null", "-")
	if e := ctxErr(ctx); e != nil {
		return nil, e
	}
	if err != nil {
		return nil, fmt.Errorf("measuring words: %v: %s", err, tail(res.stderr))
	}
	var used []*fontInfo
	for _, id := range fonts {
		used = append(used, j.fonts[id])
	}
	if err := checkFontSelect(string(res.stderr), used, j.fontsDir); err != nil {
		return nil, err
	}
	widths := map[int]float64{}
	for _, m := range bboxRe.FindAllStringSubmatch(string(res.stderr), -1) {
		n, _ := strconv.Atoi(m[1])
		x1, _ := strconv.Atoi(m[2])
		x2, _ := strconv.Atoi(m[3])
		widths[n] = float64(x2 - x1 + 1)
	}
	out := map[string]*measured{}
	for i, it := range items {
		m := out[it.font]
		if m == nil {
			m = &measured{width: map[string]float64{}}
			out[it.font] = m
		}
		m.width[it.word] = widths[i]
	}
	for _, m := range out {
		for w, x := range m.width {
			if strings.Contains(w, " ") && len(graphemes(w)) == 3 {
				m.space = math.Max(0, x-m.width[strings.ReplaceAll(w, " ", "")])
			}
		}
	}
	return out, nil
}

// textPiece draws a text layer's words: one picture, and for a typewriter
// one picture a frame while it types.
func (j *job) textPiece(ctx context.Context, idx int, l layer, words string, m *measured, p *piece) error {
	w, h, fps, _ := j.canvas()
	f := j.fonts[l.Font]
	_, _, bw, bh := l.rect(w, h)
	fit := fitWords(l, words, f, m, bw, bh)
	pad := 4
	if l.Shadow != nil {
		pad += 3*l.Shadow.BlurPX + max(abs(l.Shadow.DX), abs(l.Shadow.DY))
	}
	margin := int(math.Ceil(0.06*math.Max(bw, bh))) + pad
	p.w, p.h = int(math.Round(bw))+2*margin, int(math.Round(bh))+2*margin
	frames := 1
	typing := 0
	var total int
	if l.In == "typewriter" && j.output == "video" {
		total = len(graphemes(strings.Join(fit.lines, " ")))
		typing = typingMS(total, p.end-p.start)
		frames = int(math.Ceil(float64(typing)*float64(fps)/1000)) + 1
	}
	// The lines: top of each at its line's top, moved so libass's baseline
	// lands where the apps put it.
	x := float64(margin)
	an := map[string]int{"start": 7, "center": 8, "end": 9}[l.Align]
	switch l.Align {
	case "center":
		x += bw / 2
	case "end":
		x += bw
	}
	doc := func(shadow bool) string {
		var b strings.Builder
		fmt.Fprintf(&b, assHead, p.w, p.h)
		b.WriteString(assStyle("T", f, fit.size))
		b.WriteString("\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
		dx, dy, blur := 0.0, 0.0, ""
		if shadow {
			dx, dy = float64(l.Shadow.DX), float64(l.Shadow.DY)
			if l.Shadow.BlurPX > 0 {
				blur = `\blur` + num(0.57735*float64(l.Shadow.BlurPX)+0.5)
			}
		}
		for k := 0; k < frames; k++ {
			shown := -1
			if frames > 1 {
				shown = lettersAt(total, int(math.Round(float64(k)*1000/float64(fps))), typing)
			}
			s, e := assTime(k, fps)
			offset := 0
			for i, line := range fit.lines {
				g := graphemes(line)
				text := assText(line)
				if shown >= 0 {
					n := min(max(shown-offset, 0), len(g))
					text = assText(strings.Join(g[:n], "")) + `{\alpha&HFF&}` + assText(strings.Join(g[n:], ""))
				}
				offset += len(g) + 1
				top := float64(margin) + fit.top + float64(i)*fit.lineH + f.ascent(fit.size) - f.assAscent(fit.size)
				fmt.Fprintf(&b, "Dialogue: 0,%s,%s,T,,0,0,0,,{\\an%d\\pos(%s,%s)%s}%s\n", s, e, an, num(x+dx), num(top+dy), blur, text)
			}
		}
		return b.String()
	}
	textASS := filepath.Join(j.dir, fmt.Sprintf("l%d.ass", idx))
	if err := os.WriteFile(textASS, []byte(doc(false)), 0o600); err != nil {
		return err
	}
	tr, tg, tb, ta := rgba(l.Color)
	// The mask is the words drawn white on black in RGB, and its green
	// plane taken as is: turned into gray instead, black can come out as
	// 16 (ffmpeg 4.4), a faint box of the words' colour over the whole piece.
	src := fmt.Sprintf("color=c=black:s=%dx%d:r=%d:d=%s,format=rgb24", p.w, p.h, fps, num(float64(frames)/float64(fps)+0.04))
	g := fmt.Sprintf("%s,%s,format=gbrp,extractplanes=g[tm];color=c=0x%02X%02X%02X:s=%dx%d:r=%d:d=%s,format=rgba[tc];[tc][tm]alphamerge,colorchannelmixer=aa=%s[t]",
		src, j.assFilter(textASS), tr, tg, tb, p.w, p.h, fps, num(float64(frames)/float64(fps)+0.04), num(ta))
	last := "[t]"
	if l.Shadow != nil {
		shadowASS := filepath.Join(j.dir, fmt.Sprintf("l%d-shadow.ass", idx))
		if err := os.WriteFile(shadowASS, []byte(doc(true)), 0o600); err != nil {
			return err
		}
		sr, sg, sb, sa := rgba(l.Shadow.Color)
		g += fmt.Sprintf(";%s,%s,format=gbrp,extractplanes=g[sm];color=c=0x%02X%02X%02X:s=%dx%d:r=%d:d=%s,format=rgba[sc];[sc][sm]alphamerge,colorchannelmixer=aa=%s[s];[s][t]overlay=format=auto,format=rgba[st]",
			src, j.assFilter(shadowASS), sr, sg, sb, p.w, p.h, fps, num(float64(frames)/float64(fps)+0.04), num(sa))
		last = "[st]"
	}
	out := filepath.Join(j.dir, fmt.Sprintf("l%d.png", idx))
	if frames > 1 {
		p.kind, p.path = "seq", filepath.Join(j.dir, fmt.Sprintf("l%d-%%04d.png", idx))
		if err := j.ff(ctx, fmt.Sprintf("l%d", idx), g, "--graph-here--", "-map", last, "-frames:v", strconv.Itoa(frames), "-start_number", "0", p.path); err != nil {
			return err
		}
		p.stillPath = fmt.Sprintf(p.path, frames-1)
		return nil
	}
	if err := j.ff(ctx, fmt.Sprintf("l%d", idx), g, "--graph-here--", "-map", last, "-frames:v", "1", out); err != nil {
		return err
	}
	p.kind, p.path, p.stillPath = "png", out, out
	return nil
}

// ---------------------------------------------------------------------------
// Photos and pictures.

// shapeExpr is the signed distance (pixels, negative inside) from a pixel
// to the edge of frame over an aw by ah picture, as a geq expression.
func shapeExpr(frame string, aw, ah, radius float64) string {
	cx, cy := num(aw/2), num(ah/2)
	switch frame {
	case "circle":
		return fmt.Sprintf("(hypot(X+0.5-%s,Y+0.5-%s)-%s)", cx, cy, num(aw/2))
	case "rounded":
		qx := fmt.Sprintf("(abs(X+0.5-%s)-%s)", cx, num(aw/2-radius))
		qy := fmt.Sprintf("(abs(Y+0.5-%s)-%s)", cy, num(ah/2-radius))
		return fmt.Sprintf("(hypot(max(%s,0),max(%s,0))+min(max(%s,%s),0)-%s)", qx, qy, qx, qy, num(radius))
	}
	return fmt.Sprintf("max(abs(X+0.5-%s)-%s,abs(Y+0.5-%s)-%s)", cx, num(aw/2), cy, num(ah/2))
}

// photoPiece draws a photo in its frame: cropped to cover the frame with
// its focus 40% down, the frame's shape cut out, and its border inside the
// edge. (No cut-outs here: a cut-out photo uses its fallback_frame.)
func (j *job) photoPiece(ctx context.Context, idx int, l layer, src, frame string, p *piece) error {
	w, h, _, _ := j.canvas()
	_, _, bw, bh := l.rect(w, h)
	margin := int(math.Ceil(0.06*math.Max(bw, bh))) + 2
	p.w, p.h = int(math.Round(bw))+2*margin, int(math.Round(bh))+2*margin
	aw, ah := bw, bh
	if frame == "circle" {
		aw = math.Min(bw, bh)
		ah = aw
	}
	awI, ahI := max(2, int(math.Round(aw))), max(2, int(math.Round(ah)))
	d := shapeExpr(frame, float64(awI), float64(ahI), 0.12*math.Min(bw, bh))
	cover := fmt.Sprintf("clip(0.5-%s,0,1)", d)
	rgb := func(ch string, v int) string { return fmt.Sprintf("%s(X,Y)", ch) }
	exprs := [3]string{rgb("r", 0), rgb("g", 0), rgb("b", 0)}
	if l.Border != nil && l.Border.WidthPX > 0 {
		br, bg, bb, ba := rgba(l.Border.Color)
		ring := fmt.Sprintf("(%s*clip(%s+%d+0.5,0,1)*%s)", cover, d, l.Border.WidthPX, num(ba))
		for i, c := range []struct {
			ch string
			v  int
		}{{"r", br}, {"g", bg}, {"b", bb}} {
			exprs[i] = fmt.Sprintf("%s(X,Y)*(1-%s)+%d*%s", c.ch, ring, c.v, ring)
		}
	}
	g := fmt.Sprintf("[0:v]scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d:(iw-%d)/2:(ih-%d)*0.4,format=rgba,geq=r='%s':g='%s':b='%s':a='alpha(X,Y)*%s',pad=%d:%d:%d:%d:color=black@0[p]",
		awI, ahI, awI, ahI, awI, ahI, exprs[0], exprs[1], exprs[2], cover,
		p.w, p.h, margin+int(math.Round((bw-float64(awI))/2)), margin+int(math.Round((bh-float64(ahI))/2)))
	out := filepath.Join(j.dir, fmt.Sprintf("l%d.png", idx))
	if err := j.ff(ctx, fmt.Sprintf("l%d", idx), g, "-i", src, "--graph-here--", "-map", "[p]", "-frames:v", "1", out); err != nil {
		return err
	}
	p.kind, p.path, p.stillPath = "png", out, out
	return nil
}

// containFilter fits a picture or video whole within the box, centred, on
// the piece's see-through picture.
func containFilter(bw, bh float64, pw, ph int) string {
	return fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease,format=rgba,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black@0",
		max(2, int(math.Round(bw))), max(2, int(math.Round(bh))), pw, ph)
}

// picturePiece draws a picture whole within its box, centred.
func (j *job) picturePiece(ctx context.Context, idx int, l layer, src string, p *piece) error {
	w, h, _, _ := j.canvas()
	_, _, bw, bh := l.rect(w, h)
	margin := int(math.Ceil(0.06*math.Max(bw, bh))) + 2
	p.w, p.h = int(math.Round(bw))+2*margin, int(math.Round(bh))+2*margin
	out := filepath.Join(j.dir, fmt.Sprintf("l%d.png", idx))
	if err := j.ff(ctx, fmt.Sprintf("l%d", idx), "[0:v]"+containFilter(bw, bh, p.w, p.h)+"[p]", "-i", src, "--graph-here--", "-map", "[p]", "-frames:v", "1", out); err != nil {
		return err
	}
	p.kind, p.path, p.stillPath = "png", out, out
	return nil
}

// ---------------------------------------------------------------------------
// Motion, as ffmpeg expressions of t (canvas seconds).

// motion gives the alpha (and pop's scale) of a layer over time, for geq,
// and when geq needs to run: only while it comes on or goes off.
func motion(l layer, start, end int) (alpha, scale, enable string) {
	length := end - start
	in, out := inMS(l.In, length), outMS(l.Out, length)
	if l.In == "typewriter" {
		in = 0
	}
	if in == 0 && out == 0 {
		return "", "", ""
	}
	s, e := float64(start)/1000, float64(end)/1000
	p := fmt.Sprintf("clip((T-%s)/%s,0,1)", num(s), num(math.Max(float64(in)/1000, 0.001)))
	q := fmt.Sprintf("clip(1-(%s-T)/%s,0,1)", num(e), num(math.Max(float64(out)/1000, 0.001)))
	aIn := "1"
	switch l.In {
	case "fade", "slide_up":
		aIn = fmt.Sprintf("(1-pow(1-%s,2))", p)
	case "pop":
		aIn = fmt.Sprintf("min(1,2.5*%s)", p)
		scale = fmt.Sprintf("if(lt(T,%s),0.6+0.4*(1+2.70158*pow(%s-1,3)+1.70158*pow(%s-1,2)),1)", num(s+float64(in)/1000), p, p)
	}
	aOut := "1"
	if out > 0 {
		aOut = fmt.Sprintf("(1-pow(%s,2))", q)
	}
	alpha = fmt.Sprintf("if(lt(T,%s),%s,if(gt(T,%s),%s,1))", num(s+float64(in)/1000), aIn, num(e-float64(out)/1000), aOut)
	// Only the frames that move are worked out pixel by pixel: geq is
	// slow, and between the entrance and the exit (and before the layer
	// comes on, when it isn't shown) the picture passes through as it is.
	var parts []string
	if in > 0 {
		parts = append(parts, fmt.Sprintf("between(t,%s,%s)", num(s), num(s+float64(in)/1000)))
	}
	if out > 0 {
		parts = append(parts, fmt.Sprintf("between(t,%s,%s)", num(e-float64(out)/1000), num(e)))
	}
	return alpha, scale, strings.Join(parts, "+")
}

// slideY is a slide_up's position over time, for overlay.
func slideY(l layer, y0, canvasH, start, end int) string {
	in := inMS(l.In, end-start)
	if l.In != "slide_up" || in == 0 {
		return strconv.Itoa(y0)
	}
	return fmt.Sprintf("%d+%s*pow(1-clip((t-%s)/%s,0,1),3)", y0, num(0.06*float64(canvasH)), num(float64(start)/1000), num(float64(in)/1000))
}

// ---------------------------------------------------------------------------
// The whole: background, layers, music.

func (j *job) draw(ctx context.Context) ([]byte, string, error) {
	w, h, fps, dur := j.canvas()
	video := j.output == "video" && dur > 0
	// The words of every text layer, measured once.
	texts := map[string][]string{}
	words := map[int]string{}
	for i := range j.lay.Layers {
		l := &j.lay.Layers[i]
		l.defaults()
		if l.Type != "text" {
			continue
		}
		if s := wordsOf(*l, j.vals); s != "" && j.fonts[l.Font] != nil {
			words[i] = s
			texts[l.Font] = append(texts[l.Font], tokens(s)...)
		}
	}
	var widths map[string]*measured
	if len(texts) > 0 {
		var err error
		if widths, err = j.measure(ctx, texts); err != nil {
			return nil, "", err
		}
	}
	end := dur
	if !video {
		end = 1 << 30
	}
	var pieces []piece
	for i, l := range j.lay.Layers {
		p := piece{l: l, start: l.StartMS, end: l.endMS(end)}
		if video && p.end-p.start <= 0 {
			continue
		}
		bx, by, _, _ := l.rect(w, h)
		var err error
		switch l.Type {
		case "text":
			s, ok := words[i]
			if !ok {
				continue
			}
			err = j.textPiece(ctx, i, l, s, widths[l.Font], &p)
		case "photo":
			src, frame := j.source(l), l.Frame
			if l.Cutout == "preferred" {
				frame = l.FallbackFrame
			}
			if src == "" {
				if l.WhenMissing != "replace" || l.Replacement == nil || j.files[l.Replacement.File] == "" {
					continue
				}
				src, frame = j.files[l.Replacement.File], l.FallbackFrame
			}
			err = j.photoPiece(ctx, i, l, src, frame, &p)
		case "picture", "video":
			src := j.source(l)
			if src == "" && l.Replacement != nil {
				src = j.files[l.Replacement.File]
			}
			if src == "" {
				continue
			}
			if l.Type == "video" || isVideo(src) {
				if !video {
					continue // the picture version draws no video layer
				}
				_, _, bw, bh := l.rect(w, h)
				margin := int(math.Ceil(0.06*math.Max(bw, bh))) + 2
				p.w, p.h = int(math.Round(bw))+2*margin, int(math.Round(bh))+2*margin
				p.kind, p.path = "video", src
				break
			}
			err = j.picturePiece(ctx, i, l, src, &p)
		default:
			continue
		}
		if err != nil {
			return nil, "", err
		}
		p.x, p.y = int(math.Round(bx))-(p.w-int(math.Round(l.Box.W*float64(w))))/2, int(math.Round(by))-(p.h-int(math.Round(l.Box.H*float64(h))))/2
		pieces = append(pieces, p)
	}

	var args []string
	var g strings.Builder
	n := 0
	input := func(a ...string) int {
		args = append(args, a...)
		n++
		return n - 1
	}
	// The background, covering the canvas.
	cover := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,setsar=1", w, h, w, h)
	bg := ""
	if j.lay.Background != nil {
		bg = j.files[j.lay.Background.File]
	}
	still := 0
	if j.lay.Canvas.StillAtMS != nil {
		still = *j.lay.Canvas.StillAtMS
	}
	length := secs(max(dur, 1000))
	switch {
	case bg == "":
		k := input("-f", "lavfi", "-i", fmt.Sprintf("color=c=white:s=%dx%d:r=%d:d=%s", w, h, fps, length))
		fmt.Fprintf(&g, "[%d:v]format=rgba[b0]", k)
	case isVideo(bg):
		k := input("-i", bg)
		fmt.Fprintf(&g, "[%d:v]%s,tpad=stop_mode=clone:stop_duration=%s,fps=%d,trim=duration=%s,setpts=PTS-STARTPTS,format=rgba[b0]", k, cover, length, fps, length)
		if !video {
			g.Reset()
			fmt.Fprintf(&g, "[%d:v]%s,tpad=stop_mode=clone:stop_duration=%s,fps=%d,trim=start=%s,setpts=PTS-STARTPTS,format=rgba[b0]", k, cover, length, fps, secs(still))
		}
	default:
		k := input("-loop", "1", "-framerate", strconv.Itoa(fps), "-t", length, "-i", bg)
		fmt.Fprintf(&g, "[%d:v]%s,format=rgba[b0]", k, cover)
	}
	cur := "[b0]"
	for i, p := range pieces {
		var k int
		chain := ""
		switch {
		case !video:
			k = input("-i", p.stillPath)
			chain = "format=rgba"
		case p.kind == "png":
			k = input("-loop", "1", "-framerate", strconv.Itoa(fps), "-t", length, "-i", p.path)
			chain = "format=rgba"
		case p.kind == "seq":
			k = input("-framerate", strconv.Itoa(fps), "-start_number", "0", "-i", p.path)
			chain = fmt.Sprintf("format=rgba,tpad=start_duration=%s:color=black@0:stop_mode=clone:stop_duration=%s", secs(p.start), length)
		case p.kind == "video":
			k = input("-i", p.path)
			_, _, bw, bh := p.l.rect(w, h)
			chain = fmt.Sprintf("%s,tpad=start_duration=%s:color=black@0:stop_mode=clone:stop_duration=%s,fps=%d", containFilter(bw, bh, p.w, p.h), secs(p.start), length, fps)
		}
		x, y := strconv.Itoa(p.x), strconv.Itoa(p.y)
		enable := ""
		if video {
			alpha, scale, when := motion(p.l, p.start, p.end)
			if alpha != "" {
				sx, sy := "X", "Y"
				if scale != "" {
					cx, cy := num(float64(p.w)/2), num(float64(p.h)/2)
					sx = fmt.Sprintf("(%s+(X-%s)/(%s))", cx, cx, scale)
					sy = fmt.Sprintf("(%s+(Y-%s)/(%s))", cy, cy, scale)
				}
				chain += fmt.Sprintf(",geq=r='r(%s,%s)':g='g(%s,%s)':b='b(%s,%s)':a='alpha(%s,%s)*(%s)':enable='%s'", sx, sy, sx, sy, sx, sy, sx, sy, alpha, when)
			}
			y = slideY(p.l, p.y, h, p.start, p.end)
			enable = fmt.Sprintf(":enable='gte(t,%s)*lt(t,%s)'", secs(p.start), secs(p.end))
		}
		fmt.Fprintf(&g, ";[%d:v]%s[p%d];%s[p%d]overlay=x=%s:y='%s':format=auto:eof_action=pass%s[b%d]", k, chain, i, cur, i, x, y, enable, i+1)
		cur = fmt.Sprintf("[b%d]", i+1)
	}
	out := filepath.Join(j.dir, "result.jpg")
	if !video {
		fmt.Fprintf(&g, ";%sformat=yuvj420p[v]", cur)
		if err := j.ff(ctx, "picture", g.String(), append(args, "--graph-here--", "-map", "[v]", "-frames:v", "1", "-q:v", "2", out)...); err != nil {
			return nil, "", err
		}
		data, err := os.ReadFile(out)
		return data, "image/jpeg", err
	}
	fmt.Fprintf(&g, ";%strim=duration=%s,setpts=PTS-STARTPTS,format=yuv420p[v]", cur, length)
	maps := []string{"-map", "[v]"}
	audio := []string{"-an"}
	if m := j.lay.Music; m != nil && j.files[m.File] != "" {
		from := m.StartMS
		to := from + dur
		if m.EndMS != nil && *m.EndMS < to {
			to = *m.EndMS
		}
		seg := max(to-from, 1)
		k := input("-ss", secs(from), "-t", secs(seg), "-i", j.files[m.File])
		gain := 1.0
		if m.Gain != nil {
			gain = *m.Gain
		}
		fmt.Fprintf(&g, ";[%d:a]aformat=sample_rates=44100:channel_layouts=stereo,volume=%s", k, num(gain))
		if m.FadeInMS > 0 {
			fmt.Fprintf(&g, ",afade=t=in:st=0:d=%s", secs(min(m.FadeInMS, seg)))
		}
		if m.FadeOutMS > 0 {
			fo := min(m.FadeOutMS, seg)
			fmt.Fprintf(&g, ",afade=t=out:st=%s:d=%s", secs(seg-fo), secs(fo))
		}
		fmt.Fprintf(&g, ",apad,atrim=duration=%s[a]", length)
		maps = append(maps, "-map", "[a]")
		audio = []string{"-c:a", "aac", "-b:a", "128k", "-ar", "44100"}
	}
	outV := filepath.Join(j.dir, "result.mp4")
	enc := []string{"-c:v", j.cfg.encoder, "-pix_fmt", "yuv420p", "-tag:v", "avc1", "-r", strconv.Itoa(fps), "-t", length, "-movflags", "+faststart"}
	if j.cfg.encoder == "libx264" {
		enc = append(enc, "-preset", "veryfast", "-crf", "20", "-profile:v", "high")
	} else {
		enc = append(enc, "-b:v", "6M")
	}
	all := append(args, "--graph-here--")
	all = append(all, maps...)
	all = append(all, enc...)
	all = append(all, audio...)
	all = append(all, outV)
	if err := j.ff(ctx, "video", g.String(), all...); err != nil {
		return nil, "", err
	}
	data, err := os.ReadFile(outV)
	return data, "video/mp4", err
}

// source is the file a picture, photo or video layer draws, or "" when its
// slot or step is missing.
func (j *job) source(l layer) string {
	if l.Source == nil {
		return ""
	}
	switch {
	case l.Source.Slot != "":
		return j.media[l.Source.Slot]
	case l.Source.Step != "":
		return j.media[l.Source.Step]
	}
	return j.files[l.Source.File]
}

func isVideo(path string) bool { return strings.HasSuffix(path, ".mp4") }

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
