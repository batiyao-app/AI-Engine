# templatemcp: a reference Batiyao template supplier (TEST TOOL, no AI)

`templatemcp` is an MCP server for Batiyao's `template` kind (Tool Spec 1.7),
written only from the published docs: `docs/MCP-INTERFACE.md`,
`docs/capabilities/template.md`, the Templates part of `spec/README.md` and the
schemas `spec/v1/template.json`, `spec/v1/common.json` and
`spec/v1/kinds/template.json`. It shows that a supplier can build a template
tool from those pages alone. Where the pages fell short, its notes went to
Batiyao to make the docs say.

**It is a test tool. There is no AI model in it.** Its one tool,
`reference_greeting` (card `tpl_reference_greeting`), draws a 5-second greeting
video with ffmpeg: 720x1280, H.264, 25 fps, no sound. The video has a warm
gradient, drifting lights, the template's own heading "शुभकामनाएँ", the person's
photo in a gold ring, their name and their words. Text in Hindi (Devanagari)
and other scripts is shaped correctly.

- Go standard library only, one file (`main.go`), no imports from
  `github.com/batiyao-app`.
- MCP `2025-06-18` over stdio, one JSON-RPC message per line: `initialize`,
  `notifications/initialized`, `ping`, `tools/list`, `tools/call` and
  `notifications/cancelled`.

## The template

| Slot | Type | Required | Default (the phone fills it in) | When left out |
|---|---|---|---|---|
| `photo` | ImageRef, inline `{data, mime_type, name}` (png, jpeg, webp) | no | `profile_photo` | a rotating gold emblem takes its place |
| `name` | Prompt, 1 to 40 characters | no | `profile_name` | no name line |
| `greeting` | Prompt, 1 to 140 characters, line breaks kept (at most 4 lines) | no | en: "Wishing you joy, light and good health!", hi: "आपको ढेर सारी खुशियाँ, रोशनी और अच्छी सेहत मिले!" | no greeting line |

No slot is required: the docs say a template without steps never requires the
photo or the name. Every combination works, all three left out included. The
card's `language` is `hi`, the language of the template's own words (the
heading). `music.source` is `none`, so the MP4 has no audio track. The output is
`video/mp4` only, at most `max_seconds` 6 (each video is 5.0 s).

`./templatemcp -print-card` prints the card. `./templatemcp -print-tools`
prints the whole `tools/list` answer. The tool's `inputSchema` is the card's
`slots`, byte for byte. Its `_meta` is `batiyao/kind` `template`,
`batiyao/model` `tpl_reference_greeting` (the card's id), `batiyao/host` `local`
and `batiyao/template` (the card).

## What it needs

- Go 1.21 or later to build (standard library only).
- ffmpeg and ffprobe with **libass** (the `ass` filter) and **libx264** (or
  `h264_videotoolbox` on a Mac), plus the `gradients`, `geq`, `alphamerge`,
  `rotate`, `loop`, `fade`, `bbox` and `drawbox` filters. Homebrew's ffmpeg and
  most Linux packages have all of them. The server checks at start and refuses
  to run, with a reason, if something is missing.
- fontconfig (`fc-list`) and a font that draws Devanagari and Latin, such as
  Noto Sans Devanagari, Mukta, Hind, Kohinoor Devanagari or Lohit Devanagari.
  Or name one with `-font-family` (and `-fonts-dir` for a folder of font files).
  At start the server draws the heading once, and refuses to run if the font
  can't.

## Build

Inside a Go module (this folder has no `go.mod` of its own):

```sh
go build -o templatemcp .
```

On its own, outside any module: `go mod init templatemcp && go build -o templatemcp .`

## Try it

```sh
./templatemcp -print-tools                                         # the tool and its card
./templatemcp -render testdata/args-hi.json -o /tmp/greeting.mp4   # one video from tools/call arguments
python3 tests/mcp_test.py --frames /tmp/frames                     # end-to-end over stdio (see Tests)
```

## Check it with the engine, then add it

Run selftest first. It checks the card and calls the tool for its slot
combinations, without enrolling anything:

```sh
batiyao-engine selftest -- /abs/path/to/templatemcp
```

Expected output:

```
reference_greeting  template  tpl_reference_greeting
  ✓ no optional slots  (0.8 s)
  ✓ with greeting  (0.9 s)
  ✓ with name  (0.8 s)
  ✓ with photo  (0.8 s)
  ✓ with greeting, name, photo  (0.9 s)

5 of 5 call(s) passed.
```

Then add it (engine 0.21.1 or later, which reads Tool Spec 1.10):

```sh
batiyao-engine add -- /abs/path/to/templatemcp
```

A new template tool is reviewed by Batiyao before it is listed, and only adults
are sent it. Its price is the tool's price per request, set in Settings → AI
engines. The card has no fee.

### Layout

The card also carries the greeting as a `batiyao-layout/1` layout (Tool Spec
1.12): the clean frame as a picture background, then the photo, the name and
the greeting where this tool draws them. Its package is `layout.json` and
`background.jpg`, served as resources like the cover. With it, the phone can
make the greeting itself; Batiyao calls this tool when it can't.

### Cover and preview

The card's `cover` and `preview` are clean plates: the design without anyone's
photo, name or words. They need no URL (Tool Spec 1.10): the card names them
as files, with their size and SHA-256, and this server serves them as MCP
resources at `batiyao-file://reference_greeting/cover.jpg` and
`.../preview.mp4` (`resources/list`, `resources/read`). Batiyao asks the
engine for them when it reviews the template, checks them against the card
and serves its own copies. A changed file is a new version of the card, so
raise `-card-version` and it is reviewed again.

```sh
./templatemcp -plates /tmp/plates   # writes cover.jpg (720x1280, under 100 KB) and preview.mp4 (360x640, 4 s, under 400 KB)
./templatemcp -plates-dir /tmp/plates ...   # serves those instead of the built-in ones
```

`-plates` needs libx264. The two files it made on the development machine are
built in, from `testdata/plates/` (29,927 and 39,802 bytes).

## Flags and environment

Each flag can also be set through the environment variable shown.

| Flag | Env | Default | What it does |
|---|---|---|---|
| `-ffmpeg`, `-ffprobe` | `TPLREF_FFMPEG`, `TPLREF_FFPROBE` | from PATH | the programs used |
| `-fc-list`, `-fc-scan` | `TPLREF_FC_LIST`, `TPLREF_FC_SCAN` | from PATH | fontconfig, used to pick a font |
| `-font-family` | `TPLREF_FONT_FAMILY` | picked with `fc-list ':lang=hi'` | the font for all text; it must draw Devanagari |
| `-fonts-dir` | `TPLREF_FONTS_DIR` | none | a folder of font files for libass (e.g. bundled Noto) |
| `-workdir` | `TPLREF_WORKDIR` | system temp folder | where each call's temporary folder goes |
| `-timeout` | | `10m` | a call still running after this answers `TIMEOUT` (Batiyao stops a call at 15 minutes when the tool states no `batiyao/time`) |
| `-parallel` | | `1` | calls rendered at once (Batiyao sends a consumer machine one at a time) |
| `-max-message` | | 1.3 GB | the largest JSON-RPC line read |
| `-author` | `TPLREF_AUTHOR` | `Reference supplier (test tool)` | the card's `author.name` |
| `-card-version` | `TPLREF_CARD_VERSION` | `1` | the card's `version`; raise it on every change |
| `-plates-dir` | `TPLREF_PLATES_DIR` | built in | the folder holding cover.jpg and preview.mp4 to serve |
| `-quiet` | | off | log nothing to stderr |
| `-print-card`, `-print-tools`, `-plates DIR`, `-render ARGS.json -o OUT.mp4`, `-version` | | | one-off commands (see above) |

## Errors

Every error is an MCP tool result with `isError: true`, a sentence as text, and
`structuredContent: {code, message}`, using the codes in MCP-INTERFACE.md.

| Code | When |
|---|---|
| `INVALID_INPUT` | an argument that isn't one of the slots; a name over 40 or a greeting over 140 characters, or an empty one; text that isn't a string; a photo that isn't `{data, mime_type[, name]}`, isn't base64, isn't png/jpeg/webp, whose bytes aren't the type it claims, that can't be decoded (or is animated), or is under 16 px; words that can't fit even at the smallest size (not reachable within the slot limits) |
| `TOO_LARGE` | a photo over 100 MB, or over 80 megapixels |
| `UNSUPPORTED` | letters in a script no font on this machine can draw (on this Mac, Chinese, for example) |
| `TIMEOUT` | the call took longer than `-timeout` |
| `INTERNAL` | anything else, such as ffmpeg failing or the result failing the server's own check (720x1280, H.264, at most 6 s). The reason goes to this machine's log only |

A tool name it doesn't have is JSON-RPC error `-32602`, an unknown method is
`-32601`, and a line that isn't JSON is `-32700`. A call cancelled with
`notifications/cancelled` is stopped (ffmpeg is killed), its folder is removed,
and it gets no answer.

## How people's words and photos are handled

- **Only in a file, never on a command line.** The words go into an ASS file
  (mode 0600) in the call's own temporary folder. ffmpeg reads that file
  through the `ass` filter (libass). The photo is a file in the same folder.
  Command lines and filter graphs hold only paths and numbers.
- **Kept for the call only.** Each call has its own folder, removed before the
  answer is sent, on errors and cancels too. At start, folders an earlier crash
  left behind (older than an hour) are removed. Nothing is carried from one
  call to the next.
- **Never logged.** The log says only which slots a call had, the result code,
  the time and the size. The photo's `name` is never used. When ffmpeg fails,
  the log keeps the last lines of its messages, minus any line about glyphs.
- **Text is tidied before drawing.** Control characters and bidi embedding
  characters are removed. Emoji are removed, since no font here can draw colour
  emoji. A decorative symbol no installed font has is dropped. Letters no
  installed font has make the call `UNSUPPORTED`: it is better to refuse than
  to draw half a name. Spaces are collapsed. Words that end up empty count as
  left out. ASS markup in people's words is neutralised: `{` and `}` are
  escaped, and a word joiner follows each backslash, so `\N` or `{\b1}` draw as
  typed.
- **Words always fit.** The name and the greeting are measured in a quick
  one-frame pass (libass and ffmpeg's `bbox`). A line too wide shrinks on its
  own, the two together shrink if too tall, and a single word too long for a
  line is broken into balanced pieces. A piece never starts with a combining
  mark or follows a virama or joiner, so no Indic cluster is split.

### Why libass, not drawtext

The obvious choice is ffmpeg's `drawtext` with `textfile=`, but it draws Hindi
wrongly with ffmpeg 7.0.1. It doesn't reorder the ि matra, so मिले comes out
as मलिे. That happens with every OpenType Devanagari font tried (Kohinoor,
Mukta, Gotu, ITF Devanagari, Arial Unicode, Shree). Only Apple's AAT font
Devanagari Sangam MN came out right. libass shapes Devanagari correctly, falls
back to other fonts for other scripts (Tamil, Bengali, Arabic right-to-left),
and wraps lines. `sh tests/drawtext_vs_libass.sh OUT.png [FAMILY]` draws the
same words both ways, so you can check your own ffmpeg.

## Tests

`python3 tests/mcp_test.py [--server ./templatemcp] [--frames DIR]` uses the
Python 3 standard library, ffmpeg and ffprobe. It starts the server once, as the
engine does, and:

- checks `initialize` (twice on one process, as the engine sends it), `ping`,
  unknown methods and tools, and the card and `inputSchema`;
- runs all 8 combinations of the optional slots, plus JPEG and WebP photos,
  Hindi, long and unbreakable words, ASS markup, emoji, Tamil and Arabic, and a
  blank name;
- checks every video with ffprobe: 720x1280, H.264, yuv420p, no audio, at most
  6 s;
- checks the error codes, and that a cancelled call gets no answer;
- checks that no temporary file is left and that the log holds none of the
  words.

## Files

- `main.go`: the server.
- `README.md`: this page.
- `tests/mcp_test.py`: the end-to-end tests.
- `tests/drawtext_vs_libass.sh`: the shaping comparison.
- `testdata/args-*.json`: sample `tools/call` arguments for `-render`.
- `testdata/plates/`: the clean cover and preview made by `-plates`, built in and served as resources.
