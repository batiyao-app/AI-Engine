# Batiyao AI Engine Tool Spec v1

Every instance speaks the same tool kinds, with the same inputs and outputs, so Batiyao's apps behave the same whoever runs the work. The JSON schemas in [`v1/`](v1/) are the spec; this page is generated from them.

## Requests

A request is `{"kind": "image.generate", "spec": "1.0", "inputs": {...}}`. Inputs are a closed set: anything not listed is refused. Files are always links Batiyao gives, on `https://api.batiyao.com/`, valid for 24 hours; they are the person's own prepared files (location removed and re-encoded on their device) or earlier results in the same request.

Versions only add: a new input or kind is a minor version (1.1); a breaking change is a new kind name.

**Optional inputs** (since 1.4). An input marked `"x-batiyao-optional": true` may be left out of a tool's inputSchema. A tool that lists it takes it; Batiyao sends it only to tools that list it. An optional input is never required. The first is `video.animate`'s `end_image`.

## Tool kinds

| Kind | Family | Reference | Priced per |
| --- | --- | --- | --- |
| [`text.generate`](#textgenerate) | text | no | 1,000 tokens |
| [`text.transform`](#texttransform) | text | yes | 1,000 tokens |
| [`image.generate`](#imagegenerate) | image | no | image |
| [`image.edit`](#imageedit) | image | yes | image |
| [`video.generate`](#videogenerate) | video | no | second of output |
| [`video.animate`](#videoanimate) | video | yes | second of output |
| [`video.restyle`](#videorestyle) | video | yes | second of output |
| [`audio.speech`](#audiospeech) | audio | no | 100 characters |
| [`audio.voice`](#audiovoice) | audio | yes | 100 characters |
| [`audio.transcribe`](#audiotranscribe) | audio | yes | minute of input |
| [`audio.separate`](#audioseparate) | audio | yes | minute of input |
| [`music.generate`](#musicgenerate) | music | no | second of output |
| [`music.extend`](#musicextend) | music | yes | second of output |
| [`music.restyle`](#musicrestyle) | music | yes | second of output |

### text.generate

Write text from a prompt: answers, writing, captions.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, up to 20,000 characters |
| `language` | no | language tag (en, hi, pt-BR) |
| `max_tokens` | no | number 1–8192 (default 1024) |

Returns: text.

### text.transform

Change the person's text, document or picture by an instruction: translate, summarise, rewrite, describe a picture.

| Input | Required | Accepts |
| --- | --- | --- |
| `instruction` | yes | text, up to 4,000 characters |
| `text` | no | text, up to 100,000 characters |
| `files` | no | list of document or picture file, 1–4 |
| `language` | no | language tag (en, hi, pt-BR) |
| `max_tokens` | no | number 1–8192 (default 1024) |

At least one of `text` or `files` is required.

Returns: text.

### image.generate

Make pictures from a prompt.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, up to 2,000 characters |
| `negative_prompt` | no | text, up to 1,000 characters |
| `aspect_ratio` | yes | 1:1, 4:5, 9:16 or 16:9 |
| `count` | no | number 1–4 (default 1) |
| `seed` | no | whole number |
| `style` | no | text, up to 60 characters |

Returns: one file per `count` (image/png, image/jpeg).

### image.edit

Change the person's picture by a prompt: restyle, change, extend, upscale or remove the background.

| Input | Required | Accepts |
| --- | --- | --- |
| `images` | yes | list of picture file, 1–4 |
| `prompt` | yes | text, up to 2,000 characters |
| `operation` | no | change, restyle, extend, upscale, remove_background (default "change") |
| `mask` | no | picture file |
| `strength` | no | number 0–1 (default 0.6) |
| `seed` | no | whole number |

Returns: 1 file (image/png, image/jpeg).

### video.generate

Make a short video from a prompt.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, up to 2,000 characters |
| `duration_s` | yes | 5, 10, 15 |
| `aspect_ratio` | yes | 1:1, 4:5, 9:16 or 16:9 |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.animate

Animate the person's picture into a short video: the picture as its first or last frame, or, with end_image, a video that starts on the picture and ends on the second one.

| Input | Required | Accepts |
| --- | --- | --- |
| `image` | yes | picture file |
| `end_image` | no, optional for tools (1.4) | picture file: the video ends on it |
| `frame` | no | first, last (default "first"); only first with `end_image` |
| `prompt` | yes | text, up to 2,000 characters |
| `duration_s` | yes | 5, 10, 15 |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.restyle

Restyle the person's own clip (at most 30 seconds) by a prompt.

| Input | Required | Accepts |
| --- | --- | --- |
| `video` | yes | video file |
| `prompt` | yes | text, up to 2,000 characters |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### audio.speech

Read text aloud in a voice from Batiyao's voice list.

| Input | Required | Accepts |
| --- | --- | --- |
| `text` | yes | text, up to 1,200 characters |
| `voice` | yes | text |
| `language` | yes | language tag (en, hi, pt-BR) |
| `speed` | no | number 0.5–2 (default 1) |

Returns: 1 file (audio/mpeg).

### audio.voice

Read text aloud in the person's own voice. The sample is recorded live in the Batiyao app; never an uploaded clip of someone else.

| Input | Required | Accepts |
| --- | --- | --- |
| `text` | yes | text, up to 1,200 characters |
| `voice_sample` | yes | audio file |
| `language` | yes | language tag (en, hi, pt-BR) |

Returns: 1 file (audio/mpeg).

### audio.transcribe

Turn speech in the person's recording into text.

| Input | Required | Accepts |
| --- | --- | --- |
| `audio` | yes | audio file |
| `language` | no | language tag (en, hi, pt-BR) |

Returns: text.

### audio.separate

Split the person's own track into vocals, drums, bass and other.

| Input | Required | Accepts |
| --- | --- | --- |
| `audio` | yes | audio file |
| `stems` | yes | list of vocals, drums, bass, other, 1–4 |

Returns: one file per stem (audio/mpeg).

### music.generate

Make music from a prompt, with or without lyrics.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, up to 2,000 characters |
| `duration_s` | yes | number 5–120 |
| `lyrics` | no | text, up to 3,000 characters |
| `instrumental` | no | true or false (default false) |
| `seed` | no | whole number |

Returns: 1 file (audio/mpeg).

### music.extend

Continue the person's own track, or one from Batiyao's music library.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `prompt` | no | text, up to 2,000 characters |
| `duration_s` | yes | number 5–120 |

Returns: 1 file (audio/mpeg).

### music.restyle

Give the person's own track, or one from Batiyao's music library, a new style or new vocals.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `prompt` | yes | text, up to 2,000 characters |
| `keep_vocals` | no | true or false (default true) |

Returns: 1 file (audio/mpeg).

## Voices

`audio.speech` names one voice from [`voices.json`](v1/voices.json): `female-1` to `female-5` and `male-1` to `male-5`. Each engine maps the id to a voice of its own; one that doesn't have it answers `UNSUPPORTED`. Ids are only ever added.

The engine's own CPU speech (Supertonic 3) has all ten and speaks 31 languages: ar, bg, cs, da, de, el, en, es, et, fi, fr, hi, hr, hu, id, it, ja, ko, lt, lv, nl, pl, pt, ro, ru, sk, sl, sv, tr, uk, vi.

## Results, offers and errors

- [`result.json`](v1/result.json): the text and files an instance returns, each file with its SHA-256, and the model that made it (name, version and hash).
- [`offer.json`](v1/offer.json): what an instance offers for a kind: model, price per unit in thousandths of a BuckBuck, limits, typical time, and whether a seed makes results repeatable.
- [`error.json`](v1/error.json): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT`, `TOO_LARGE`, `TIMEOUT` or `INTERNAL`, with a sentence.

## References

- `audio.voice` uses only the person's own voice, recorded live in the Batiyao app.
- Edits and animations of real people pass Batiyao's moderation before anyone sees them.
- `music.extend`, `music.restyle` and `video.restyle` take only the person's own recordings or tracks from Batiyao's music library.
- Children never send references.
- Every output carries a machine-readable AI-generated label (C2PA content credentials), added by Batiyao.
