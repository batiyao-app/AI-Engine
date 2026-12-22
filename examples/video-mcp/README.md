# videomcp: a reference video supplier for Batiyao (test tool, no AI model)

`videomcp` is a small MCP server that offers Batiyao's two prompt-and-picture
video capabilities, **`video.animate`** and **`video.generate`**, built only
from the published supplier docs (`docs/MCP-INTERFACE.md` and the capability
pages).

**It runs no AI model.** It shells out to `ffmpeg` and makes simple, honest
videos, so you can see the whole path working (enrol, call, result, errors)
on any CPU machine before you plug in a real model. Its tools say
`batiyao/model: "reference-ffmpeg"`, and both tool descriptions start with
"TEST TOOL, NO AI MODEL". Go standard library only; one file, `main.go`.

| Tool | Kind | What it makes |
|---|---|---|
| `animate` | `video.animate` | One picture: a slow zoom in (1.0 to 1.2) that **opens on the picture itself**. `frame: "last"`: a zoom out that **closes on the picture itself**. With `end_image`: holds `image`, crossfades, holds `end_image`, so it opens on `image` and closes on `end_image`. The frame keeps the picture's aspect ratio, 720 px on the long side (even sizes), with no crop or letterbox on the opening/closing frame. An `end_image` of another shape is letterboxed in black. `prompt` and `seed` aren't used. |
| `generate` | `video.generate` | No references: a title card of the prompt for the whole `duration_s` (a plain colour card if this ffmpeg can't draw text). With `reference_images` (**at most 2**; the schema says `maxItems: 2`): the title card opens (a fifth of the length), then each picture fitted into the frame on the card's colour, fading in from the card's colour, zooming slowly from 1.05 and fading out to the card's colour, so no reference picture is ever a frame unchanged and the video never opens or closes on one. `seed` (or the prompt, without one) picks the card colour. |

Every result is one MP4: H.264 (High, yuv420p, BT.709 tagged), 24 fps,
exactly `duration_s × 24` frames, no sound, `+faststart`, returned as
`{"type":"resource","resource":{"uri":"batiyao:result/1","mimeType":"video/mp4","blob":"<base64>"}}`
with `_meta.batiyao/model = {"name":"reference-ffmpeg","version":"0.1.0 (ffmpeg X)"}`.
`generate` sizes: 1:1 720x720, 4:5 720x900, 9:16 720x1280, 16:9 1280x720.

## Requirements

- **ffmpeg** 4.3 or later with an H.264 encoder (`libx264` normally;
  `libopenh264`, `h264_videotoolbox` or `h264_mf` also work, at a fixed 6 Mbit/s).
  Title text needs ffmpeg's `drawtext` filter (libfreetype). Without it you get
  plain colour cards.
- **Go 1.21+** to build. No other dependencies.

## Build

```sh
go build -o videomcp .
```

## Add it to your engine

It speaks MCP `2025-06-18` over stdio (one JSON-RPC message per line), so the
engine starts it:

```sh
batiyao-engine selftest -- /absolute/path/to/videomcp   # first: every combination the tools claim (engine 0.21.0 and later)
batiyao-engine add -- /absolute/path/to/videomcp
# if the engine's PATH may not find ffmpeg, say where it is:
batiyao-engine add -- /absolute/path/to/videomcp -ffmpeg /opt/homebrew/bin/ffmpeg
batiyao-engine check     # sample calls, checked the way Batiyao checks them
batiyao-engine list
```

**Keep it to yourself.** It's a test tool. In Settings → AI engines on
batiyao.com, set both tools to **Just for me** (and leave them free) so
nobody else is sent a title card instead of a real video.

### Flags and environment

| Flag | Env | Default | What |
|---|---|---|---|
| `-ffmpeg PATH` | `FFMPEG` | `ffmpeg` on `PATH` | The ffmpeg to run. The engine starts a server with the PATH of the shell that added it. |
| `-font PATH` | `VIDEOMCP_FONT` | see below | Font for title cards (`.ttf`/`.otf`/`.ttc`). When set, it is always used, so pick one that covers the scripts your users write in. |
| | `VIDEOMCP_DEBUG=1` | off | Print ffmpeg's own error lines on stderr (never people's words, which are only ever in a temporary file). |
| | `TMPDIR` | system temp | Where the per-call temporary folders go. |

Without `-font`, a prompt in Latin, Greek or Cyrillic is drawn in the first
font that exists of: Arial Unicode (macOS), Helvetica, Noto Sans, DejaVu
Sans, Liberation Sans, or Arial/Segoe UI (Windows). A prompt in any other
script makes ffmpeg ask fontconfig for a font that has those very
characters. Burmese, Devanagari, Chinese, Ethiopic and Arabic all render on
macOS (`tests/scripts.py`). Right-to-left lines come out in left-to-right
word order unless your ffmpeg is built with libfribidi.

If ffmpeg can't be found or lacks what's needed, the server prints why on
stderr and exits 1 before speaking any MCP.

## Behaviour that follows the rules

- **Keep nothing.** Each call gets a fresh `videomcp-*` folder (0700) under
  `TMPDIR`. The inputs, the prompt (written there for ffmpeg's `drawtext`),
  and the result are deleted before the answer is sent. They're also deleted
  on cancel, timeout or SIGTERM. At start, folders a killed run left behind
  (older than 19 minutes) are removed. Nothing about a call is logged.
- **Each call stands alone.** No state between calls. A repeated `initialize`
  on the same stdio stream is answered again, since the engine opens a new
  session per request.
- **One render at a time.** Calls are accepted concurrently but ffmpeg runs
  one at a time.
- **Cancel.** `notifications/cancelled` stops the call's ffmpeg. The call gets
  no answer and leaves nothing behind. When stdin closes, running calls finish
  and answer, then the server exits.
- **Timeout.** 14 minutes per call (Batiyao waits 15), then `TIMEOUT`.

### Errors

Errors come back as `isError: true` with `structuredContent: {code, message}`:

| Code | When |
|---|---|
| `INVALID_INPUT` | Anything outside the published schema: missing or unknown inputs, a wrong type, `duration_s` not 5/10/15, an unknown `aspect_ratio`, `end_image` with `frame: "last"`, bad base64, bytes that aren't PNG/JPEG/WebP or can't be decoded, a file over 100 MB, `reference_images` empty or over 4. |
| `UNSUPPORTED` | 3 or 4 `reference_images` (the capability allows 4, this tool takes 2), a picture more than 45:1, an unknown tool name. |
| `TOO_LARGE` | A picture over 16384 px on a side. |
| `TIMEOUT` | Over 14 minutes. |
| `INTERNAL` | ffmpeg failed for another reason. |

## Tests

`tests/` drives the binary over stdio the way the docs say the engine does.
Test pictures are made with ffmpeg in `testdata/`. Outputs go to `out/`.

```sh
DOCS=/path/to/AI-Engine/docs/capabilities python3 tests/run.py ./videomcp testdata out   # 16 videos, 18 error cases, schema equality
python3 tests/extra.py ./videomcp testdata out   # cancel, SIGTERM, missing ffmpeg, odd shapes, timing
python3 tests/scripts.py ./videomcp out           # title cards in 6 scripts -> out/sheet-scripts.png
FFMPEG=$PWD/tests/ffmpeg-notext.sh NOTEXT_MODE=hide ./videomcp   # pretend drawtext is missing (or NOTEXT_MODE=fail)
```

`run.py` checks every video with ffprobe (length, frames, size, codec). It
also measures the opening and closing frames against the input pictures
(PSNR), and checks that a generate video's opening frame isn't a reference.
See `NOTES.md` for what the docs left open and what this server assumed.
