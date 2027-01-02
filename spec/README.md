# Batiyao AI Engine Tool Spec v1

Every instance speaks the same tool kinds, with the same inputs and outputs, so Batiyao's apps behave the same whoever runs the work. The JSON schemas in [`v1/`](v1/) are the spec (version 1.24, in [`index.json`](v1/index.json)); this page describes them, and a test checks that it lists every kind and every input.

## Requests

A request is `{"kind": "image.generate", "spec": "1.0", "inputs": {...}}`. Inputs are a closed set: anything not listed is refused. Files are always links Batiyao gives, on `https://api.batiyao.com/`, valid for 24 hours; they are the person's own prepared files (location removed and re-encoded on their device) or earlier results in the same request.

Every kind also takes an optional `model` (since 1.1): the model to run, as an instance names it in its tools (for example `flux-2-klein-9b`). Batiyao then sends the request only to an instance offering that kind with that model; without it, any model offering the kind may run it. It only chooses the tool: a tool's inputSchema leaves `model` out (the capability pages show it without), and the engine never passes it on.

Versions only add: a new input or kind is a minor version (1.1); a breaking change is a new kind name.

**Optional inputs** (since 1.4). An input marked `"x-batiyao-optional": true` may be left out of a tool's inputSchema. A tool that lists it takes it; Batiyao sends it only to tools that list it. An optional input is never required. The first is `video.animate`'s `end_image`.

**Inputs that come together** (since 1.22). Some optional inputs are never sent without each other: a kind says so with JSON Schema's `dependentRequired` on its inputs, and a request with one of them alone is refused. A tool lists all of them or none; one that lists only some is still offered, and is sent none of them. `Partners` lists them. The first are `music.accompany`'s `reference` and `reference_use`.

**Other names** (since 1.15). Next to an optional input, `x-batiyao-other-names` lists names tools often give the same thing (`end_image`: `last_image`, `last_frame`, `image_tail`, …; `reference_images`: `references`, `ref_images`, …). Batiyao never treats another name as the input: whether a model really ends on that picture is something only its provider knows. It only tells the provider, as a note (below).

**Listing notes** (since 1.15). `ListingNotes` works out what Batiyao tells a provider about how a machine's tools are listed (PLATFORM_REQUIREMENTS §161, part A), from the tools in its hello, in order, and the Tool Spec version its hello says: `TOOL_NOT_LISTED` (act: the tool doesn't fit its kind, with why, or is a supplier's look, not offered yet), `SAME_MODEL_TWICE` (act: a later tool with an earlier one's kind and model; only the first is listed), `META_NOT_READ` (since 1.19; advice: a listed tool's `batiyao/time`, `batiyao/longest_s` or (since 1.23) `batiyao/context` can't be read, with why; the tool is offered without it), `INPUT_INCOMPLETE` (since 1.22; advice: a listed tool lists an optional input without one it always comes with, so it is sent neither), `INPUT_OTHER_NAME` (advice: no tool of a kind takes an optional input, and one has it under another name), `INPUT_NOT_TAKEN` (info: no tool of a kind takes an optional input, one note per kind and input, and only one, about the first, for inputs that come together; fine if the model can't do it) and `ENGINE_BEHIND` (advice: the engine reads an older Tool Spec; `batiyao-engine update`). Notes are advice only: they never change how a tool is listed or chosen. Batiyao and the engine's `add` and `selftest` run the same function, and [`samples/notes`](v1/samples/notes/) holds machines with the notes each must get.

- **Which tools count:** the `INPUT_*` notes look only at listed tools (ones that fit their kind, without the second of a same-model pair), and not at `template` tools. A kind with no listed tool gets none.
- **Another name** matches an input of the tool's own inputSchema that isn't one of the kind's, ignoring case, `_` and `-` (`lastFrame` is `last_frame`). For a kind and input, `INPUT_OTHER_NAME` (one per tool that has another name) comes instead of `INPUT_NOT_TAKEN`, never both. An input that an `INPUT_INCOMPLETE` says is missing gets neither.
- **Order:** the tools' own notes (`TOOL_NOT_LISTED`, `SAME_MODEL_TWICE`, `META_NOT_READ`, `INPUT_INCOMPLETE`) in hello order, then kind by kind in name order, each kind's optional inputs in name order (and `INPUT_OTHER_NAME` notes in hello order), and `ENGINE_BEHIND` last. `ENGINE_BEHIND` compares the hello's major.minor with Batiyao's Tool Spec ([`index.json`](v1/index.json)), and Batiyao shows it only when a newer signed engine release exists, so there is something to update to.
- **A note** is `{code, level, kind, model, tool, about, text}`: `kind`, `model` and `tool` are left out where they don't apply (`INPUT_NOT_TAKEN` is about a kind; `ENGINE_BEHIND` about the machine). `about` is `{"problem"}` for `TOOL_NOT_LISTED`, `{"listed"}` (the tool that is listed) for `SAME_MODEL_TWICE`, `{"meta", "problem"}` for `META_NOT_READ`, `{"input", "missing"}` for `INPUT_INCOMPLETE`, `{"input", "found"}` for `INPUT_OTHER_NAME`, `{"input"}` for `INPUT_NOT_TAKEN` and `{"engine", "batiyao"}` for `ENGINE_BEHIND`. `text` is the English sentence; Batiyao may word it differently.

**List limits** (since 1.5). A tool may cap an optional list input by giving it a lower `maxItems` in its inputSchema (at least the list's `minItems`, at most the spec's `maxItems`). Batiyao sends it no more items than that. The first is `video.generate`'s `reference_images`.

**Narrowed values** (since 1.8). An input marked `"x-batiyao-narrowable": true` is a set of values of which a tool may take only some: it gives the input a shorter `enum` in its inputSchema (at least one value, each one the spec's). Batiyao sends it only requests with one of those values. They are `duration_s` in `video.animate` and `video.generate`, `aspect_ratio` in `image.generate`, `video.generate`, `video.motion` and `video.speak`, since 1.16 `frame` in `video.animate`, and since 1.22 `reference_use` in `music.accompany`. A model that makes 5-second clips lists `"enum": [5]`. Only the `enum` narrows: the input's other keywords may stay as published or go, but a `default` is never changed.
- **An input with a default** (`frame`: `first`) means its default when a request leaves it out, never an unknown value. So a narrowed one keeps its default in the enum: `"enum": ["last"]` is refused. A video.animate tool that can't close a video on the picture lists `"frame": {"type": "string", "enum": ["first"], "default": "first"}`, and should: otherwise Batiyao sends it `frame` last, which it can only answer `UNSUPPORTED`, and `selftest` fails. A model that can only close a video on the picture, never open on it, can't be a video.animate tool, since every request that leaves `frame` out asks it to open on the picture.
- **Inputs without one:** `duration_s` and most `aspect_ratio`s are always sent. A left-out `aspect_ratio` (`video.motion`, `video.speak`) fits any tool.
- **Trying it:** `add` sends a tool its sample with a value it lists. `selftest` sends each value it lists once, and each `frame` by name, never left out.
- **Refused:** a tool that breaks these rules isn't enrolled (`add` says why) and isn't listed (`TOOL_NOT_LISTED`, with the same sentence).
- **Versions:** Batiyao, once on 1.16, reads a narrowed `frame` from the tool's own schema whatever the engine's version. An engine with Tool Spec 1.16 (0.27.0 and later) also checks it and tries only the frames listed; an older one enrols it but its `selftest` still tries `last`.

`Choices` gives what a tool narrowed, `Default` an input's default, and `Fits` refuses a request with a value the tool left out.

**Text limits** (since 1.18). A tool says how much text it takes. An input marked `x-batiyao-longest` has a usual length, its published `maxLength`; a tool states its own by giving the input another `maxLength` in its inputSchema, less or more than the usual one, up to `x-batiyao-longest`. Batiyao never sends it more than that, and shows people the number for the tool they picked. It is the same in every capability that takes the person's words:

| Input | Where | Usually | At most |
| --- | --- | --- | --- |
| `prompt` | every image, video and music capability that has one | 2,000 | 5,000 |
| `lyrics` | the music capabilities that have them | 3,000 | 5,000 |
| `text` | `audio.speech`, `audio.voice` | 1,200 | 5,000 |
| `prompt` | `text.generate` | 20,000 | 400,000 (100,000 before 1.23) |
| `instruction` | `text.transform` | 4,000 | 5,000 |
| `text` | `text.transform` | 100,000 | 100,000 |

- **State what your model really reads.** A music model that reads 1,000 characters of style and 5,000 of words lists `"prompt": {"type": "string", "minLength": 1, "maxLength": 1000}` and `"lyrics": {"type": "string", "maxLength": 5000}`. A tool that states no `maxLength` takes the usual length, and so does one that keeps the published schema.
- **The numbers:** a whole number, 100 or more. One above `x-batiyao-longest` counts as that. A tool with a smaller number, or one that isn't whole, isn't enrolled (`add` says why) and isn't listed (`TOOL_NOT_LISTED`). It is read from the input itself, not from inside an `anyOf` or a `$ref`; `selftest` says so when it finds one there. `x-batiyao-longest` itself may stay in a tool's schema or go.
- **Characters** are Unicode code points, as JSON Schema counts them, in any script.
- **Several scripts, one number.** State the largest number your model reads in the script it reads best, usually English, also when it reads less in another. Many models count tokens, and some scripts need more of them: 2,000 tokens may be 8,000 letters of English and 2,200 of Hindi.
- **Never cut the person's words silently.** A text within your number that your tool still can't read whole is `INVALID_INPUT`, saying about how much it takes: "In Hindi script this takes about 2,200 characters." People may be shown that sentence. For a text in several scripts, count what your model counts.
- **One price.** A request has one price whatever its length: state only a number your price covers.
- **Templates and looks** keep each step's words to the usual lengths, so any tool of the kind that states no less can run them. A template's own slots have their own `maxLength`, on its card.
- **Trying it:** `selftest` sends a tool that states more than the usual length one text exactly that long (in English).
- **Versions:** Batiyao, once on 1.18, reads the number from the tool's own schema whatever the engine's version. Engine 0.29.0 and later also checks and tries it.

`TextLimits` gives what a tool takes in each of those inputs, `UsualTexts` the usual lengths, `TextLengths` what a request has, and `Fits` refuses a request with more than the tool takes. `CheckRequest` accepts a text as long as any tool may state.

**Time** (since 1.19). A tool says how long it usually takes, in its `_meta`, and Batiyao tells the person before they ask:

`"batiyao/time": {"fixed_s": 28, "per": {"duration_s": 0.22}}`

- **`fixed_s`** (needed, 0 to 3600): the seconds every request takes, whatever it asks for. **`per`** (optional, at most 4 inputs, each number above 0 and at most 3600): the seconds to add for one unit of an input.
- **The usual time, not the worst case:** from the call reaching the tool to its answer, with nothing else running. A tool that often starts cold counts its usual loading time in `fixed_s`.
- **Expected time** = `fixed_s` + each `per` number × that input's units. With the numbers above, a song of 80 seconds takes about 46 s and one of 360 seconds about 108.

| Input | One unit |
| --- | --- |
| `duration_s` | 1 second |
| `count` | 1 |
| a sound or a video (`audio`, `track`, `reference`, `video`, …) | 1 second of it |
| a text whose length a tool may state (`prompt`, `lyrics`, `text`, `instruction`) | 1,000 characters (900 are 0.9) |
| a list (`images`, `reference_images`, `files`, `stems`, `instruments`) | 1 item |

- **No other input may be named:** `seed`, `strength`, `bpm` or `max_tokens` say nothing about how much is made.
- **An input left out** counts as its default (`count`: 1), else as nothing. `duration_s` left out in `video.speak` is as long as what is said (`audio`, with `second_audio` added when the two speak in turn, the longer one when they speak together), and in `video.motion` as long as the video that is used.
- **Only the part that is used counts:** of `video.motion`'s video its first `duration_s` seconds (15 when left out), of `video.restyle`'s and `video.recast`'s its first 30.
- **When a job is stopped:** 5 minutes after its expected time in whole seconds, rounded up, counted from the engine handing the call to the tool; a break in the connection doesn't add to it. Batiyao corrects a tool's numbers by what it measures (all of them times the middle of measured ÷ stated over its last 100 finished jobs, from the 5th on) and shows people the corrected time; when that says longer, the longer time counts, and a shorter one never makes the limit shorter. A tool that states no time has 15 minutes.
- **`"batiyao/longest_s": {"audio": 30}`** says the longest sound or video the tool takes, in seconds (5 or more), for any input that is one. The number is for that one file, not for two together or the finished video. Batiyao sends nothing longer; half a second over still counts as fitting, for every file (a sound cut at 30 s comes out at 30.04). An input it doesn't name takes any length Batiyao takes.
- **A statement that can't be read** is left out, with a `META_NOT_READ` note. It never takes the tool off.
- **Versions:** both reach Batiyao from engine 0.29.0 on. An older engine doesn't pass them on, so its tools keep the 15 minutes.

`ToolTime` and `ToolLongest` read the two, `Expected` works out a request's time, `LimitSeconds` when it is stopped, `TooLong` names a file that is too long, and `TimeInputs` and `LengthInputs` list what may be named. [`samples/time`](v1/samples/time/) holds requests with the numbers every app must get, and statements that can't be read.

**Context window** (since 1.23). A `text.generate` or `text.transform` tool says how much its model reads at once, in its `_meta`, and the apps put as much of the person's conversation in a question as fits:

```json
"batiyao/context": {"window": 32768, "answer": 4096}
```

- **`window`** is the tokens one request gets on the running model, the question and its answer together: 2,048 to 2,000,000. **`answer`** is the most tokens of one answer: 1 to 8,192, and at most half the window. Both are needed, as whole numbers.
- **What one request really gets, never the number on the model's card.** A card may say 131,072 while the server runs the model with 4,096. A server with several slots shares its size among them. A model that thinks first counts its thinking too: state the window less what the thinking takes.
- **`maxLength` of `prompt` still says how much the tool is sent**, because its price covers that. A tool with a window and the usual 20,000 characters gains nothing; `add` and `selftest` say so. About 4 characters for each token of `window` less `answer` fit in English.
- **Too long for the model** is `INVALID_INPUT` with about how much it takes, as for every text. Batiyao's apps then leave out the older half of the conversation and ask once more. Never let the server cut it: the beginning goes first, without a word.
- **`max_tokens`** is never above `answer` from Batiyao's apps. A tool that gets more writes at most `answer`, and one that gets none writes at most 1,024, or `answer` when that is less.
- **It is tried.** `add` and `selftest` send a text of up to 85% of the window (or of the tool's `maxLength`, when that is less), in short English words, with one code word at its very beginning and one in the middle, and ask for both. In `selftest` an answer without them is a failed case. A window larger than that text fills isn't proven: `selftest` says how many tokens it sent. `add` enrols the tool without its window and says why; it doesn't try an external model, where each long text costs its owner.
- **Without it** nothing changes: Batiyao's apps send at most the usual 20,000 characters, or the tool's own number when that is less.
- **A statement that can't be read** is left out, with a `META_NOT_READ` note. It never takes the tool off.
- **Versions:** it reaches Batiyao from engine 0.33.0 on. To an engine that reads an older Tool Spec, Batiyao never sends a `prompt` over 100,000 characters.

`ToolContext` reads it, `ContextCase` makes the long text and `LostWords` checks the answer, and `WindowUnused` says when a window brings nothing. `EstimateTokens` counts a text's tokens about as every app does, without the model's word list: a third for each of the letters a to z and A to Z, and 1 for every other character but the space. [`samples/context`](v1/samples/context/) holds statements that can and can't be read, and texts with the number every app must get.

**Languages** (`"*"` and the table since 1.20). A tool may say in its `_meta` which languages it knows: `"batiyao/languages": ["hi", "my"]` is only these, `["*"]` is any language, and without it the tool hasn't said, which means neither all nor none. Codes are ISO 639-1, or ISO 639-3 for a language without a two-letter code; Mandarin is `zh` and Filipino is `tl`; no regions or scripts. A request that says `cmn` or `fil` counts as those, and the engine gives the tool the code it lists. It is one list, the languages a person may pick for the tool:

| Kind | The list is |
| --- | --- |
| `audio.speech`, `audio.voice` | the languages it speaks |
| `audio.transcribe` | the languages it hears; it writes in the same one |
| `text.generate`, `text.transform` | the languages it answers in; it reads at least those |
| `music.generate`, `music.extend`, `music.repaint`, `music.restyle`, `music.layer`, `music.accompany` | the languages of the words it sings; nothing about songs without words |
| `video.speak` | the languages of the voices it moves lips to |
| `template` | the language of the template's own words |
| every other kind | left out; an app ignores one that is there |

- **Where it comes from:** the model's own documentation, or the provider's for that exact model. Never a model's name, and never a guess.
- **Said, not proved:** `add` tries one language, where the kind's sample names one. An app says "says it knows", never "checked".
- **A request** that names a `language` goes to the tools that list it, that say any, or that haven't said. When there are none, Batiyao answers `400 INVALID_INPUT` with `"reason": "LANGUAGE"` and the `languages` on offer.
- **Versions:** `"*"` needs engine 0.30.0 or later; an older one refuses the tool.

`Languages` reads a tool's list, `LanguagesMean` says what it is about, and `TryLanguage` is the one a self-test uses.

## Tool kinds

A tool's price is per request, whatever its length or count (since 1.6, as Batiyao always charged).

| Kind | Family | Reference |
| --- | --- | --- |
| [`text.generate`](#textgenerate) | text | no |
| [`text.transform`](#texttransform) | text | yes |
| [`image.generate`](#imagegenerate) | image | no |
| [`image.edit`](#imageedit) | image | yes |
| [`video.generate`](#videogenerate) | video | no |
| [`video.animate`](#videoanimate) | video | yes |
| [`video.restyle`](#videorestyle) | video | yes |
| [`video.recast`](#videorecast) | video | yes |
| [`video.speak`](#videospeak) | video | yes |
| [`video.motion`](#videomotion) | video | yes |
| [`audio.speech`](#audiospeech) | audio | no |
| [`audio.voice`](#audiovoice) | audio | yes |
| [`audio.transcribe`](#audiotranscribe) | audio | yes |
| [`audio.separate`](#audioseparate) | audio | yes |
| [`music.generate`](#musicgenerate) | music | no |
| [`music.extend`](#musicextend) | music | yes |
| [`music.restyle`](#musicrestyle) | music | yes |
| [`music.repaint`](#musicrepaint) | music | yes |
| [`music.layer`](#musiclayer) | music | yes |
| [`music.accompany`](#musicaccompany) | music | yes |
| [`template`](#template) | template | yes |
| [`template.render`](#templaterender) | template | yes |

### text.generate

Write text from a prompt: answers, writing, captions.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, usually up to 20,000 characters |
| `language` | no | language tag (en, hi, pt-BR) |
| `max_tokens` | no | number 1–8192 (default 1024) |

Returns: text.

### text.transform

Change the person's text, document or picture by an instruction: translate, summarise, rewrite, describe a picture.

| Input | Required | Accepts |
| --- | --- | --- |
| `instruction` | yes | text, usually up to 4,000 characters |
| `text` | no | text, up to 100,000 characters (a tool may take less) |
| `files` | no | list of document or picture file, 1–4 |
| `language` | no | language tag (en, hi, pt-BR) |
| `max_tokens` | no | number 1–8192 (default 1024) |

At least one of `text` or `files` is required.

Returns: text.

### image.generate

Make pictures from a prompt.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, usually up to 2,000 characters |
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
| `prompt` | yes | text, usually up to 2,000 characters |
| `operation` | no | change, restyle, extend, upscale, remove_background (default "change"). Its description tells an AI filling it what each means: `change` is any edit asked for, a new background included; `remove_background` only cuts the subject out, with nothing behind it |
| `mask` | no | picture file |
| `strength` | no | number 0–1 (default 0.6) |
| `seed` | no | whole number |

Returns: 1 file (image/png, image/jpeg).

### video.generate

Make a short video from a prompt, or from a prompt and reference pictures of who or what should appear; the video doesn't open or close on a reference used unchanged.

| Input | Required | Accepts |
| --- | --- | --- |
| `prompt` | yes | text, usually up to 2,000 characters |
| `reference_images` | no, optional for tools (1.5) | list of picture file, 1–4: guide who or what appears; the video doesn't open or close on one used unchanged |
| `duration_s` | yes | 5, 10, 15 |
| `aspect_ratio` | yes | 1:1, 4:5, 9:16 or 16:9 |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.animate

Animate the person's picture into a short video that opens on the picture itself (or closes on it, with frame last), or, with end_image, opens on the picture and closes on the second one. The pictures are literal frames, not references for who appears: a model that only uses pictures as references (reference-to-video) belongs in `video.generate` with `reference_images`.

| Input | Required | Accepts |
| --- | --- | --- |
| `image` | yes | picture file: the video's literal first frame (last, with `frame` last) |
| `end_image` | no, optional for tools (1.4) | picture file: the video's literal last frame (another shape is fitted inside the frame, never stretched) |
| `frame` | no | first, last (default "first"); only first with `end_image`; a tool may narrow it to first (1.16) |
| `prompt` | yes | text, usually up to 2,000 characters |
| `duration_s` | yes | 5, 10, 15 |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.restyle

Restyle the person's own clip by a prompt. The result covers the whole clip, or its first 30 seconds when it is longer; a longer clip is never refused.

| Input | Required | Accepts |
| --- | --- | --- |
| `video` | yes | video file |
| `prompt` | yes | text, usually up to 2,000 characters |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.recast

Since 1.17. Put the person in the picture in the place of a person in the video (recast). The video's place, camera, other people and sound stay; only that person changes, taking at least the picture's person's face (and their hair and clothes where the model can) and keeping the replaced person's movements and expressions. This is not `video.motion`, which makes a new video in the picture's own place.
- **Who:** the person `who` names, or without it the main person, the one most in view; when several match, the one most in view of them. The prompt says what else to keep or change, and never picks the person.
- **Length and look:** at most the video's first 30 seconds are used, and a longer video is never refused. The result covers the whole video or those 30 seconds, in the video's shape (short side at least 720) and frame rate (within 24 to 30 fps), with the video's own sound; a video without sound stays without sound.
- **UNSUPPORTED**, in a plain sentence that doesn't repeat the person's words: the video has nobody to replace, nobody matches `who`, or the video is longer than the model can do. A tool never replaces somebody else.
- **Marks:** a tool adds no AI mark of its own. Batiyao draws a visible "Made with AI" into the result and encodes it once more, so return good quality, without heavy compression of your own; the sound is copied as it is. Results of `add` and `selftest` stay on the machine and carry no mark.
- **Engines:** it needs an engine with Tool Spec 1.17 (0.27.0 and later); an older engine doesn't know the kind and doesn't list the tool.
- **Trying it:** `add` and `selftest` send an invented woman in front of a busy market (`person-market.jpg`) to put in the place of an invented man walking toward the camera and waving in a plain studio (`walk.mp4`, 2.5 s, no sound), with `who` "the man walking toward the camera" where the tool lists it. Nobody in them exists: they were made with AI, as [`v1/samples/media/README.md`](v1/samples/media/README.md) says. `selftest` checks that the result keeps the studio: the edges of its frames, where the man never comes, must match the video's.

| Input | Required | Accepts |
| --- | --- | --- |
| `image` | yes | picture file: the person who takes the place |
| `video` | yes | video file: the recording a person is replaced in (its first 30 seconds) |
| `prompt` | yes | text, usually up to 2,000 characters |
| `who` | no, optional for tools (1.17) | text, up to 200 characters, in the person's words and language: which person to replace ("the man on the left"). A tool lists it only if it can pick one person among several by words; Batiyao sends a request with `who` only to tools that list it, never without it to another |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.speak

Since 1.2. A person in the picture speaks or sings the recording, lip-synced; the recording is the soundtrack. One or two speakers.

| Input | Required | Accepts |
| --- | --- | --- |
| `image` | yes | picture file: the person (both people side by side, for two speakers), face inside the frame |
| `audio` | yes | audio file: speaker 1's speech or singing, which becomes the soundtrack |
| `second_audio` | no | audio file: a second speaker's track |
| `speakers` | no | sequence, together (default "sequence"): with two tracks, one after the other or both on one timeline |
| `layout` | no | left_right, right_left (default "left_right"): which side speaker 1 is on |
| `prompt` | yes | text, usually up to 2,000 characters: the person, their manner and the scene |
| `aspect_ratio` | no | 1:1, 4:5, 9:16 or 16:9 |
| `duration_s` | no | number up to 60, at most the audio's length (default the whole audio); an engine refuses more than its own limit |
| `seed` | no | whole number |

Returns: 1 file (video/mp4).

### video.motion

Since 1.2. The person in the picture performs the movements of the video (motion copy).

| Input | Required | Accepts |
| --- | --- | --- |
| `image` | yes | picture file: the person who performs |
| `video` | yes | video file: the movements to copy |
| `prompt` | yes | text, usually up to 2,000 characters |
| `aspect_ratio` | no | 1:1, 4:5, 9:16 or 16:9 |
| `duration_s` | no | number up to 15 |
| `seed` | no | whole number |

The result is as long as `video`, at most `duration_s`, or 15 s when it's left out: of a longer video, its first `duration_s` seconds (15 when left out) are used, and it is never refused.

Returns: 1 file (video/mp4).

### audio.speech

Read text aloud in a voice from Batiyao's voice list.

| Input | Required | Accepts |
| --- | --- | --- |
| `text` | yes | text, usually up to 1,200 characters |
| `voice` | yes | text |
| `language` | yes | language tag (en, hi, pt-BR) |
| `speed` | no | number 0.5–2 (default 1) |

Returns: 1 file (audio/mpeg).

### audio.voice

Read text aloud in the voice of a short recording. The person recorded the sample in the Batiyao app or attached it, and confirmed that it is their own voice or that they have that person's permission. Never use a sample for anything else, and keep nothing.
- **The sample** is 2 to 30 seconds of one person speaking; 5 to 20 seconds of clear speech work best. Batiyao sends nothing shorter or longer; a tool that takes less than 30 says so (`batiyao/longest_s`). Only the voice is taken from it, never its words.
- **`language`** is the language `text` is read in. The sample may be in another one.
- **`sample_text`** (since 1.21) is what is said in the sample. Many models copy a voice better with it. It is never read aloud, and it can be a little wrong: a tool never fails on it.
- **Trying it:** `add` and `selftest` send `voice.m4a` (4.8 seconds) and its words, from engine 0.31.0 on. Nobody has that voice: it was made with AI, as [`v1/samples/media/README.md`](v1/samples/media/README.md) says.
- **Engine 0.30.0** already takes a tool that lists `sample_text`, and passes the words on to it unchanged. Only its `add` and `selftest` don't know the input: they send a test tone and no words. A tool in an AI plugin gets the words from engine 0.31.0 on.

| Input | Required | Accepts |
| --- | --- | --- |
| `text` | yes | text, usually up to 1,200 characters |
| `voice_sample` | yes | audio file: the recording to take the voice from, 2 to 30 seconds |
| `sample_text` | no, optional for tools (1.21) | text, up to 1,000 characters: the words spoken in `voice_sample`, in the language they are spoken in. A tool lists it only if it takes it; Batiyao sends it only to tools that list it, and only when it knows the words |
| `language` | yes | language tag (en, hi, pt-BR): the language to speak |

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
| `prompt` | yes | text, usually up to 2,000 characters: without lyrics, a description of the song (the tool writes the words); with lyrics, the style |
| `duration_s` | yes | number 5–360 |
| `lyrics` | no | text, usually up to 3,000 characters |
| `instrumental` | no | true or false (default false); when `lyrics` are given, they are sung all the same |
| `seed` | no | whole number |
| `language` | no | the sung language (en, hi, ta); left out, automatic (1.3) |
| `bpm` | no | number 30–300 (1.3) |
| `key` | no | text, up to 20 characters, e.g. "C major" (1.3) |
| `time_signature` | no | 2, 3, 4 or 6 beats to the bar (1.3) |

Returns: 1 file (audio/mpeg).

### music.extend

Continue the person's own track, or one from Batiyao's music library.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `prompt` | no | text, usually up to 2,000 characters |
| `duration_s` | yes | number 5–120 |
| `lyrics` | no | text, usually up to 3,000 characters: words for the new part; without them it continues instrumental (1.3) |
| `seed` | no | whole number |

Returns: 1 file (audio/mpeg).

### music.restyle

Give the person's own track, or one from Batiyao's music library, a new style or new vocals.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `prompt` | yes | text, usually up to 2,000 characters |
| `keep_vocals` | no | true or false (default true) |
| `strength` | no | number 0–1 (default 0.5): 0.3 a big change, 0.8 subtle (1.3) |
| `lyrics` | no | text, usually up to 3,000 characters: new words; without them the original's are kept (1.3) |
| `seed` | no | whole number |

Returns: 1 file (audio/mpeg).

### music.repaint

Since 1.3. Remake one stretch of the person's track (3 to 90 seconds); the rest stays identical.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `start_s` | yes | number, 0 or more: where the stretch starts |
| `end_s` | yes | number: where the stretch ends |
| `prompt` | no | text, usually up to 2,000 characters |
| `lyrics` | no | text, usually up to 3,000 characters |
| `seed` | no | whole number |

Returns: 1 file (audio/mpeg), the whole song.

### music.layer

Since 1.3. Add one new part to the person's track (a bass line, strings, a backing vocal...).

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `part` | yes | vocals, backing_vocals, drums, bass, guitar, keyboard, strings, synth, percussion, brass, woodwinds, fx |
| `prompt` | yes | text, usually up to 2,000 characters: what the new part sounds like |
| `lyrics` | no | text, usually up to 3,000 characters: only for a vocal part |
| `seed` | no | whole number |

Returns: 1 file (audio/mpeg), the mixed song.

### music.accompany

Since 1.3. Build a band around a single part of the person's (an a-cappella vocal, a guitar).
- **A second sound** (since 1.22): `reference`, a hum or a piece of music for the band to use, always with `reference_use`. `melody`: the band plays its tune behind the person's own part, on the instruments; notes that clash with that part may be left out or changed. `style`: the band sounds like it, without its tune and without its words.
- **`track` leads:** it decides the key, the speed and the length, and the reference is fitted to it. `prompt` and `instruments` count as without one; where the words and the reference disagree, the words count. A voice heard in the reference is never copied.
- **Length:** at least 3 seconds (`LeastReference`); Batiyao sends none shorter. A tool that needs more repeats it. One shorter than the samples below it may answer with `INVALID_INPUT` and a sentence that says how much it needs. The longest is the tool's own `batiyao/longest_s`.
- **Trying it:** `add` and `selftest` send `hum.m4a` for `melody` and `band.m4a` for `style` (4.6 and 4.7 seconds), from engine 0.31.0 on, and don't accept a tool that refuses them. Both were computed, as [`v1/samples/media/README.md`](v1/samples/media/README.md) says.
- **Engine 0.30.0** already takes a tool that lists the two, and passes them on to it unchanged. Its `add` and `selftest` don't know them and never send them, and it says that a `batiyao/time` or `batiyao/longest_s` which names `reference` can't be read. It still passes both on as written, and Batiyao reads them. A tool in an AI plugin gets the two inputs from engine 0.31.0 on.

| Input | Required | Accepts |
| --- | --- | --- |
| `track` | yes | audio file |
| `instruments` | yes | list of parts (as in `music.layer`), 1–8 |
| `prompt` | yes | text, usually up to 2,000 characters: the style of the band |
| `lyrics` | no | text, usually up to 3,000 characters |
| `seed` | no | whole number |
| `reference` | no, optional for tools (1.22) | audio file, at least 3 seconds: a second sound for the band to use. Only with `reference_use` |
| `reference_use` | no, optional for tools (1.22) | `melody` or `style`: what `reference` is for. Only with `reference`. A tool that can do one of them lists only that one in its `enum` |

Returns: 1 file (audio/mpeg), the whole song: the band with the person's part in it.

### template

Since 1.7. Make a template's result on the supplier's machine: the person's slot values in, one finished picture or video out, at the tool's one price. Unlike every other kind, the inputs aren't a fixed list: they are the template's card's `slots` (see [Templates](#templates)). The card rides in the tool's `_meta` as `batiyao/template`, its id is the tool's `batiyao/model`, and the result is checked against the card's `output`. New template tools are reviewed before they are listed, and only adults are sent them.

| Input | Required | Accepts |
| --- | --- | --- |
| the card's slots | as the card's `slots` say | each slot's common type: picture, audio or video file, or text |

Returns: 1 file, of a type and size the card's `output` gives.

### template.render

Since 1.13. Render any batiyao-layout/1 template exactly as Batiyao's apps draw it, for a person who asks Batiyao to make it for them ("Make it for me") rather than their phone. It serves Batiyao's own templates and suppliers' alike. Batiyao charges the person the template's price, paid to its owner, plus a fixed render fee paid to the machine that renders it (a picture 0.002 BB, a video 0.005 BB): **a `template.render` tool's own price is ignored**. Draw exactly what the apps draw, as [Drawing a layout](#drawing-a-layout) says: the background and music, each layer at its time with its entrance and exit, the photo cut out or framed, the words fitted and shaped, and each missing value as its layer's `when_missing` says. Batiyao sends only layouts that pass its checks, with every file and font they name. A tool answers `INVALID_INPUT` for a file or font it can't read.

| Input | Required | Accepts |
| --- | --- | --- |
| `layout` | yes | the layout (layout.json) as JSON |
| `files` | yes | every file the layout names, by its name: picture, video or audio file |
| `fonts` | yes | every font the layout names, by its id: font file (TTF or OTF) |
| `slots` | yes | the person's values the layout draws, by slot key: picture or video file, or text up to 300 characters; a slot left out is missing |
| `steps` | no | what the template's steps made, by step id: picture or video file, or text; only for a layout that draws a step |
| `output` | yes | video, picture |

Returns: 1 file: video/mp4 for `video` (the canvas size, `fps` and `duration_ms`, with the music; the same encoding rules as every video), image/jpeg or image/png for `picture` (the frame at `still_at_ms`, at the canvas size).

## Templates

Since 1.7. One card ([`template.json`](v1/template.json)) describes a template Batiyao hosts and a supplier's `template` tool alike:

- **Who and what:** `id` (`tpl_…`), `version` (raised on every change), `author` (`batiyao` or `engine`, with a display name), `title` and `description` per language, and `language`, the language of the template's own words.
- **When and where:** `occasions` from Batiyao's calendar, with a `window` of days before and after: before_days counts back from the occasion's first day, after_days forward from its last day (`until`, or the date when there is none); for a standing category (no dates) the window doesn't apply and the template is always current. `regions` (ISO 3166-1 alpha-2). Neither means evergreen and everywhere. `variants` links a free greeting to its AI version (`moving`) and back (`still`).
- **Slots:** a JSON Schema object exactly like a tool's inputSchema, with only the common types (picture, text, audio, video files). Each property says its type, label and default in `x-batiyao-slot`. A default is `profile_photo`, `profile_name`, or editable words per language. In a template Batiyao hosts without steps, the photo and the name are never required: a name-only make and a photo-hidden make always work. A supplier's card may require any slot (it's their tool). The phone fills defaults before sending, in the person's app language, falling back to the card's language; Batiyao doesn't fill them. A slot left out is absent. A file slot's schema on the card may take either form, and the checker takes both; what counts is who receives the file. In a look or template Batiyao hosts, the person's file is a link (`{url, mime_type, name}`, as apps send it); a supplier's tool receives it inline (`{data, mime_type, name}`), exactly as its inputSchema says. Lengths count Unicode code points: a name in an Indic script shows fewer letters than its number suggests.
- **Steps** (a template Batiyao hosts, or since 1.12 a supplier's template with a layout): engine requests the phone runs one at a time, each at its own price, before it draws the layout. Each input is `{"slot": key}`, `{"step": id}` (an earlier step's result) or a literal.
- **Output:** a video is 720 by 1280 with `max_seconds` (at most 90), and may also list picture types for its picture version. A picture states its own size, at most 2048 on the long side.
- **Free to see:** `cover` (always a picture, PNG, JPEG or WebP, at most 100 KB) and `preview` (a loop or a still, at most 400 KB, and may be an MP4) are clean plates without the person's photo or name, which the phone draws over them. A supplier's template has its own clean frame as the cover, with no default words. A template Batiyao hosts gives Batiyao's own URLs (`{url, mime_type, bytes}`). A card's plate URLs are permanent, and a new version of the card gets new ones; only upload and result links expire. A supplier's template names each as a file its tool serves (since 1.10): `{file, mime_type, bytes, sha256}`, never a URL. The tool serves the file as an MCP resource at `batiyao-file://<tool>/<file>` (its MCP tool name, then the card's `file`). Batiyao asks the engine for it (the `file` frame), the engine reads it with `resources/read` and sends it signed, and Batiyao checks its size, type and hash against the card and serves its own copy. `example`, a finished sample, is optional: on a supplier's card it is a file the same way (since 1.11), a video or picture of at most 2 MB, with an optional `poster` file (a picture of at most 200 KB) for a video; a template Batiyao hosts gives Batiyao's URLs.
- **Overlay** (since 1.9, a supplier's template only): where the tool draws the person's photo and words on its output, so the phone can place them over the cover and preview, for example the face small at the bottom. It is `at_ms` (the moment the cover and preview show; 0 for a picture) and `layers`, in the shape `PreviewOverlay` gives for a layout: a `photo` layer (`box`, `source` `{"slot": key}`, `cutout`, `frame`, `fallback_frame`, `border`) or a `text` layer (`box`, `text` with `{key}`, a font by id, `min_px` to `max_px`, `max_lines`, `align`, `fit`, `color`, `pad_top`, `pad_bottom`, `scripts`), each with `when_missing` `hide`. Every layer draws one of the card's slots, of its type, inside the frame. A template Batiyao hosts has none: Batiyao derives it from the layout.
- **Price:** `fee_millis` for a template Batiyao hosts (0 is free; Batiyao's platform fee is added above 0). A supplier's template is priced by its tool's price.
- **Music:** `batiyao_library`, `author_owned` (a supplier's needs a `credit`) or `none` (Batiyao adds no sound; in a look, the sound the model made stays).
- **audience** is Batiyao's to write, never the author's: `adults` when any step is an engine kind or for a supplier's template, otherwise `all`. Leave it out of a card, Batiyao's own included: `CheckTemplate` refuses a card that has it, and Batiyao adds it when it publishes.

A template Batiyao hosts is drawn on the phone from a layout ([`layout.json`](v1/layout.json), `batiyao-layout/1`). Batiyao is given the layout and every file it names with the card when the card is published, and `layout.file` is the layout's name there; `package` is for a supplier's template only. Since 1.12 a supplier's template may carry one too, so the phone makes it rather than the supplier's machine: `layout` `{format, file}` and `package`, a list of `{file, mime_type, bytes, sha256}` holding the layout (`application/json`) and every file it names, and nothing else, each served by the tool like the cover and fetched by Batiyao through the engine. The layout must draw for the card, with no `video` layers (the apps don't draw a supplier's yet; a look Batiyao offers has one, see [Looks](#looks)). With a layout the card's `overlay` may be left out: Batiyao derives it from the layout. The tool still works on its own: Batiyao uses it when the phone can't make the template, and selftest checks both.

- **Canvas:** a video is 720 by 1280 with `fps`, `duration_ms` and `still_at_ms`, the frame of its picture version (and of its cover). A picture states its size. With steps, `ai_label_box` is kept free for the "Made with AI" label, and no text layer overlaps it. Where it goes is the author's: a strip along the bottom, clear of everything else, is best (the app's own template maker uses x 0.03, y 0.955, w 0.42, h 0.03).
- **Background and music:** a file in the package; music has `gain`, fades and in and out points.
- **Layers**, drawn in order: `photo` (a cut-out, or a frame: `cutout`, `frame`, `fallback_frame`, `border`), `text` (`{key}` for a slot's words or a step's text, a font by id, `min_px` to `max_px`, `max_lines`, `align`, `pad_top` and `pad_bottom` for marks above and below a line, `scripts`, and since 1.14 `recolor`), `picture` and `video`. Each has a `box` in fractions of the canvas, timing, and an entrance and exit. A layer that draws a slot says `when_missing`: `hide`, or `replace` with a `replacement`.
- **Recolor** (since 1.14, text layers only): `recolor` `true` lets people using the template change that layer's colour. Batiyao writes the colour they choose into the layer's `color` and leaves `recolor` out before a [`template.render`](#templaterender) tool draws it, so a renderer never sees it. A supplier's layout that uses it needs an engine with Tool Spec 1.14 (engine 0.23.0 or later): older engines refuse the layout when the template is added and in selftest.
- **`text_plain`:** the words per language, for screen readers and the share caption.

Fonts are Batiyao's shared fonts ([`font.json`](v1/font.json)), named by id and licensed OFL-1.1 or Apache-2.0. A package (every file the layout names) is at most 10 MB.

The `spec` package checks them: `CheckTemplate` (with a supplier's overlay against its slots, and its plates as files), `CheckLayout`, `CheckTemplateInputs`, `CheckTemplateTool` (the tool's constraints equal the card's: lengths, list sizes, enums, required slots) and `CheckTemplateOutput` (exactly one file of an output type, and no text). `TemplateMusic` gives the card's music source, `CardFiles` the files a supplier's card names (roles `cover`, `preview`, `example`, `example_poster`, `layout`, `package`), `CheckTemplatePackage` checks a supplier's layout against its card and package, `FileURI` the resource each is served at, and `CheckNamedFile` checks a file's bytes against the card. It also gives `TemplateAudience`, `TemplateInputSchema`, `LayoutFiles`, `TemplateCases` and `PreviewOverlay`, which lists the layers that draw the person's photo or words at the cover's frame, for listings. Samples are in [`v1/samples/templates/`](v1/samples/templates/).

### Drawing a layout

Since 1.13. This is what the apps draw, and what a [`template.render`](#templaterender) tool must draw, so a template made for the person looks the same as one made on their phone. Pixels are canvas pixels, and a box in pixels is its fractions times the canvas's width and height.

- **Background:** it fills the canvas, scaled to cover and cropped about its centre. A video plays once from its start, without its own sound, and holds its last frame if it is shorter than the canvas. With no background the canvas is plain white.
- **Music:** the file from `start_ms` to `end_ms` (or for the canvas's length, whichever is shorter), at `gain`, fading in over `fade_in_ms` and out over `fade_out_ms`. Nothing else is heard. With no music the video is silent, but for a look's step video (below).
- **Timing:** each layer is on from `start_ms` until `start_ms` + `length_ms` (or the end), drawn in order, later layers over earlier ones.
- **Photo layer:** with `cutout` `preferred` and a cut-out of the person, the cut-out stands on the bottom of the box, centred, as large as fits whole. Otherwise the photo fills a frame, scaled to cover and cropped with its focus 40% down from its top: `fallback_frame` when `cutout` is `preferred` (no cut-out could be made), else `frame`. `circle` is the largest circle centred in the box, `rounded` the box with corners of radius 12% of its shorter side, and `none` the box itself. A `border` is a line of `width_px` drawn inside the frame's edge. A renderer that can't cut people out uses `fallback_frame`.
- **Picture and video layers:** the whole picture or video, centred in the box, as large as fits. A video layer plays without sound from when the layer comes on. A look's step video is the exception: it plays with the sound the model made, unless the layout has music, and then only the music is heard. It holds its last frame if it is shorter than the canvas and is cut at the canvas's length if longer.
- **A missing value:** a slot the person left out, or a step that made nothing. `hide` draws nothing. `replace` draws the `replacement`: a photo layer's file in its `fallback_frame`, a picture or video layer's file, or a text layer's words, with their own `{key}`s filled in.
- **Words:** each `{key}` is the slot's words or the step's text. When a key is missing and the layer says nothing of `when_missing`, the words are drawn without the gap. Runs of spaces become one, the space before `,` `.` `!` `?` and `।` goes, and spaces, commas and dashes at either end are trimmed. Words that end up empty are not drawn.
- **Fitting words:** the lines are as wide as the box, and the room is the box's height less `pad_top` and `pad_bottom`. The size is the font's em in pixels, and words wrap at spaces.
  - With `fit` `shrink`, the words take the largest size from `max_px` down to `min_px` at which they fit on one line. Failing that, the largest at which they fit on two lines, and so on up to `max_lines`.
  - With `fit` `wrap`, they take the largest size at which they fit within `max_lines`.
  - If they don't fit even at `min_px`, they are drawn at `min_px` on `max_lines` lines, and the last line is cut short with "…".
  - The block of lines is centred down the room, from `pad_top`, and each line is aligned to the box's `start`, `center` or `end`.
  - The font shapes the words (HarfBuzz, as the apps do), so Devanagari and Myanmar join and place their marks correctly.
  - `shadow` draws the same words beneath, in its colour, moved by `dx` and `dy` and blurred by `blur_px`.
- **Entrances and exits:** let t be the milliseconds since the layer came on and L how long it is on. An entrance takes 400 ms (`pop` 450 ms) and an exit 300 ms, each at most L/3. For an entrance p runs from 0 to 1 over its time, and for the exit q runs from 0 to 1 over its time.
  - `fade` in: opacity 1−(1−p)².
  - `pop`: opacity min(1, 2.5p), scaled about the box's centre by 0.6 + 0.4·b(p), with b(p) = 1 + 2.70158(p−1)³ + 1.70158(p−1)².
  - `slide_up`: opacity as for `fade`, moved down by 6% of the canvas's height times (1−p)³.
  - `fade` out: opacity 1−q².
  - `typewriter` (text only): the words are laid out whole, and their letters (grapheme clusters) appear in order where they will stay. They take T = 55 ms a letter, at least 400 ms and at most the smaller of 1,800 ms and 0.6·L. At t, floor(n·t/T) of the n letters show, rounded down to a step of ceil(n/60) letters.
- **The picture version:** a video canvas's background at `still_at_ms`, with every layer drawn as it stands once fully on (words fully typed), whatever its timing. A picture canvas is drawn once the same way. It is the canvas's size, a JPEG or a PNG.
- **Made with AI:** a template without steps is not AI, and its result carries no label and no AI marker.

## Looks

Since 1.15 (PLATFORM_REQUIREMENTS §162). A look is a template card with one sentence and one AI step: the person picks a finished example, fills in the blanks of its sentence ("Turn {photo} into {style}") and it is made. It is the same card, checker and publishing as a template; a card with `sentence` is a look. A look never names a machine or a model: what it needs follows from its step's request, which Batiyao checks against each tool online (`Fits`).

- **`sentence`:** one sentence per language with `{slot}` blanks. It is what the person reads, never sent to a machine. `en` is always there, and every other language it has is also in the title, every slot's label and every choice's `label` (and its `phrase`, if it has one), so no screen mixes languages; a language the sentence doesn't have falls back to `en` as a whole. Every slot is in every language's sentence exactly once, or in `chips`. At most 120 characters (code points) without the blanks, and at most 4 blanks. A blank reads as its choice's `phrase` (else its label) for a `Choice`, and as the slot's label until the person fills it in otherwise.
- **`chips`:** slots that aren't in the sentence, in order (a length, a shape), shown as small buttons under it.
- **`tiles`:** the key of one `Choice` slot whose choices each get a tile of their own in the gallery, so every one of them has a `cover`. Without it the look has one tile.
- **A `Choice` slot:** `{"type": "string", "enum": [ids]}` with `x-batiyao-slot` `{"type": "Choice", "label", "default", "choices"}`: 2 to 12 choices, each with an `id`, a `label` (its tile), optionally a `phrase` (how it reads inside the sentence; else the label), a `value` (what goes to the machine: words up to 300 characters, or the exact value of an input, such as `5` for `duration_s` or `"16:9"` for `aspect_ratio`), and optionally a `cover` and, for a video, a `preview`. The slot's value is the choice's id, and a choice is never missing: until the person picks, it is `default`, else the first, so a `Choice` slot needn't be in `required`. Every choice of a slot a step takes has a `value`.
- **Words with blanks in a step:** `{"text": "Turn this photo into {style}. Keep the same face."}`. Its blanks are `Prompt` slots that are required or have a default, and `Choice` slots whose values are words. It is filled in one pass, so braces in the person's own words stay as they typed them; a plain string stays a plain string. Filled with every blank at its longest, it must stay within the input's limit (2,000 characters for a prompt). A `Prompt` blank's longest is its `maxLength`, or 2,000 without one, so give a `Prompt` slot used as a blank a `maxLength`.
- **`made_from`:** what the example was made from, by slot: a picture (Batiyao's URL, at most 400 KB, 1,280 on its long side), words, or a choice's id. Batiyao's test runs make the look from these inputs, so every required slot without a default is in it; a `Choice` it leaves out is its default. With `tiles`, each choice's cover is made from the same inputs with that choice. The people in it are invented.
- **Steps and fee:** a look Batiyao offers has exactly one step ("Make it move" after a picture is another look) and no fee (`fee_millis` 0): people pay the machine's price only.
- **Required slots:** a required `Prompt` slot whose default is its own words may be left out, and the look uses those words; `made_from` may leave it out too. `made_from` gives every other required slot that isn't a `Choice`, including one whose default is `profile_photo` or `profile_name`, which only the app knows. For a look Batiyao offers, the checker makes the request from `made_from` as the test runs will (each file as its `url` and `mime_type`) and refuses a card whose example doesn't make one.
- **Output and cover:** a look with a step and no layout may leave out `width`, `height` and `max_seconds`: its result has the shape and length that were asked for. Its `mime_types` are all the types the step's kind can return, since any of them may come back; their order means nothing. A look's `cover` is a finished result, not a clean plate; for a video, a frame of its `preview`. Its `preview` is finished too: for a video a loop of 3 to 6 s without sound, for a picture the cover again. A choice's `cover` and `preview` are the same kinds of file, and may be left out where the choices don't look different (a length, a shape) and the slot isn't the `tiles`.
- **Words on the result:** a look with a layout has the phone draw words over the step's result (its letters, in any script, are never left to a model). A video look's layout has exactly one `video` layer: the lowest, over the whole canvas, its source the step, with no background. The canvas is 720 by 1280 like every video, so the step asks for `aspect_ratio` `"9:16"` (where its kind has one) and a fixed `duration_s` equal to the canvas's `duration_ms`. The video layer has no `when_missing`: a step that made nothing is a failed request, so nothing is drawn and nothing is charged. It plays with the model's own sound unless the layout has music (see Drawing a layout). A `Prompt` slot a text layer draws has a `maxLength` of at most 300, what a renderer takes. A supplier's package still has no `video` layers.

- **What can be made now:** a look is offered while a tool online can make it. A choice that a tool can't make (a length or shape it doesn't list) is listed for that tool in `without`, and a choice no tool can make stays visible, dimmed.

The `spec` package checks a look in `CheckTemplate` and `CheckLayout`. `LookRequest` turns a look, the person's filled-in slots and their changed words (if any) into its step's request: Batiyao uses it for making, for what can be made now and for its test runs, so there is one copy of that logic. Changed words replace the filled-in prompt and nothing else, as the person wrote them. A slot that doesn't fit is a `SlotError` naming it. `LookPrompt` gives the step's prompt with its blanks, for "See or change the full words".

A supplier's look (later, §162.13; until then such a tool isn't listed, and its listing note says why) is its `template` tool with a `sentence` and `Choice` slots: the tool gets each choice's id in its own `enum`, and names each choice's `cover` and `preview` as files it serves; `selftest` runs each choice once.

## Plans

Since 1.24 (PLATFORM_REQUIREMENTS §170). A plan is an AI Template with several steps: 1 to 3 blanks to fill in, and 2 to 8 steps, each one request of one kind. A provider writes it ([`plan.json`](v1/plan.json)), and Batiyao makes its steps one after the other, each with a maker the person agreed to. A plan names kinds and, as advice, models. **It has no field for a machine or a provider**: for each step, every tool that takes its request is on offer.

**Nothing changes for a tool.** To a machine a step is a request like any other: the same call, priced and timed as always, with nothing that says it belongs to a plan. Opening for people: later; until then a plan can be written and checked.

```json
{"title": {"en": "Your photo says it"},
 "description": {"en": "Tell it what about. Your photo says it in a short video."},
 "language": "en",
 "slots": {"type": "object", "required": ["photo", "topic"], "properties": {
  "topic": {"type": "string", "maxLength": 300, "x-batiyao-slot": {"type": "Prompt", "label": {"en": "What about?"}}},
  "photo": {"type": "object", "x-batiyao-slot": {"type": "ImageRef", "label": {"en": "A photo of one person"}, "default": "profile_photo"}}}},
 "steps": [
  {"id": "script", "title": {"en": "Words"}, "kind": "text.generate", "most": {"chars": 400}, "suggests": ["qwen4-35b"],
   "inputs": {"prompt": {"text": "Write what one person says to the camera about: {topic}. At most 60 words. Only the spoken words."}, "language": "en"}},
  {"id": "voice", "title": {"en": "Voice"}, "kind": "audio.speech", "most": {"seconds": 30},
   "inputs": {"text": {"step": "script"}, "voice": "female-1", "language": "en"}},
  {"id": "talking", "title": {"en": "Video"}, "kind": "video.speak",
   "inputs": {"image": {"slot": "photo"}, "audio": {"step": "voice"}, "prompt": "A person talks to the camera, calm and friendly."}}],
 "plan": {"results": ["talking"], "look_first": "script"}}
```

- **Words people read:** `title` (at most 30 characters, without a model's name), `description` (at most 500), the blanks' labels (at most 80) and each step's `title` (at most 30, what comes out: "Words", "Voice", "Video"). Each is there in the plan's own `language`, and in any others; what is missing in a person's language is shown in the plan's own.
- **`slots`:** the blanks, written like a [look's](#looks): `Prompt`, `ImageRef`, `AudioRef`, `VideoRef`, and `Choice` (its choices have no cover or preview). Each is used by a step. For a file `{"type": "object", …}` is enough, as above. A `Choice` is never empty (left out, it is its default, else its first), so it needn't be required; it has one `value`, the same whether an input reads it directly or it stands in words. [`song-from-an-idea.json`](v1/samples/plans/valid/song-from-an-idea.json) has one.
- **A blank that may be left empty** (not in `required`, without a default) can only be read directly: by an input its kind doesn't require, which is then left out, or in a list, which is then shorter. In words every `Prompt` is required or has a default ([`picture-that-moves.json`](v1/samples/plans/valid/picture-that-moves.json)).
- **A step's inputs:** every input its kind requires, each one of
  - `{"slot": "photo"}`: what the person filled in. An input the kind requires can't read a blank that may be left empty;
  - `{"step": "voice"}`: an earlier step's result, its text or its file. Of several files it is the first, or `{"step": "x", "file": 1}`, counted from 0. A part of a song (`audio.separate`) always goes by its name when more than one was asked for, `{"step": "x", "stem": "vocals"}`: their order is the machine's own;
  - `{"text": "… {topic} …"}`: words with blanks, at most 2,000 characters before they are filled in. Each is a `Prompt`, a `Choice` of words, or an earlier step's text: `{script}` is the text of step `script`, so a step and a slot never have the same name. They are filled in in one pass, so braces in a person's words or in a result stay as they are;
  - a fixed value: words, a number, `true` or `false`.

  An input that is a list takes a list of these: `"images": [{"step": "base", "file": 1}, {"slot": "extra"}]`. A setting (a number, a language, a voice, a shape) is fixed or comes from a `Choice`, never from a text. An optional input (`reference_images`, `end_image`) may be used, but only tools that list it can then make the step.
- **`most`:** the longest result that later steps are chosen and priced for. It is needed when a later step reads what `text.generate`, `text.transform` or `audio.transcribe` (`chars`) or `audio.speech` (`seconds`) makes, and refused anywhere else: how long other results are follows from their inputs. A model doesn't know `most`, so say the length in the prompt too. Batiyao asks for `max_tokens` to match, one for each character and at most 8,192, and offers only tools whose `answer` is that large. A text that no later step reads keeps the kind's usual `max_tokens`, unless the step gives one. A tool that doesn't say its `answer` is offered too.
  - **How much to allow:** what the step that reads it takes. 1,200 characters for a voice and 2,000 for a picture's or a video's prompt suit every tool; more leaves out the tools that don't say they take more. Ask the model for a little less than that.
  - **A result may still come out longer**, as may the words of a long recording. Nothing is cut: it goes on as it is, and only if the next maker can't take it does another one make the step, or the person shortens the words or picks another maker.
- **Shape:** only the kinds with `aspect_ratio` can be asked for one (`image.generate`, `video.generate`, `video.motion`, `video.speak`). `image.edit` and `video.animate` go by the picture they are given, so choose the shape in the step that makes that picture.
- **`suggests`:** up to 5 models the author tried. Advice only.
- **`plan.results`:** the steps whose results are the point of it, the most important first, each with all its files. A later step may read them too. Every step that isn't one is read by a later one. **`plan.look_first`:** at most one step, never the last, whose result the person may look at before the rest is made.
- **Not steps:** `template`, `template.render`, `audio.voice` and `video.recast`. No loops, no conditions, nothing that runs code.
- **What Batiyao adds:** `id`, `version`, `author`, `audience`, the cover and the example.

`CheckPlan` checks the schema and all of this, and tries every step's request: with the blanks that may be empty left so, with each choice, and with every blank and text at its longest. It gives all the problems at once, each a sentence for the author with the step it is in. On an author's computer `batiyao-engine plan check <file>` says the same and sends nothing. A checked `Plan` says what each step reads (`Steps`, with `From` by input), and which steps are old once one is made again (`Later`).

`PlanRequest` turns a plan, what the person filled in and the results so far into the next step's request, with the lengths of its sounds and videos as far as they are known. It also works before the earlier steps are made, for choosing and pricing makers: a text then counts as `most.chars` long, a sound as `most.seconds`, and files are placeholders. `Assumed` names those steps, and such a request is never sent. A text that is longer than any tool of the kind takes is a `PlanTooLong`; nothing is ever cut. `PlanAdvice` says what leaves fewer tools for a step without being wrong: optional inputs, and more characters than every tool takes. Samples, good and bad, are in [`v1/samples/plans/`](v1/samples/plans/).

## Voices

`audio.speech` names one voice from [`voices.json`](v1/voices.json): `female-1` to `female-5` and `male-1` to `male-5`. Each engine maps the id to a voice of its own; one that doesn't have it answers `UNSUPPORTED`. Ids are only ever added.

## Results, offers and errors

- [`result.json`](v1/result.json): the text and files an instance returns, each file with its SHA-256, and the model that made it (name, version and hash).
- [`offer.json`](v1/offer.json): what an instance offers for a kind: model, price per request in thousandths of a BuckBuck, limits, typical time, and whether a seed makes results repeatable.
- [`error.json`](v1/error.json): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT`, `TOO_LARGE`, `TIMEOUT` or `INTERNAL`, with a sentence.

## References

- `audio.voice` takes a recording the person made in the Batiyao app or attached, once they confirmed that it is their voice or that they have that person's permission.
- Edits and animations of real people pass Batiyao's moderation before anyone sees them.
- `music.extend`, `music.restyle` and `video.restyle` take only the person's own recordings or tracks from Batiyao's music library.
- Children never send references.
- Every output carries a machine-readable AI-generated label (C2PA content credentials), added by Batiyao.
