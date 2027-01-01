// Command capdocs writes docs/capabilities/: one page per capability, from
// the spec itself, for suppliers (and their coding assistants) building an
// MCP tool that works with Batiyao. Run it after any spec change:
//
//	go run ./cmd/capdocs
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// notes are what each capability expects beyond its schema: what good work
// is, and the rules that apply.
var notes = map[string]string{
	"text.generate":    "Write text from the prompt. Answer in the prompt's language unless `language` says otherwise. Return only the answer: no thinking, no preamble. Respect `max_tokens`.",
	"text.transform":   "Change the given `text` as `instruction` says (rewrite, translate, summarise, fix). Keep the meaning and any names. `files` (documents or pictures) are context to read; answer `UNSUPPORTED` for a sort your model can't read, and `TOO_LARGE` for a document with more in it than it reads.",
	"image.generate":   "Draw `count` pictures (1 to 4) at `aspect_ratio`. Return them as PNG or JPEG, about a megapixel or more. `seed` must make the same picture again. `negative_prompt` and `style` are hints you may follow.",
	"image.edit":       "Change the person's picture(s) as `prompt` says. `images[0]` is the one to change; the others are references (\"picture 2\"...). `operation`: `change` (default), `restyle`, `extend`, `upscale`, `remove_background` (return a PNG with transparency). Keep the framing unless asked. Edits of real people pass Batiyao's moderation before anyone sees them. Answer `UNSUPPORTED` for an operation or `mask` you don't do.",
	"video.generate":   "Make a `duration_s` second video (5, 10 or 15) at `aspect_ratio` from the prompt. With `reference_images`, the pictures show who or what should appear (\"picture 1\", \"picture 2\"... in the prompt): they guide who or what appears, and a likeness inside the scene is the point, but don't open or close on a reference used unchanged. Return one MP4 (see the video requirements in MCP-INTERFACE.md, section 4).",
	"video.animate":    "Animate the person's picture into a `duration_s` second MP4. The picture is a literal frame: the video opens on that picture itself (or closes on it, with `frame` last), not on a new shot of who is in it. With `end_image`, the video opens on `image` and closes on `end_image` (`frame` is then `first` or left out); an `end_image` of another shape is fitted inside the frame, keeping its shape (letterbox or pad, never stretch), and the frame is judged after fitting. Keep the person's look. A model that only uses pictures as references for who appears (reference-to-video) doesn't belong here: offer it as `video.generate`, listing `reference_images`.",
	"video.speak":      "Make the person in `image` speak or sing `audio`, lip-synced; the audio is the soundtrack. With `second_audio`, two people side by side (`layout`), speaking in `sequence` or `together`. Return one MP4. Answer `UNSUPPORTED` for two speakers if your model takes one, and `INVALID_INPUT` if the audio is longer than your model allows.",
	"video.motion":     "Make the person in `image` perform the movements of `video` (motion copy). The result is as long as `video`, at most `duration_s`, or 15 s when it's left out: of a longer video, use its first `duration_s` seconds (15 when left out), never refuse it. Return one MP4.",
	"video.restyle":    "Redraw the person's video in the style the prompt describes, keeping its motion. Cover the whole clip, or its first 30 seconds when it is longer; never refuse a longer one. Return one MP4.",
	"video.recast":     "Put the person in `image` in the place of a person in `video`: keep the video's place, camera, other people and sound, and change only that person, who takes at least the picture's person's face (and their hair and clothes where your model can) and keeps the replaced person's movements and expressions. Replace the person `who` names, or without it the one most in view (of several who match, the one most in view); the prompt says what else to keep or change and never picks the person. Cover the whole video, or its first 30 seconds when it is longer; never refuse a longer one. Return one MP4 in the video's shape (short side at least 720), its frame rate within 24 to 30 fps, and its own sound, or none if it has none; add no audio and no AI mark of your own: Batiyao draws a visible one and encodes the video once more, so return good quality, without heavy compression of your own. Answer `UNSUPPORTED`, in a plain sentence that doesn't repeat the person's words, when the video has nobody to replace, nobody matches `who`, or the video is longer than your model can do; never replace somebody else. Needs an engine with Tool Spec 1.17 (0.27.0 and later).",
	"audio.speech":     "Read `text` aloud in `language` with the `voice` from Batiyao's voice list: `female-1`...`female-5`, `male-1`...`male-5` ([voices.json](https://github.com/batiyao-app/AI-Engine/blob/main/spec/v1/voices.json)). Map each id to a voice of yours; answer `UNSUPPORTED` for a voice or language you don't have. `speed` 0.5 to 2. Return one MP3.",
	"audio.voice":      "Read `text` aloud in `language`, in the voice of `voice_sample`: a recording the person made in the Batiyao app or attached, once they confirmed that it is their voice or that they have that person's permission. It is 2 to 30 seconds long and may be in another language. Take only the voice from it, never its words. `sample_text` is what is said in it, for models that copy a voice better with the words: never read it aloud, and never fail because it is a little wrong. A request can come without it, also to a tool that lists it, since Batiyao sends it only when it knows the words: if your model needs them, work them out from the recording yourself. You aren't told which language `sample_text` is in, and it is often not `language`. A recording nobody speaks in is `INVALID_INPUT`; if your model needs more than 2 seconds, repeat a shorter one. Never use a sample for anything else, and keep nothing. Return one MP3, of any sample rate.",
	"audio.transcribe": "Write down what is said in `audio`, in its own language and script (`language` is a hint). Return the words as text; no files.",
	"audio.separate":   "Split `audio` into the asked `stems` (vocals, drums, bass, other). Return one MP3 per stem, each audio item marked `\"_meta\": {\"batiyao/stem\": \"vocals\"}`.",
	"music.generate":   "Make a `duration_s` second song. It is about that long: it may end a little earlier or later so that the last line is whole. With `lyrics`, `prompt` is the style (genre, instruments, mood, voice), and the lyrics are sung even when `instrumental` is true. Without them and not `instrumental`, `prompt` describes the song and you write family-safe words for it in `language`. Respect `bpm`, `key`, `time_signature` when given. Return one MP3.",
	"music.extend":     "Continue the person's `track` by `duration_s` seconds in its style, with `lyrics` for the new part if given. Return the whole extended song as one MP3.",
	"music.restyle":    "Re-perform the person's `track` in the style `prompt` describes (a cover). `strength` near 0.3 is a big change, 0.8 subtle. Keep its words unless `lyrics` replaces them. Return one MP3.",
	"music.repaint":    "Remake only the stretch from `start_s` to `end_s` (3 to 90 seconds) of the person's `track`; everything else stays identical. Return the whole song as one MP3.",
	"music.layer":      "Add one new `part` to the person's `track`, sounding as `prompt` says; `lyrics` only for a vocal part. Return the mixed song as one MP3.",
	"music.accompany":  "Build a band of `instruments` around the person's single part (an a-cappella vocal, a guitar) in the style `prompt` says. Return the whole song as one MP3: the band with the person's part in it, never the band alone.\n\n**A second sound for the band** (Tool Spec 1.22): `reference`, with what it is for in `reference_use`.\n- **`melody`**, often a hum: the band plays its tune behind the person's own part, on the instruments. That part stays in front: leave out or change notes that clash with it. People hum in any key and at any speed, and not quite in tune: play the tune they mean. If none of `instruments` can play a tune, add one that can.\n- **`style`**, a piece of music: the band sounds like it, and plays neither its tune nor its words.\n- **`track` leads.** The person's own part decides the key, the speed and the length of the song, and the reference is fitted to it: a tune shorter than the song may be repeated or come once, and of a longer one play what fits at a natural speed. The result is still the whole song with their part in it.\n- **`prompt` and `instruments` still count**, with both uses. Where the words and the reference disagree, follow the words.\n- **The recording itself isn't heard in the result,** and a voice in it is never copied. A copied voice is `audio.voice`, where the person confirms that they may use it.\n- **A reference has at least 3 seconds.** A tool that needs more repeats it. `add` and `selftest` send 4.6 and 4.7 seconds and don't accept a tool that refuses them; a shorter one it may answer with `INVALID_INPUT` and a sentence that says how much it needs. One in which you hear no tune (`melody`) or no music (`style`) is `INVALID_INPUT` too, with a sentence the person can act on: never make a band that ignores it. The most you take goes in `batiyao/longest_s`.",
	"template.render":  "Draw `layout` exactly as Batiyao's apps do ([Drawing a layout](https://github.com/batiyao-app/AI-Engine/blob/main/spec/README.md#drawing-a-layout)), with the `files` and `fonts` it names, the person's `slots` and any `steps` results. `output` `video`: one MP4 of the canvas's size, `fps` and `duration_ms`, with the music (see the video requirements in MCP-INTERFACE.md, section 4). `output` `picture`: one JPEG or PNG of the canvas's size, the picture version. A slot left out is missing: draw its layer as `when_missing` says. Shape words with the font (HarfBuzz, as libass does), so Devanagari and Myanmar come out right. Batiyao charges the person a fixed render fee for this kind, whatever your tool's price, and pays it to the machine that renders. Answer `INVALID_INPUT` for a file or font you can't read. A reference renderer is in examples/render-mcp.",
}

func main() {
	s, err := spec.Load()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Join("docs", "capabilities")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	var index []string
	kinds := s.Kinds()
	sort.Slice(kinds, func(i, j int) bool { return kinds[i].Kind < kinds[j].Kind })
	for _, k := range kinds {
		d, err := s.MCPKind(k.Kind)
		if err != nil {
			log.Fatal(err)
		}
		page := render(s, d)
		if k.Kind == spec.TemplateKind {
			if page, err = renderTemplate(s, d); err != nil {
				log.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, k.Kind+".md"), []byte(page), 0o644); err != nil {
			log.Fatal(err)
		}
		index = append(index, fmt.Sprintf("| [`%s`](%s.md) | %s | %s |", k.Kind, k.Kind, firstSentence(d.Description), outputLine(d.Output)))
	}
	readme := "# Capabilities\n\nEach page is everything a supplier's MCP tool needs for one capability: the exact `inputSchema`, what to return, and an example. Read [MCP-INTERFACE.md](../MCP-INTERFACE.md) first.\n\nThese pages are generated from the Tool Spec (`go run ./cmd/capdocs`); don't edit them by hand.\n\n| Capability | What it does | Returns |\n|---|---|---|\n" + strings.Join(index, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(readme), 0o644); err != nil {
		log.Fatal(err)
	}
}

// since is the "Since 1.x. " a newer kind's description starts with.
var since = regexp.MustCompile(`^Since 1\.[0-9]+\. `)

func firstSentence(s string) string {
	s = strings.TrimSpace(since.ReplaceAllString(strings.TrimSpace(s), ""))
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

func outputLine(o spec.Output) string {
	switch {
	case o.Text:
		return "text"
	case o.Files == "stems":
		return "one file per stem (" + strings.Join(o.MimeTypes, ", ") + ")"
	case o.Files == "count":
		return "`count` files, 1 to 4 (" + strings.Join(o.MimeTypes, ", ") + ")"
	}
	return fmt.Sprintf("%v file (%s)", o.Files, strings.Join(o.MimeTypes, ", "))
}

func render(s *spec.Spec, d *spec.KindDoc) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", d.Kind, d.Description)
	fmt.Fprintf(&b, "**Family:** %s · **Priced per:** %s", d.Family, strings.ReplaceAll(d.PriceUnit, "_", " "))
	if d.Since != "" {
		fmt.Fprintf(&b, " · **Since spec:** %s", d.Since)
	}
	fmt.Fprintf(&b, "\n\n## What good work is\n\n%s\n\n", notes[d.Kind])
	fmt.Fprintf(&b, "## Your MCP tool\n\nTag it with `\"_meta\": {\"batiyao/kind\": \"%s\", \"batiyao/model\": \"<your model>\"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):\n\n```json\n", d.Kind)
	var pretty any
	_ = json.Unmarshal(d.InputSchema, &pretty)
	ib, _ := json.MarshalIndent(pretty, "", "  ")
	b.Write(ib)
	b.WriteString("\n```\n\n")
	if len(d.OptionalInputs) > 0 {
		names := make([]string, len(d.OptionalInputs))
		for i, n := range d.OptionalInputs {
			names[i] = "`" + n + "`"
		}
		fmt.Fprintf(&b, "**Optional inputs:** %s (marked `\"x-batiyao-optional\": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.\n\n", strings.Join(names, ", "))
		for _, n := range d.OptionalInputs {
			// Once for each pair, at the first of the two.
			if with := s.Partners(d.Kind, n); len(with) > 0 && n < with[0] {
				fmt.Fprintf(&b, "**They come together:** Batiyao sends `%s` only with `%s`, and never one alone. List both or neither: a tool that lists only one gets neither. A call with only one is `INVALID_INPUT`. (That is what `dependentRequired` says; your own `inputSchema` may leave that part out.)\n\n", n, strings.Join(with, "`, `"))
			}
		}
		var lists []string
		var sch struct {
			Properties map[string]struct {
				Type     string `json:"type"`
				MinItems int    `json:"minItems"`
				MaxItems int    `json:"maxItems"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(d.InputSchema, &sch)
		for _, n := range d.OptionalInputs {
			if p := sch.Properties[n]; p.Type == "array" {
				lists = append(lists, fmt.Sprintf("`%s` (%d to %d)", n, p.MinItems, p.MaxItems))
			}
		}
		for _, n := range d.OptionalInputs {
			if others := d.OtherNames[n]; len(others) > 0 {
				names := make([]string, len(others))
				for i, o := range others {
					names[i] = "`" + o + "`"
				}
				fmt.Fprintf(&b, "**Other names for `%s`** (Tool Spec 1.15): %s. Batiyao sends `%s` only under its own name: if your tool takes the same thing under one of these, call it `%s`.\n\n", n, strings.Join(names, ", "), n, n)
			}
		}
		if len(lists) > 0 {
			fmt.Fprintf(&b, "**Lists you may cap:** %s. If your model takes fewer, give the list a lower `maxItems` in your `inputSchema` (at least the minimum); Batiyao sends you no more than that.\n\n", strings.Join(lists, ", "))
		}
	}
	var narrow struct {
		Properties map[string]struct {
			Narrowable bool  `json:"x-batiyao-narrowable"`
			Enum       []any `json:"enum"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(d.InputSchema, &narrow)
	var values []string
	for _, n := range sortedProps(narrow.Properties) {
		if p := narrow.Properties[n]; p.Narrowable {
			vs := make([]string, len(p.Enum))
			for i, v := range p.Enum {
				vs[i] = fmt.Sprint(v)
			}
			values = append(values, fmt.Sprintf("`%s` (%s)", n, strings.Join(vs, ", ")))
		}
	}
	if len(values) > 0 {
		p, frame := narrow.Properties["frame"]
		frame = frame && p.Narrowable
		since := "Tool Spec 1.8"
		if _, ok := narrow.Properties["reference_use"]; ok {
			since = "Tool Spec 1.22"
		}
		if frame {
			since += "; `frame` 1.16"
		}
		fmt.Fprintf(&b, "**Values you may narrow** (%s): %s. If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.", since, strings.Join(values, ", "))
		if frame {
			b.WriteString(" `frame` is different: a request that leaves it out means `first`, so a narrowed `frame` always keeps `first` (and its `default` stays `\"first\"` or goes). A model that can't close a video on the picture lists `\"enum\": [\"first\"]`; one that can only close a video on the picture can't be offered as video.animate.")
		}
		b.WriteString("\n\n")
	}
	var texts []string
	var long struct {
		Properties map[string]struct {
			MaxLength int `json:"maxLength"`
			Longest   int `json:"x-batiyao-longest"`
		} `json:"properties"`
	}
	_ = json.Unmarshal(d.InputSchema, &long)
	for _, n := range sortedProps(long.Properties) {
		if p := long.Properties[n]; p.Longest > 0 {
			if p.MaxLength == p.Longest {
				texts = append(texts, fmt.Sprintf("`%s` (usually %d, which is also the most)", n, p.MaxLength))
				continue
			}
			texts = append(texts, fmt.Sprintf("`%s` (usually %d, at most %d)", n, p.MaxLength, p.Longest))
		}
	}
	if len(texts) > 0 {
		fmt.Fprintf(&b, "**Text you may take more or less of** (Tool Spec 1.18): %s. Give the input your own `maxLength`, a whole number, %d or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.\n\n", strings.Join(texts, ", "), spec.LeastText)
	}
	if may := s.TimeInputs(d.Kind); len(may) > 0 {
		first := may[0]
		if slices.Contains(may, "duration_s") {
			first = "duration_s"
		}
		fmt.Fprintf(&b, "**Say how long it takes** (Tool Spec 1.19): `\"batiyao/time\": {\"fixed_s\": <seconds>, \"per\": {\"%s\": <seconds>}}` in the tool's `_meta`. `per` may name %s. People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes.", first, perUnits(s, d.Kind, may))
		switch d.Kind {
		case "video.speak":
			b.WriteString(" Name `duration_s` for the seconds each second of finished video takes: left out, it counts as long as what is said (two speakers in turn: both added up; together: the longer one).")
		case "video.motion":
			b.WriteString(" Name `duration_s` for the seconds each second of finished video takes: left out, it counts as long as the video, at most 15.")
		}
		if files := s.LengthInputs(d.Kind); len(files) > 0 {
			fmt.Fprintf(&b, " If it takes only so long a sound or video (`%s`), say the most in seconds, by the input's name: `\"batiyao/longest_s\": {\"%s\": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it.", strings.Join(files, "`, `"), strings.Join(files, "\": 30, \""))
		}
		b.WriteString(" How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).\n\n")
	} else {
		b.WriteString("**Say how long it takes** (Tool Spec 1.19): `\"batiyao/time\": {\"fixed_s\": <seconds>}` in the tool's `_meta`. People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes.\n\n")
	}
	if spec.TakesContext(d.Kind) {
		more := "Give `prompt` a larger `maxLength` with it, about 4 characters for each token of `window` less `answer`: Batiyao never sends more than that, and without one it stays at 20,000."
		if d.Kind == "text.transform" {
			more = "`text` stays at most 100,000 characters. State a smaller `maxLength` for it if your model reads less."
		}
		fmt.Fprintf(&b, "**Say how much the model reads at once** (Tool Spec 1.23): `\"batiyao/context\": {\"window\": 32768, \"answer\": 4096}` in the tool's `_meta`. `window` is the tokens one request really gets on the running model, the question and its answer together (%d to %d), never the number on the model's card. `answer` is the most of one answer (at most %d, and half the window). %s `add` and `selftest` try it with a long text. Where to read the number, and how to keep a server from cutting a text: [MCP-INTERFACE.md](../MCP-INTERFACE.md).\n\n", spec.LeastWindow, spec.MostWindow, spec.MostAnswer, more)
	}
	if means := spec.LanguagesMean(d.Kind); means != "" {
		named := "Batiyao sends you no request that names another. One that names none can still come: answer `UNSUPPORTED` if you don't know its language"
		if _, takes := long.Properties["language"]; !takes {
			named = "People see them beside your tool. Requests of this kind don't name a language, so any can still come: answer `UNSUPPORTED` if you don't know its language"
		}
		fmt.Fprintf(&b, "**Say which languages it knows** (optional): `\"batiyao/languages\": [\"hi\", \"my\"]` in the tool's `_meta` is only Hindi and Burmese: %s. %s. `[\"*\"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).", means, named)
		if d.Kind == "audio.transcribe" {
			b.WriteString(" A model that writes English whatever it hears lists `[\"en\"]`: only there it writes the words in their own language.")
		}
		b.WriteString("\n\n")
	} else {
		b.WriteString("**Languages:** leave `batiyao/languages` out. It is about words that are spoken, heard, answered or sung, not about the language of a prompt or of words in a picture.\n\n")
	}
	b.WriteString("## What to return\n\n")
	switch {
	case d.Output.Text:
		b.WriteString("One `text` content item with the answer. No files.\n\n")
	case d.Output.Files == "stems":
		fmt.Fprintf(&b, "One `audio` content item per stem asked for (%s), each with `\"_meta\": {\"batiyao/stem\": \"<stem>\"}`.\n\n", strings.Join(d.Output.MimeTypes, ", "))
	default:
		item := map[string]string{"image": "image", "audio": "audio", "video": "resource"}
		t := strings.SplitN(d.Output.MimeTypes[0], "/", 2)[0]
		n := fmt.Sprint(d.Output.Files)
		if n == "count" {
			n = "As many as `count` asks (1 to 4)"
		}
		fmt.Fprintf(&b, "%s `%s` content item(s), of type %s. Batiyao checks the file's actual bytes against its type.\n\n", n, item[t], strings.Join(d.Output.MimeTypes, " or "))
	}
	b.WriteString("## Example\n\n")
	example := exampleCall(d)
	fmt.Fprintf(&b, "The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):\n\n```json\n%s\n```\n\nA result:\n\n```json\n%s\n```\n\n", example, exampleResult(d))
	b.WriteString("Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.\n")
	return b.String()
}

func exampleCall(d *spec.KindDoc) string {
	raw, err := os.ReadFile(filepath.Join("spec", "v1", "samples", "valid", d.Kind+".json"))
	args := map[string]any{}
	if err == nil {
		var sample struct {
			Inputs map[string]any `json:"inputs"`
		}
		_ = json.Unmarshal(raw, &sample)
		args = sample.Inputs
		inline(args)
		delete(args, "model")
	}
	call := map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "<your tool>", "arguments": args}}
	out, _ := json.MarshalIndent(call, "", "  ")
	return string(out)
}

// perUnits is each input a tool's time may name, with what one unit of it
// is: `text` (for each 1,000 characters).
func perUnits(s *spec.Spec, kind string, names []string) string {
	each := make([]string, len(names))
	for i, n := range names {
		each[i] = fmt.Sprintf("`%s` (for each %s)", n, s.TimeUnit(kind, n))
	}
	return strings.Join(each, ", ")
}

func inline(x any) {
	switch t := x.(type) {
	case map[string]any:
		for k, v := range t {
			if m, ok := v.(map[string]any); ok {
				if _, isFile := m["url"]; isFile {
					delete(m, "url")
					m["data"] = "<base64>"
					continue
				}
			}
			inline(v)
			_ = k
		}
	case []any:
		for _, v := range t {
			if m, ok := v.(map[string]any); ok {
				if _, isFile := m["url"]; isFile {
					delete(m, "url")
					m["data"] = "<base64>"
					continue
				}
			}
			inline(v)
		}
	}
}

func exampleResult(d *spec.KindDoc) string {
	var content []any
	switch {
	case d.Output.Text:
		content = []any{map[string]any{"type": "text", "text": "..."}}
	case d.Output.Files == "stems":
		content = []any{map[string]any{"type": "audio", "data": "<base64>", "mimeType": "audio/mpeg", "_meta": map[string]any{"batiyao/stem": "vocals"}}}
	default:
		mt := d.Output.MimeTypes[0]
		switch strings.SplitN(mt, "/", 2)[0] {
		case "image":
			content = []any{map[string]any{"type": "image", "data": "<base64>", "mimeType": mt}}
		case "audio":
			content = []any{map[string]any{"type": "audio", "data": "<base64>", "mimeType": mt}}
		default:
			content = []any{map[string]any{"type": "resource", "resource": map[string]any{"uri": "batiyao:result/1", "mimeType": mt, "blob": "<base64>"}}}
		}
	}
	res := map[string]any{"jsonrpc": "2.0", "id": 7, "result": map[string]any{"content": content, "_meta": map[string]any{"batiyao/model": map[string]any{"name": "<your model>", "version": "<version>"}}}}
	out, _ := json.MarshalIndent(res, "", "  ")
	return string(out)
}

// renderTemplate is the template kind's page: its inputs are a card's
// slots, so the example is the sample supplier card's.
func renderTemplate(s *spec.Spec, d *spec.KindDoc) (string, error) {
	card, err := os.ReadFile(filepath.Join("spec", "v1", "samples", "templates", "valid", "kite-festival.card.json"))
	if err != nil {
		return "", err
	}
	schema, err := s.TemplateInputSchema(card)
	if err != nil {
		return "", err
	}
	indent := func(raw []byte) string {
		var v any
		_ = json.Unmarshal(raw, &v)
		out, _ := json.MarshalIndent(v, "", "  ")
		return string(out)
	}
	var c struct {
		Slots any `json:"slots"`
	}
	_ = json.Unmarshal(card, &c)
	cases, err := s.TemplateCases(card)
	if err != nil {
		return "", err
	}
	var args map[string]any
	_ = json.Unmarshal(cases[len(cases)-1].Arguments, &args)
	inlineData(args)
	call, _ := json.MarshalIndent(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "kite_festival", "arguments": args}}, "", "  ")
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n**Family:** %s · **Priced per:** %s · **Since spec:** %s\n\n", d.Kind, d.Description, d.Family, d.PriceUnit, d.Since)
	b.WriteString(`## What good work is

One finished picture or video that looks like the template's cover and preview, with the person's photo, name and words where the card says, made the same way every time. Your card may require slots: it's your tool (the sample requires the name). Only a template Batiyao hosts with no steps never requires the photo or the name. Every slot the card doesn't require may be left out, and selftest makes each such call. A slot left out is simply absent, and the tool doesn't draw it. The phone fills a slot's default before sending, in the person's app language, falling back to the card's language; Batiyao doesn't fill defaults. No AI in the result unless the person asked for it with this template.

Never draw "Template by <name>" or the AI label, and leave no room for them. The app shows the credit in its own UI and in the caption, and shows "Made with AI" outside the picture for a result with AI in it. The engine writes Batiyao's AI marker into every result file.

## Your MCP tool

A template is one tool. Write its card ([template.json](../../spec/v1/template.json), described in [the spec README](../../spec/README.md#templates)) with ` + "`author.type`" + ` ` + "`engine`" + ` and no fee, then:

- ` + "`_meta`" + `: ` + "`batiyao/kind`" + ` ` + "`template`" + `, ` + "`batiyao/model`" + ` the card's ` + "`id`" + `, and ` + "`batiyao/template`" + ` the card itself.
- ` + "`inputSchema`" + `: the card's ` + "`slots`" + `: the same inputs, the same required ones and the same constraints (` + "`minLength`" + `, ` + "`maxLength`" + `, ` + "`minItems`" + `, ` + "`maxItems`" + `, ` + "`enum`" + `); only descriptions may differ. The card's file slots are links (` + "`{url, mime_type, name}`" + `, as apps send them); your tool receives files inline as ` + "`{data, mime_type, name}`" + `, as for every kind. Lengths count Unicode code points, as JSON Schema does, so a name in an Indic script shows fewer letters than its number suggests; Batiyao's own cards allow 40. ` + "`model`" + ` is optional: list it only if you want the template's id, and selftest then sends it.
- ` + "`batiyao/languages`" + `, if you give it, is the language of the template's words.
- ` + "`batiyao/time`" + ` (Tool Spec 1.19), such as ` + "`{\"fixed_s\": 90}`" + `, is how long it usually takes, in seconds: people see it before they ask, and a job is stopped 5 minutes after it (without it, at 15 minutes).
- Price: your tool's one price per request (the card has no fee). Batiyao adds its platform fee.
- Cover and preview: clean plates (no photo or name), kept on your machine and served by your tool, never at a URL (Tool Spec 1.10). The cover is always a picture (PNG, JPEG or WebP) of at most 100 KB: your own clean frame, with no default words. The preview may be an MP4, at most 400 KB. The card names each as ` + "`{\"file\": \"cover.jpg\", \"mime_type\": \"image/jpeg\", \"bytes\": 41872, \"sha256\": \"<hex>\"}`" + `, and your MCP server serves it as a resource at ` + "`batiyao-file://<tool>/<file>`" + ` (your MCP tool name, then the file): declare the ` + "`resources`" + ` capability, list each in ` + "`resources/list`" + `, and answer ` + "`resources/read`" + ` with ` + "`{\"contents\": [{\"uri\": ..., \"mimeType\": ..., \"blob\": \"<base64>\"}]}`" + `. Batiyao asks your engine for each file at review, checks its size, type and hash against the card, and serves only its own copy; a changed file or card is a new version, reviewed again. A template on a Streamable HTTP server (one added with a URL, the Batiyao desktop app's included) needs engine 0.24.3 or later for Batiyao to get its files: older engines refuse them, and the review never starts. The engine reads each file in an MCP session of its own, opened for that file and closed after.
- Layout (optional, Tool Spec 1.12): if your template is a composition (a background, the person's photo, their words, pictures, music), give it as a [batiyao-layout/1](../../spec/v1/layout.json) layout too, and the phone makes it on the person's device instead of your machine. The card then has ` + "`\"layout\": {\"format\": \"batiyao-layout/1\", \"file\": \"layout.json\"}`" + ` and ` + "`package`" + `: ` + "`{file, mime_type, bytes, sha256}`" + ` for layout.json (` + "`application/json`" + `) and every file the layout names, nothing else, at most 10 MB in all, each served like the cover. Fonts are Batiyao's shared fonts by id, never files. A text layer with ` + "`\"recolor\": true`" + ` (Tool Spec 1.14) lets people change its colour; that needs engine 0.23.0 or later, and older engines refuse the layout. No ` + "`video`" + ` layers yet. With a layout you may leave out ` + "`overlay`" + `, and you may add ` + "`steps`" + ` (engine requests the phone runs first, as in a template Batiyao hosts). Your tool must still make the template by itself: Batiyao uses it when the phone can't, and selftest checks both the tool and the layout.
- Example (optional, Tool Spec 1.11): a finished sample, served the same way: ` + "`{\"file\": \"example.mp4\", \"mime_type\": \"video/mp4\", \"bytes\": ..., \"sha256\": ..., \"poster\": {\"file\": \"example-poster.jpg\", ...}}`" + `. A video or picture of at most 2 MB; the poster, only for a video, is a picture of at most 200 KB. Every file the card names has its own name.
- Overlay (Tool Spec 1.9, optional): where your tool draws the person's photo and words on its output, so the phone can place them over the cover and preview while the person picks a template. ` + "`at_ms`" + ` is the moment your cover and preview show (0 for a picture); each layer is a ` + "`photo`" + ` (` + "`box`" + `, ` + "`source`" + ` ` + "`{\"slot\": \"photo\"}`" + `, ` + "`cutout`" + ` or ` + "`frame`" + `) or a ` + "`text`" + ` (` + "`box`" + `, ` + "`text`" + ` such as ` + "`\"{name}\"`" + `, a font from Batiyao's shared fonts by id, ` + "`min_px`" + ` to ` + "`max_px`" + `, ` + "`color`" + `), with boxes in fractions of the frame and ` + "`when_missing`" + ` ` + "`hide`" + `. Draw them there: a face small at the bottom on the overlay is a face small at the bottom in the result. The fields are a layout's photo and text layers (see [the spec README](../../spec/README.md#templates)).
- Music: Batiyao's library's, or your own with a ` + "`credit`" + `, or ` + "`none`" + `: no sound track at all.
- A new template tool is reviewed before it is listed, and only adults are sent it.

Run ` + "`batiyao-engine selftest`" + ` first: it checks the card, reads each file the card names (cover, preview, example, poster, layout and package) through your resources, checks the layout against the card and package, and calls the tool with no optional slots, with each one alone and with all of them, and with each list at its fewest and most items, then checks every result against the card's ` + "`output`" + ` (a video's size and length with ffprobe).

The sample card's tool:

` + "```json\n")
	b.WriteString(indent(mustJSON(map[string]any{"name": "kite_festival", "description": "Kite festival: you and up to two friends flying kites", "inputSchema": json.RawMessage(schema), "_meta": map[string]any{"batiyao/kind": "template", "batiyao/model": "tpl_kite_festival", "batiyao/template": json.RawMessage(card)}})))
	b.WriteString("\n```\n\n## What to return\n\nExactly one file of a type the card's `output` lists, at its size, and no text items: a video as a `resource` blob (at most `max_seconds` long), a picture as an `image` item. There is no way yet to ask for a template's picture version, so return the first type the card lists. Batiyao checks the file's actual bytes against its type.\n\n## Example\n\nThe call, with every slot:\n\n```json\n")
	b.Write(call)
	b.WriteString("\n```\n\nErrors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you. `UNSUPPORTED` from a template tool means that the person sees \"This template can't do that right now\", nothing is charged, and no other tool is tried.\n")
	return b.String(), nil
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// inlineData shortens inline files to "<base64>".
func inlineData(x any) {
	switch t := x.(type) {
	case map[string]any:
		if _, ok := t["data"]; ok {
			t["data"] = "<base64>"
		}
		for _, v := range t {
			inlineData(v)
		}
	case []any:
		for _, v := range t {
			inlineData(v)
		}
	}
}

func sortedProps[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
