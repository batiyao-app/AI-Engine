# rendermcp: a Batiyao template renderer (`template.render`)

`rendermcp` is an MCP server for Batiyao's `template.render` kind (Tool Spec
1.13). It draws any batiyao-layout/1 template as Batiyao's apps do, for people
who ask Batiyao to make a template for them ("Make it for me") rather than
their phone. It uses ffmpeg and libass and needs no AI model, so any partner
machine, with or without a GPU, can run it.

Batiyao sends the layout, every file and shared font it names (inline), the
person's values and any steps' results, and asks for `video` or `picture`.
The tool answers one MP4 (the canvas's size, frame rate and length, with the
music) or one JPEG (the picture version). Batiyao charges the person a fixed
render fee for this kind and pays it to the machine that renders, whatever the
tool's own price.

- MCP `2025-06-18` over stdio, one JSON-RPC message per line: `initialize`,
  `ping`, `tools/list`, `tools/call` and `notifications/cancelled`.
- One tool, `template_render`, tagged `batiyao/kind` `template.render` and
  `batiyao/model` `ffmpeg-libass`. Its `inputSchema` is the published one,
  taken from the `spec` package, so it never drifts.
- Go, using the repository's `spec` package for the schema, plus ffmpeg with
  libass (the `ass` filter) and an H.264 encoder (libx264, or VideoToolbox on
  a Mac).

## Run it

```bash
go build -o rendermcp .
batiyao-engine selftest -- /abs/path/rendermcp
batiyao-engine add -- /abs/path/rendermcp
```

`selftest` draws every sample layout in `spec/v1/samples/templates/valid` as a
video and as a picture, with Batiyao's shared fonts. The engine fetches them
once from Batiyao's public font list, keeps them in its home and checks them by
SHA-256. To test offline, set `BATIYAO_FONTS_DIR` to a folder of `<id>.ttf`
files, named by the font's id (`noto-sans-devanagari-bold.ttf`). The engine's
own copies are named by SHA-256, so make a folder of links named by id to reuse
them.

Flags: `-ffmpeg PATH`, `-workdir DIR` (each call's temporary folder; letters,
digits and `/ . _ + -` only), `-timeout`, `-parallel` (calls drawn at once,
default 1), `-quiet`, `-print-tools`, and `-render ARGS.json -o OUT` to draw one
call from a file of `tools/call` arguments. `RENDERMCP_KEEP=1` keeps each call's
work folder, for debugging.

## How it draws

It follows [Drawing a layout](../../spec/README.md#drawing-a-layout) and draws
the way the apps' own export does. Each layer is drawn on its own as a picture
of its box, then laid over the background where its box is, coming on and going
off as the layout says.

- **Background:** it is scaled to cover the canvas and cropped about its centre. A video plays once and holds its last frame. With no background the canvas is white.
- **Photo:** it is cropped to cover its frame with the focus 40% down, cut to a circle, a rounded box (radius 12% of the shorter side) or the box, with its `border` inside the edge. This renderer makes no cut-outs, so a photo with `cutout` `preferred` uses its `fallback_frame`, as the spec allows.
- **Picture and video layers:** the whole picture or video sits centred in its box, as large as fits. The picture version draws no video layer, as the apps do.
- **Words:**
  - Each `{key}` is filled in, and when a key is missing the layer is drawn as its `when_missing` says. With no `when_missing`, the gap is tidied away.
  - The words are fitted from `max_px` down to `min_px`, on one line and then on more, up to `max_lines`. Failing that, they go at `min_px` with the last line cut short with "…".
  - libass shapes them with the font itself (HarfBuzz), with the font's kerning on as on the phones, so Devanagari conjuncts and Myanmar stacking come out right.
  - Each font is named to libass by its full name (name ID 4): libass finds a TrueType font by its family or full name, and by its PostScript name only if it is CFF. libass's own report of the font it chose is checked for every font: a font it didn't find would otherwise fall back to a system font (Helvetica, DejaVu Sans) without an error, so the call fails instead.
  - Widths come from libass too: each word is drawn alone once and its ink measured.
  - A `shadow` is the same words in its colour, moved and blurred, beneath.
  - People's words reach ffmpeg only inside ASS files, never on a command line, and braces and backslashes in them are escaped.
- **Entrances and exits:** `fade`, `pop` (with its overshoot), `slide_up` and `fade` out follow the spec's curves and timings, worked out for every frame. `typewriter` reveals the letters (grapheme clusters) in order, in place, at the spec's pace.
- **Music:** it plays from `start_ms` to `end_ms` (or for the canvas's length), at `gain`, with its fades, encoded as AAC. With no music the video has no sound track.
- **Output:** H.264 (avc1), yuv420p, faststart, at the canvas's size, `fps` and `duration_ms`. The picture version is a JPEG of the background at `still_at_ms`, with every layer as it stands once fully on.

## Tests

```bash
go test .
BATIYAO_FONTS_DIR=/path/to/fonts RENDER_OUT=/tmp/renders go test -run TestRenderSamples -v .
```

The first runs the rules: filling words, letters, motion and fitting. The second
draws every sample layout both ways and checks each result as `selftest` does,
keeping them in `RENDER_OUT`.
