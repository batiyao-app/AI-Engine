# Plugging your AI into Batiyao: the MCP interface

You run the models: on your own machine and GPU, on a server of yours
elsewhere, or through a provider you have your own agreement with. Batiyao
sends you work, and tells people plainly where each tool runs. The
two meet through **an ordinary MCP server that you write** and the **Batiyao
AI Engine**, a small local tool that gives your machine its Batiyao identity
and connects your MCP server to Batiyao.

```
Batiyao app (on-device LLM) ──> Batiyao server (orchestrator) ══ one outgoing connection ══> AI Engine (your machine) ──> your MCP server ──> your models
```

- **Batiyao server** does everything around the work: it picks a supplier
  (by measured response time, capacity and the person's choice), sends the
  request, checks every result against this spec, delivers it, deletes its
  copies, and handles money.
- **AI Engine** creates your machine's identity (post-quantum keys,
  approved by you on batiyao.com), enrols your tools, and passes each call
  to your MCP server unchanged, signing the answer. It opens no port to the
  network: it connects out to Batiyao. (From 0.19.0 it also answers this
  machine's own apps on loopback, section 8.)
- **Your MCP server** does one thing: turn a call into a result. The engine
  runs no models: Batiyao's calls always go to your server.

## 1. Your MCP server

Any MCP server works (any language, any SDK), on one of two transports:

| Transport | How the engine reaches it |
|---|---|
| **stdio** | The engine starts your server itself: `batiyao-engine add -- <command> [args...]` |
| **Streamable HTTP** | On this machine (e.g. `http://127.0.0.1:9100/mcp`): `batiyao-engine add http://127.0.0.1:9100/mcp`. Or on a server of yours elsewhere, over **HTTPS** only (plain `http` is for this machine): `batiyao-engine add --header "Authorization: Bearer $MY_TOKEN" https://gpu.example.com/mcp`. Every tool on a server that isn't this machine must say `remote` or `external:<provider>` in `batiyao/host` (section 2). Never put credentials in the URL (one like `https://user:pass@host/mcp` is refused): `--header "Name: value"` (repeatable) keeps them with the engine on this machine (its config file, readable only by you), sends them on every request, and never prints them. A stdio server takes its credentials from its own environment instead. Needs engine 0.9.0 or later. |

The engine speaks MCP `2025-06-18`: `initialize`, `notifications/initialized`,
`tools/list` and `tools/call`.

**Over HTTP, every call is its own session** (engine 0.11.0 and later). For
each request the engine opens a new MCP session (`initialize`), makes one
`tools/call`, and closes it (HTTP `DELETE` of the `Mcp-Session-Id`). No
session, `Mcp-Session-Id` or connection state is shared between two
requests. A stdio server whose tools are `remote` or `external` is started
fresh for each request and stopped after. A stdio server on this machine
with only local tools keeps running between requests, so its models stay
loaded: it is one session, initialized once, that takes many calls (each
with its own JSON-RPC id), and it must keep nothing from one call for the
next. `add` and `selftest` start your server once to list its tools and
once more for their calls.

### Built-in adapters (engine 0.11.0 and later)

The engine includes adapters for some providers, so you don't have to write
an MCP server for them. Each is off until you connect it. Whether to
connect is yours, under your own agreement with the provider; Batiyao is
not a party to it.

`batiyao-engine add chatgpt` connects your ChatGPT plan through OpenAI's
official **Sign in with ChatGPT**. Without `--client-id` (engine 0.12.0 and
later), OpenAI registers the engine for you on first sign-in, as OpenAI
documents for open-source apps on your own machine, and issues **your own**
client ID, which is kept with your sign-in; the consent screen names it
"Batiyao AI Engine". With `--client-id <your OpenAI app's client ID>`
(`oaiapp_…`), it uses an app you registered with OpenAI. Either way the
engine carries no Batiyao client ID, and whatever OpenAI requires of an app
(such as approval for plan usage, or its terms for paid or hosted use) is
between you and OpenAI.

> OpenAI's own words for the no-registration sign-in: "These docs explain ChatGPT plan usage for open-source and locally hosted apps. If you're interested in offering it in a paid or remotely hosted app, complete the interest form." Serving other people for BuckBuck is paid use: settle it with OpenAI ([interest form](https://openai.com/form/sign-in-with-chatgpt-interest/)) before you offer your plan to others. Batiyao doesn't check this; it's yours.

Signing in: without `--client-id` the browser's callback uses any free port
on `127.0.0.1`; `--redirect-uri` is only for an app you registered with
OpenAI, and must match it (`http://127.0.0.1:<port>/auth/callback`, 1455 by
default). On a machine without a browser, either open the printed link on
any device and paste back the address it lands on, forward the port with
the `ssh -N -L <port>:127.0.0.1:<port> <server>` command the engine prints,
or sign in elsewhere and bring the sign-in file here with `--import FILE`
(OpenAI's documented flow; it keeps the file's own client ID, and a
`--device-code` sign-in can't be imported). Several ChatGPT accounts can be
connected with `--account LABEL` (it becomes the server `chatgpt-<label>`);
each keeps its own client ID and sign-in, and one whose sign-in expires
withdraws only its own tools. `batiyao-engine remove chatgpt-<label>`
revokes and deletes that one.
`batiyao-engine add chatgpt [--account LABEL] --refresh` (engine 0.15.1 and
later) enrols the account's tools again from its saved sign-in, with no new
sign-in. It renews the tokens, asks OpenAI for the plan's models again, and
runs the usual checks, so tools a newer engine offers (or the plan now has)
are added and ones that are gone are dropped. It prints the agreement and
the route's warning again. If the sign-in has expired or been revoked, it
says so, and you sign in again. `--refresh` doesn't go with `--client-id`,
`--redirect-uri`, `--import` or `--device-code`. `batiyao-engine add chatgpt --device-code` (engine 0.12.0 and later) signs
in with a code you enter on any device instead, as OpenClaw does, so the
machine needs no browser at all. Turn on device code sign-in in ChatGPT
first (Settings → Security; OpenAI asks for it), or the sign-in is refused.

> **`--device-code` is not Sign in with ChatGPT.** It uses the Codex CLI's sign-in and ChatGPT's own Codex endpoint (`chatgpt.com/backend-api`). OpenAI doesn't document or offer these to other apps, it may stop working at any time, and OpenAI may restrict an account that uses it. Whether to use it is yours, under your own agreement with OpenAI. The engine prints this when you connect.

The stateless rules below apply unchanged on this route.

**Pictures** (`--device-code` only, engine 0.15.0 and later). A
`--device-code` sign-in also offers `image.generate` and `image.edit` as
`openai/gpt-image-2`, Via OpenAI, under the same warning. Sign in with
ChatGPT doesn't allow image generation (OpenAI lists it under its preview
limitations), so the other sign-ins offer text only. Each picture is its own
standalone request under the same rules: `store: false`, nothing that links
two calls, a fresh process per call.

- `aspect_ratio` maps to a size: 1:1 1024x1024, 4:5 1024x1280,
  9:16 1152x2048, 16:9 2048x1152. `count` makes that many requests, one
  after another. `negative_prompt` and `style` are folded into the prompt.
- `image.edit` sends the person's pictures (and `mask`, if given) with the
  prompt. `operation` `change`, `restyle` and `extend` are offered;
  `upscale` and `remove_background` answer `UNSUPPORTED`, and so does a
  `strength` other than its default (0.6), since OpenAI has no such control.
- `seed` can't be honoured (OpenAI has none), so a repeat may differ.
- Plan limits are `UNSUPPORTED`, as for text. Its tools, `generate_<model>` and
`transform_<model>`, serve `text.generate` and `text.transform` (text, PDFs
and pictures), with `batiyao/host` `external:openai` and `batiyao/model`
`openai/<model>`, one pair per model your plan offers. On connect the engine
prints: "Use is under your own agreement with OpenAI." When your plan's
limit is reached, manage it at
[chatgpt.com/settings/usage](https://chatgpt.com/settings/usage).

**Stateless by design**, enforced by the engine for every built-in adapter:

- Each request is one standalone call to the provider in its own session,
  closed after. For OpenAI: a Responses request with `store: false` and no
  `previous_response_id`, `conversation`, `prompt_cache_key`, session or
  conversation headers, hosted tools, uploaded files or anything else the
  provider keeps (on `--device-code` too).
- Nothing links two requests: no shared session, thread, cache key, user id
  or memory.
- People's words, files and answers stay in memory for the call only, and
  are never logged or written to disk.
- Only your sign-in is kept: the provider's tokens, in the engine's
  owner-only config, never printed, refreshed automatically.
  `batiyao-engine remove chatgpt` revokes the sign-in and deletes it.
- The provider's usage-limit and availability errors are `UNSUPPORTED`. A
  sign-in that expired and can't be refreshed takes the tools out of
  rotation until you sign in again.

#### ComfyUI (engine 0.21.0 and later)

`batiyao-engine add comfyui` offers one of your own ComfyUI workflows, on
this machine, as one tool: `video.animate` or `video.generate` for now. The
workflow and its models are yours; Batiyao ships none. It needs `ffmpeg`
and `ffprobe` with libx264. You tell the engine where each value goes:

- `--workflow FILE`: the workflow as ComfyUI's **Workflow → Export (API)**
  saves it.
- `--bind NODE.INPUT=VALUE` (repeat it) puts a request's value in a node's
  input. The values are `prompt`, `seed`, `frames`, `width` and `height`.
  For video.animate there are also `first_image` and `last_image` (the
  pictures' LoadImage nodes). For video.generate there are
  `reference_images[0]`, `reference_images[1]` and so on. `prompt`,
  `frames`, `width` and `height` must be bound, and so must `first_image`
  for video.animate. An input you don't bind keeps the workflow's value. A
  seed is random unless the request gives one.
- `--output NODE`: the node that saves the video (such as Video Combine or
  Save Video).
- `--frames SECONDS=COUNT` for each length the workflow makes (5, 10 or
  15). Only those lengths are offered (section 2, narrowed values).
  video.generate also needs `--size SHAPE=WxH` for each shape it makes, and
  only those shapes are offered. video.animate needs `--long-side N`
  instead: the other side follows the person's picture, in steps of 16.
- `--takes end_image` (video.animate) or `--takes reference_images`
  (video.generate), only if the workflow really takes them. Nothing else
  is offered, and an update never turns more on.
- `--unlink NODE.INPUT:VALUE` removes a link when a request has no such
  value. A picture the request doesn't send takes its LoadImage node out
  of the workflow, so a workflow never runs with your own picture in it.
  Every input that took that picture must be unlinked, or the call fails
  and names the `--unlink` it needs.
- `--model TAG`: the real model and its version, in lowercase (for example
  `wan2.2-flf2v-a14b`). It is the tool's `batiyao/model`.
- `--dir`: ComfyUI's own folder (the one with `input/` and `output/`).
  `--url` defaults to `http://127.0.0.1:8188`. ComfyUI must run on this
  machine, so that each call's files can be deleted.
- `--label NAME` adds a second workflow as `comfyui-NAME`.

```
batiyao-engine add comfyui --dir ~/ComfyUI --workflow wan-flf2v-api.json \
  --kind video.animate --model wan2.2-flf2v-a14b --output 9 \
  --bind 6.text=prompt --bind 3.seed=seed --bind 5.length=frames \
  --bind 5.width=width --bind 5.height=height \
  --bind 1.image=first_image --bind 2.image=last_image \
  --unlink 5.end_image:last_image --unlink 5.start_image:first_image \
  --frames 5=81 --long-side 832 --takes end_image
```

Adding runs the workflow once for real (skip it with `--no-try`). The tool
is enrolled only if that answer passes; if it fails, whatever was enrolled
under that name stays as it was. Then run `batiyao-engine selftest comfyui`
to try every combination.

Say how long the workflow usually takes (engine 0.29.0 and later):
`--time 60` is the seconds every request takes, and `--time duration_s=12`
the seconds to add for each second of video (section 2, "How long it
takes"). People see that time before they ask, and a run has 5 minutes more
than it. Without `--time`, a run must finish within 15 minutes. The adapter
answers `TIMEOUT` half a minute before the limit.

Each call:

- uploads the person's pictures to ComfyUI's `input/batiyao-<random>/`,
  saves every file the workflow writes under `output/batiyao-<random>/`
  (it sets every `filename_prefix`), and runs only the output node and the
  nodes it needs;
- for `frame` last, gives the picture as the last frame when the workflow
  runs without a first picture (an `--unlink` for `first_image`).
  Otherwise it makes the video opening on the picture and plays it
  backwards, so the motion runs backwards too (a kite asked to land takes
  off). If your workflow can run with only an end picture, unlink
  `first_image` to get a forward video;
- makes the video meet section 4 with ffmpeg:
  - H.264 `yuv420p` with faststart; AAC only if it has sound;
  - 24 fps if the workflow made fewer, 30 if it made more;
  - the shape asked for, cropped to within the 1%;
  - the short side 720 or more, the long side 1920 at most;
  - none of the file's metadata (ComfyUI can write the workflow and the
    prompt into it).

  A video more than a second off `duration_s` is an `INTERNAL` error that
  names the `--frames` to change. Like every `INTERNAL`, it takes your
  machine out of rotation for 30 minutes, so run `selftest comfyui` first:
  it catches a wrong length before anyone else sees it;
- deletes, when the call ends however it ends, the pictures it uploaded,
  every file the workflow made and its ComfyUI history entry. A cancelled
  call is taken out of ComfyUI's queue, or interrupted if it is the one
  running, never another job.

ComfyUI's errors are `INTERNAL`. They name the node and the error's type,
never the inputs, and the engine logs them for you. The mapping is kept in
the engine's home, readable only by you. `batiyao-engine remove comfyui`
deletes it. The control API's `POST /v1/adapters/comfyui` does the same as
the command.

#### AI plugins (engine 0.28.0 and later)

`batiyao-engine add plugin https://github.com/<owner>/<name>` adds an
[AI plugin](https://developer.batiyao.com/ai-plugins) and offers its tools
that serve a Batiyao capability. It is the same plugin as on a phone: the
same manifest, the same tools, the same sandbox, sign-in and limits. Nothing
is for the engine only. Whether to add one is yours. The engine names,
recommends and blocks none.

**What it asks you.** The engine reads the plugin's newest release (or the
tag, branch or commit in the address), runs none of its code, and shows its
name, version, author, repository and commit, licence, age rating, what it
can make, its other tools, every address it may contact and why, the settings
it asks for, where it signs you in, and whether it keeps data of its own.
Then it says, word for word:

> Batiyao hasn't checked this plugin. It uses your own account at the services listed. If this isn't a service's official way in, that service could restrict or close your account. If you share its tools, other people's requests go through your account too. It's your decision, and keeping to that service's terms is up to you.

If you agree, it asks for the settings (secrets aren't shown as you type),
has you sign in, tries each tool with one sample request on your own account
(`--no-try` skips that) and offers the ones that pass, as the server
`plugin-<name>`. An add that is refused, fails or is stopped leaves nothing
behind. A plugin without a tool for Batiyao can be added too; nothing uses it
on a computer yet.

**Signing in.** A plugin can have you sign in to a service (its `sign_in`).
You do that on the service's own page, in your own browser, and the page after
it, on batiyao.com, hands the answer to the engine. If that browser is on
another computer, choose "Copy the address" there and paste it to the engine.
If another site completes the sign-in, you are told which. The engine keeps
the sign-in on this machine, readable only by you. It goes only to the
addresses you were shown, and the plugin's code never sees it: if a service
sends it back in an answer, the engine takes it out.
You can go on without one and sign in later: `batiyao-engine plugin sign-in
<name>`, and `plugin sign-out <name>`.

**For a plugin's developer.** Everything is on
[the plugin page](https://developer.batiyao.com/ai-plugins). A tool is offered
here when its entry in the manifest's `tools` says in `_meta` which kind of
work it does:

```js
{ "name": "write", "description": "...", "inputSchema": { ... }, "annotations": { ... },
  "_meta": { "batiyao/kind": "text.generate", "batiyao/model": "acme/one", "batiyao/host": "external:acme" } }
```

- It is called with its own inputs, by its own names. The engine turns a
  Batiyao request into them, and its answer into the capability's.
- A request may have an input your tool doesn't list. The engine leaves out
  `seed`, `max_tokens`, a value that is the capability's default, the
  language of a recording and an operation of `restyle`. It adds `language`,
  `style`, `negative_prompt`, `instrumental`, `bpm`, `key` and
  `time_signature` to the end of your prompt or instruction in words ("Answer
  in Hindi."). Anything else fails as `UNSUPPORTED`, so list what you can do.
- A plugin that contacts any address can't say `local`.
- One call may take 60 seconds, and again as long after each
  `notifications/progress`, up to 300 in all. These numbers and the others are
  [Batiyao's](https://api.batiyao.com/api/v1/ai/limits/plugins), the same on
  phones.
- WebAssembly works: version 1, with mutable globals, sign extension, safe
  conversions, many results, bulk memory and reference types. Not SIMD,
  threads, exceptions, tail calls or GC. Code made from text (`eval`, `new
  Function`) never runs, here or on phones.
- Try a folder of yours with `batiyao-engine add plugin --dir <folder>`,
  then `batiyao-engine selftest plugin-<name>`. What `console` prints is
  shown for these sample requests only.
- Batiyao's [self-check plugin](https://github.com/batiyao-app/plugin-sample/tree/self-check-1.0.0)
  tries everything a plugin is promised.
- Templates (`template`, `template.render`) don't come from plugins.

**What the engine holds it to:**

- Its code runs in a sandbox (QuickJS in WebAssembly) in a process of its
  own, started for each request and ended after it, with at most 1 GB of
  memory, and as much again for what the engine holds for it. It can't read
  your files, see other programs or run any. One plugin answers one request
  at a time.
- It reaches only the addresses it listed, over `https` or `wss`, and never
  your own network. Every redirect is checked the same way.
- What it tried to reach is kept, allowed or refused, with sizes and never the
  contents: `batiyao-engine plugin activity <name>` shows the last 500.
- A secret setting goes only to the addresses it says it is sent to, however
  the plugin writes it. Your settings are kept on this machine, readable only
  by you, and the engine never prints them or sends them to Batiyao. The
  plugin can read them. An answer that holds one is refused.
- What you agreed to is what runs: the engine keeps the files of that commit
  and checks them at every start. A tool you didn't see can't be called. A
  new version waits for you: `batiyao-engine plugin update <name>` shows
  what changes and asks again.
- What it prints while answering people is dropped.
- A plugin with `"storage": true` can keep up to 64 KB between requests. What
  it puts there is up to the plugin; you see that it can before you add it.

`batiyao-engine plugin settings <name>` changes its settings, and
`batiyao-engine remove plugin-<name>` deletes its files, its settings, its
sign-ins and what it kept. While it runs, the engine asks GitHub a few times a day
whether a plugin you added has a newer version. The control API's
`/v1/plugins` does the same as the commands.

## 2. One tool per capability and model

Each tool says which Batiyao capability it serves, and with which model, in
its `_meta`:

```json
{
  "name": "make_picture",
  "description": "Pictures with my FLUX model",
  "inputSchema": { ... the capability's input schema, plus any optional inputs of your own ... },
  "_meta": { "batiyao/kind": "image.generate", "batiyao/model": "my-flux-1" }
}
```

- `batiyao/kind` is one of the capabilities in [capabilities/](capabilities/README.md).
  Tools without it are ignored, so your server can offer other tools too.
- `batiyao/model` says what answers: lowercase letters, digits, `.`, `:`,
  `/` and `-`, 2 to 80 characters.
  - One model made by somebody else keeps its real name and version
    (`flux-2-klein-9b`), also when your code prepares its input or finishes
    its output.
  - A model you trained, or several models you joined into one tool, gets a
    name and version of your own, such as `my-song-1`. Raise the version when
    you change what is in it. If one of them runs somewhere else,
    `batiyao/host` (below) says so.
  - Never use "batiyao", or a name that makes people think of a model or
    company that isn't in it.

  People choose by it, and Batiyao keeps a measured
  record (response time, success rate) per model per supplier. Two tools may
  serve the same kind with different models. (The engine still accepts the
  capitals and `_` that earlier tools used. A template tool's tag is its
  card's id.)
- People don't see your tool's `name` or `description`: they see the model
  tag, the machine and where it runs.
- `batiyao/languages` (optional) says which languages the tool knows:

  | You write | It means |
  |---|---|
  | `["hi", "my"]` | Only these (Hindi and Burmese). Batiyao sends the tool no request that names another one. One that names none can still come: answer `UNSUPPORTED` if you don't know its language. |
  | `["*"]` | Any language (Tool Spec 1.20, engine 0.30.0 and later; an older engine refuses the tool). `"*"` stands alone. |
  | nothing, or `[]` | You haven't said. The tool gets every request, and people see "Doesn't say which languages". |

  Codes have two letters (ISO 639-1), or three (ISO 639-3) for a language
  without a two-letter one, such as `bho` (Bhojpuri), `mai` (Maithili) or
  `yue` (Cantonese). Mandarin is `zh`, and Filipino is `tl`. No regions or
  scripts: `pt` covers `pt-BR`, and a request may still say `pt-BR`. The engine doesn't check that a code
  exists. What the list is about depends on the kind, and the capability's
  page says it: the languages a voice speaks, a
  transcriber hears, a text model answers in, a song's words are sung in.
  Pictures and the other video kinds leave it out; a prompt in another
  language isn't what it is about. Write what the model's own documentation
  says, never a guess: people read it as "says it knows". `["*"]` only where
  the documentation says any language. `batiyao-engine add` and `selftest`
  try the first one you list (with `["*"]` or no list, the sample's own
  language) for the kinds whose sample names one: `audio.speech`,
  `audio.voice`, `audio.transcribe`, `text.generate` and `text.transform`.
  `add` tells you which. The words to read are a short greeting in that
  language where the engine has one, else English; `audio.voice`'s recording
  and its `sample_text` are always English. The other languages are yours to
  try.
- **Test and reference tools** (no real model, such as
  [examples/video-mcp](../examples/video-mcp)) may enrol, so you can run
  selftest and live tests. Their model tag has `test` or `reference` as a
  whole word (words split on `-` `.` `:` `/` `_`): `reference-ffmpeg` or
  `my-test-model`, not `flux-latest`. They stay Just for me: Batiyao refuses
  to share one (409 `TEST_TOOL`). Only they may ignore an input.
- `batiyao/host` (optional) says where the work runs:

  | Value | Where | People see |
  |---|---|---|
  | `local` (or left out) | on the machine the engine runs on | **Consumer grade** or **Commercial**, from the hardware you enrolled (data centre GPUs only = Commercial) |
  | `remote` | on a server you control elsewhere (a cloud VM, another box) | **Remote** |
  | `external:<provider>` | at a third-party provider, e.g. `external:openai` | **Via <provider>** |

  A tool on a server that isn't the engine's machine can't be `local`.
  `external` is for a provider you have your own agreement with that lets
  you serve other people's requests: Batiyao is not a party to it, and
  keeping to it is yours. Batiyao sends an `external` tool a request only
  when the person picked that tool by name, never as "best available", and
  never for anyone known to be under 18.
- `inputSchema` must be the capability's input schema as published (each
  capability page has it, and the engine checks it when you enrol). "As
  published" means:
  - every input the capability defines is there, also those that aren't
    required. Only one marked `"x-batiyao-optional": true` may be left out;
  - nothing is required that the capability doesn't require;
  - a list is narrowed only by a lower `maxItems` on an optional list, and
    an input marked `"x-batiyao-narrowable": true` only by a shorter
    `enum` (Tool Spec 1.8). Since 1.16 that includes video.animate's
    `frame`: a model that can't close a video on the picture lists
    `"enum": ["first"]` (engine 0.27.0 and later checks it). A request
    that leaves `frame` out means `first`, so a narrowed `frame` always
    keeps `first`, and its `default` stays `"first"` or goes. A model that
    can only close a video on the picture can't be offered as
    video.animate;
  - an input marked `"x-batiyao-longest"` (Tool Spec 1.18: `prompt`,
    `lyrics`, `text`, `instruction`, in every capability that has them) may
    have another `maxLength`: the most characters (Unicode code points) your
    tool takes, a whole number, 100 or more. It may be less or more than the
    published one, up to `x-batiyao-longest`; a larger number counts as
    that. Write it on the input itself: inside an `anyOf` (as generators
    write an input that may be null) or a `$ref` it isn't read.
    `x-batiyao-longest` itself may stay in your schema or go;
  - inputs of your own may be added, as long as none is required. Batiyao
    never sends them.

  A rule of the kind's about an optional input you leave out (video.animate's
  `if`/`then` on `end_image`) may stay in your schema or go, and so may
  one your narrowing makes say nothing (the same `if`/`then` once `frame`
  is only `first`).

  The engine checks these points and no others: another limit you write
  into the schema (a smaller `maximum`, a `minLength`) is neither refused
  nor read, and Batiyao still sends you the full range.

  Descriptions may be edited or translated. The schemas are also
  machine-readable at their own URLs,
  `https://batiyao.com/spec/ai-engine/v1/kinds/<kind>.json` (files as
  Batiyao's links; the capability pages show the inline form a tool takes),
  and `https://batiyao.com/spec/ai-engine/v1/index.json` names Batiyao's
  current Tool Spec version. There
  are six ways for your tool to accept less: leave out an optional input,
  a lower `maxItems`, a shorter `enum`, a lower `maxLength`, a longest sound
  or video (`batiyao/longest_s`, below), and for all else an answer: `UNSUPPORTED` for what your tool doesn't do (a voice, a
  song longer than it makes), `INVALID_INPUT` for a text it can't read
  whole. An optional input is one marked `"x-batiyao-optional": true`, such
  as video.animate's `end_image`: Batiyao sends it only
  to tools whose inputSchema lists it. A tool that takes fewer items of an
  optional list (such as video.generate's `reference_images`) gives it a
  lower `maxItems`, at least the list's `minItems`; Batiyao sends it no more
  than that. A tool that makes only some lengths or shapes (Tool Spec 1.8:
  `duration_s` in video.animate and video.generate, `aspect_ratio` where a
  kind has one) lists only those in the input's `enum`, such as
  `"enum": [5]` for a model that makes 5-second clips; Batiyao sends it only
  requests with one of them, and finds another tool for the rest.
  Some optional inputs come only together (Tool Spec 1.22): a kind says so
  with `dependentRequired`, as music.accompany does for `reference` and
  `reference_use`. List both or neither. A tool that lists one of them is
  offered, but gets neither, and `add` and `selftest` say so. A call with
  only one of them is `INVALID_INPUT`. A tool that does only one kind of
  second sound narrows `reference_use`, such as `"enum": ["melody"]`.
  A tool that takes less or more text than usual says so in the input's
  `maxLength` (Tool Spec 1.18), such as `"lyrics": {"type": "string",
  "maxLength": 5000}`. Batiyao sends it no more than that, and people see
  that number when they pick your tool. Keep the published number, or state
  none, to take the usual length. State the largest number your model reads
  in the script it reads best, usually English, also when it reads less in
  another (see "Inputs" in section 3). A request has one price whatever its
  length, so state only a number your price covers.
  Since Tool Spec 1.15 an optional input lists the names tools often give
  the same thing, in `x-batiyao-other-names` (`end_image`: `last_image`,
  `last_frame`, `image_tail`, …). Batiyao never sends an optional input
  under another name: if your tool's `last_image` is the video's last
  frame, call it `end_image`, and people can use it.

**How long it takes** (Tool Spec 1.19, engine 0.29.0 and later). Say in the
tool's `_meta` how long it usually takes, and people see the time before
they ask:

```json
"_meta": { "batiyao/kind": "music.generate", "batiyao/model": "my-song-1",
  "batiyao/time": { "fixed_s": 28, "per": { "duration_s": 0.22 } } }
```

- `fixed_s` (0 to 3600) is the seconds every request takes. `per` (at most 4
  inputs) is the seconds to add for each unit of an input: a second of
  `duration_s`, one of `count`, a second of a sound or video, 1,000
  characters of a text, an item of a list. Each capability's page lists the
  inputs you may name. The tool above takes about 46 seconds for a song of 80
  seconds, and 108 for one of 360.
- **Name what makes your tool slower, once.** For a talking video that is
  usually `duration_s`: left out, it counts as long as what is said, two
  speakers in turn added up. Name `audio` as well only if hearing the
  recording takes time of its own, or the same seconds count twice.
- **Measure it:** time a small and a large request, with nothing else
  running. The difference divided by the units between them is the `per`
  number; what is left of the small one is `fixed_s`. Give the usual time,
  not the worst. If your model is often not loaded yet, count the usual
  loading time into `fixed_s`.
- **Batiyao measures too.** From your tool's 5th finished job on, it makes
  all your numbers larger or smaller by how much longer or shorter jobs
  really take there, and people see the corrected time. A number that is too
  low or too high helps nobody.
- **It also sets when a job is stopped:** 5 minutes after its expected time
  in whole seconds, rounded up; yours or the corrected one, whichever is
  longer. It counts from the moment your tool gets the call, and a short
  break in the connection doesn't add to it. Without `batiyao/time` every
  job is stopped at 15 minutes, so a tool that can take longer must state it.
- `"batiyao/longest_s": {"audio": 30, "second_audio": 30}` says the longest
  sound or video your tool takes, in seconds, 5 or more, by the input's name.
  An input you don't name is taken as any length. Each number is for that
  one file, not for two together or for the finished video. Batiyao sends
  nothing longer, except that every file up to half a second over counts as
  fitting: take it. People choose the part to use before they ask. Of the
  `video` of `video.motion`, `video.restyle` and `video.recast` only the
  start is used (`duration_s` or 15 seconds, 30 and 30), so only that counts,
  here and in `per`: the file you get may be longer.
- One that can't be read is left out and your tool is offered without it;
  `add`, `selftest` and Batiyao's notes say why (`META_NOT_READ`).

**How much a text model reads at once** (Tool Spec 1.23, engine 0.33.0 and
later). For `text.generate` and `text.transform`, say in the tool's `_meta`
how many tokens one request gets, and Batiyao's apps put as much of the
person's conversation in a question as fits. Without it they send at most
the usual 20,000 characters:

```json
"_meta": { "batiyao/kind": "text.generate", "batiyao/model": "gemma4:e4b",
  "batiyao/context": { "window": 32768, "answer": 4096 } }
```

- `window` (2048 to 2000000) is the question and its answer together.
  `answer` (1 to 8192, and at most half the window) is the most one answer
  takes. Both are needed, as whole numbers.
- **State what the running model really gets, never the number on its
  card.** Gemma 4's card says 131,072, but Ollama gives it 4,096 on a
  graphics card under 24 GB unless told otherwise. Where to read it:

  | Server | One request gets |
  | --- | --- |
  | llama.cpp | `default_generation_settings.n_ctx` in `GET /props`: already one slot's share |
  | vLLM | `max_model_len` in `GET /v1/models` |
  | Ollama | the `num_ctx` your tool sends in `options` with each request to `/api/chat`. Its OpenAI address (`/v1`) takes none |

- A model that thinks before it answers counts its thinking too: turn it off
  (Ollama: `"think": false`, beside `options`), or state the window less
  what the thinking takes.
- **Raise `maxLength` with it.** Batiyao never sends more characters than
  the `maxLength` of your `prompt`, and that stays at 20,000 if you state
  none: about 5,000 tokens in English. About 4 characters for each token of
  `window` less `answer` fit, at most 400,000. The tool above takes
  (32768 - 4096) x 4 = 114,688. Your one price covers all of them, so state
  less if it doesn't. The `text` of text.transform is at most 100,000.
- **Never let the server cut a text.** Some drop its beginning without a
  word when it is too long: with Ollama, send `"truncate": false` and
  `"shift": false`, beside `options` and not in it, where they do nothing.
  Answer `INVALID_INPUT` with about how much your tool takes; the app then
  leaves out older parts of the conversation and asks once more. If your
  server doesn't count tokens for you, count a third for each letter a to
  z and A to Z, and 1 for every other character but the space: the apps
  count like that too, and it is rarely too few.
- Everything comes in `prompt` as plain text, the conversation too. Pass it
  on as it is.
- Write at most `answer` tokens, also when `max_tokens` says more. Without
  `max_tokens`, the default is 1,024, or `answer` if that is less. The apps
  leave room for the answer. One that stops at `max_tokens` is returned as
  it is.
- **It is tried:** `add` and `selftest` send a text that fills up to 85% of
  the window (or your `maxLength`, when that is less), with a code word at
  its very beginning and one in the middle, and ask for both. `add` offers
  a tool whose answer lacks one without its window, and says why; in
  `selftest` it is a failed case. `add` doesn't try an external model,
  because each long text costs you there; `selftest` does. **What the text
  doesn't fill isn't tried:** 114,688 characters are about 28,000 tokens, so
  a window of 131,072 passes even if the model gets 32,768. `selftest` says
  how many tokens it sent. People who write in other scripts would find out,
  because the same length can be three times as many tokens there, or more.
- A long question takes longer: name `prompt` in `per` of `batiyao/time`,
  the seconds for each 1,000 characters, such as
  `{"fixed_s": 4, "per": {"prompt": 0.6}}`.
- When you change the size, add the server again. One that can't be read is
  left out like the two above, with the note.

[`examples/text-mcp`](../examples/text-mcp/) does all this for the three
servers in the table.

**Templates** (Tool Spec 1.7). A template is one tool of kind `template`
that makes a finished greeting, card or video from the person's photo,
name and words, the whole pipeline on your machine, at the tool's one
price. Its card (`_meta` `batiyao/template`) says the slots, the output and
the free cover and preview; its `inputSchema` is the card's slots and its
`batiyao/model` the card's id. The engine checks the card and sends it to
Batiyao with the tool, and a new template tool is reviewed before it is
listed. The card names its cover, preview and optional example (with its
poster) as files your tool serves, never as URLs (Tool Spec 1.10 and
1.11): serve each as an MCP resource at
`batiyao-file://<tool>/<file>` (declare the `resources` capability, list
them in `resources/list`, and answer `resources/read` with the bytes as a
`blob`). Batiyao asks your engine for them when it reviews the template,
and checks each against the card's `bytes` and `sha256`; selftest reads
each one. On a Streamable HTTP server, that needs engine 0.24.3 or later,
which reads each file in a session of its own. The card may also carry an `overlay` (Tool Spec 1.9) saying
where your tool draws the person's photo and words, so the phone places
them on the preview. Since Tool Spec 1.12 it may carry a `layout`
(batiyao-layout/1) and its `package`, served the same way, so the phone
makes the template itself; your tool stays for when it can't. A layout
whose text layers use `recolor` (Tool Spec 1.14: people may change that
layer's colour) needs engine 0.23.0 or later; older engines refuse it. Only adults are sent template tools. Return exactly one file of the
first type the card lists, and no text. Never draw the "Template by" credit
or the AI label: the app shows both outside the picture. `UNSUPPORTED` from
a template tool means that the person sees "This template can't do that
right now", nothing is charged, and no other tool is tried. See
[capabilities/template.md](capabilities/template.md).

**Looks** (Tool Spec 1.15). A look is a template card with one sentence
and one AI step ("Turn {photo} into {style}"): the person picks a finished
example, fills in its blanks and it is made by a tool like yours, at that
tool's price. For now looks are Batiyao's own; a tool of yours needs nothing
new to make one, only to take the kind's inputs. The format, with `Choice`
slots and words with blanks, is in the spec's README (Looks). A supplier's
look (a template tool whose card has a `sentence`) comes later: until then
it isn't listed, and its listing note says why.

**Plans** (Tool Spec 1.24). A plan is an AI Template with several steps, such
as words, then a voice, then a talking video. Batiyao makes its steps one
after the other, each with a tool the person agreed to, and the tools may be
different people's. Your tool needs nothing new and isn't told: a step is a
request like any other, priced and timed as always. It gets its own step's
inputs and nothing else, which can be what another tool has just made. What
keeps a tool in the plans it can make, and out of those it can't, is what it
says of itself: `batiyao/longest_s`, `batiyao/time`, `batiyao/context`, its
texts' `maxLength` and its languages. Give a refusal in clear words, in the
request's language: the person reads them. Anybody with an approved engine will be
able to publish plans; they can be written and checked now with
`batiyao-engine plan check <file>` (engine 0.34.0), which sends nothing. The
format is in [the spec's README (Plans)](../spec/README.md#plans).

**Rendering templates** (Tool Spec 1.13). A tool of kind `template.render`
draws any batiyao-layout/1 template for a person who asks Batiyao to make it
for them ("Make it for me") rather than their phone: Batiyao's own templates
and suppliers' alike. It receives the layout, every file and shared font it
names (inline), the person's values and any steps' results, and returns the
video or its picture version, drawn exactly as the apps draw it
([spec/README.md, Drawing a layout](../spec/README.md#drawing-a-layout)).
Batiyao charges a fixed render fee for it, paid to the machine that renders,
whatever the tool's own price. `selftest` draws every sample layout both ways
with Batiyao's shared fonts (fetched once from its public font list and kept
in the engine's home) and checks the size, length, frame rate and the frame
at `still_at_ms`. [examples/render-mcp](../examples/render-mcp) is a renderer
built on ffmpeg and libass; see
[capabilities/template.render.md](capabilities/template.render.md).

## 3. Calls

`tools/call` arguments are the capability's inputs. **Files the person gave
arrive inline**, never as links:

```json
{ "data": "<base64>", "mime_type": "image/png", "name": "kite.png" }
```

They are already prepared on the person's device (location removed,
re-encoded), at most 100 MB each, so one call can carry several hundred
megabytes (image.edit takes up to 4 pictures). Each engine says the
largest call it will take, and Batiyao sends a call only to an engine whose
limit it fits (section 7). Your server needs no internet access and never
sees Batiyao's links or who the person is.

**Files:**
- They come as standard base64 (RFC 4648 §4, with padding).
- Apply EXIF orientation if there is one, and treat a picture with no
  colour profile as sRGB.
- Alpha may arrive: flatten it or use it as your model needs. Results carry
  none: every pixel of an image.generate or image.edit result is opaque (an
  alpha channel that is all opaque is fine), but for image.edit's
  `remove_background`. A picture pasted onto a see-through canvas of the
  asked size is a fault: crop it, or make it at that size.
- An image.generate result follows `aspect_ratio` within 2%. image.edit has
  no `aspect_ratio`: for `change` and `restyle` keep the first picture's
  shape.
- Batiyao never sends animated images: refuse one with `INVALID_INPUT`.
- The bytes decide the type, not `mime_type`.
- `name` is a display hint only: never a path, never trusted.
- Batiyao never sends a file over 100 MB.

**Inputs:**
- Batiyao checks every request against the capability's published schema
  and your tool's optional inputs, list limits, narrowed values and text
  limits before sending it. It doesn't check what your own schema adds
  beyond those `maxItems`, `enum`s and `maxLength`s, so validate anyway.
- Never cut the person's words without saying so. If your model can't read
  a text whole, though it is within your `maxLength` (some scripts need
  more tokens: Hindi about four times as many as English), answer
  `INVALID_INPUT` with about how much it takes: "In Hindi script this
  takes about 2,200 characters." For a text in several scripts, count what
  your model counts: its tokens.
- Honour every input, the prompt included. Only test and reference tools
  may ignore one.
- `seed` is best effort: the same tool, inputs and seed should give the
  same output where the model allows. It isn't checked.
- **Test runs** (Tool Spec 1.15). Batiyao may make one of its own looks
  once on a machine whose owner said yes, to see that a model really makes
  it. The call is an ordinary call, and the log of an engine 0.25.0 or
  later says "test run by Batiyao". It is never a person's request, is never charged, and never
  counts against your machine. For now Batiyao only does this on its own test machine.
- Batiyao doesn't fill in defaults. A missing input that has one (`frame`:
  `first`) means the default, and your tool applies it.
- References are numbered in the order sent: "picture 1" in a prompt is
  `reference_images[0]`.

**While you work:**
- Files of your own for one call are fine if they are deleted when the call
  ends, failure included; keep nothing after.
- Keep them under one directory of your own, and when your server starts,
  delete whatever earlier calls left there (after a crash or a power cut),
  but not what another copy of your server is still using: `add` and
  `selftest` start one of their own beside the engine's. A folder named after
  the process id tells them apart.
- Any text you draw into a result must render correctly in the request's
  script, with a font that covers it. Better to draw none.

**stdio:**
- It is newline-delimited JSON (MCP stdio): one message per line, with no
  newlines inside.
- A line can be as long as the largest call (`run --max-call`, up to
  1.2 GB), so read lines that long.
- The engine sends `initialize`, `notifications/initialized`, `tools/list`,
  `tools/call`, `ping` and `notifications/cancelled`. Answer anything else
  with JSON-RPC error -32601.
- Never send requests of your own to the engine (sampling, elicitation,
  roots): it won't answer them.

A call may take as long as the work takes, up to its limit: 5 minutes after
the time your tool states for it (`batiyao/time`, section 2), or 15 minutes
when it states none. Engines before 0.29.0 always stop at 15 minutes.

**A break in the connection to Batiyao** (engine 0.29.0 and later) doesn't
end a call: your tool works on, and the engine delivers the answer once it is
connected again. The break may last as long as the call had been running when
it began, at least 2 minutes and at most 15 (always 2 before engine 0.32.0).
After that, the call is cancelled.

**How the engine runs your server.**
- **Streamable HTTP:** every call is its own MCP session (since engine
  0.11.0): `initialize`, one `tools/call`, then `DELETE` of the session.
- **stdio with any `remote` or `external` tool:** the engine starts your
  command for each call and stops it after.
- **stdio with only local tools:** one process is kept running, so models
  stay loaded. It is initialized once. Calls arrive on it concurrently, as
  many as the engine's capacity (`max_concurrent`, at least 1, at most what
  the hardware allows), matched to answers by their JSON-RPC id.
- Your process gets the running engine's environment (the service's, not
  that of the shell `add` ran in), but with the PATH `add` had there. What
  your server needs in it goes with the command, such as
  `add -- env OLLAMA_URL=http://127.0.0.1:11434 python3 server.py`, or, for
  a key, as a line `NAME=value` in the file `env` beside the engine's
  config.json. Its stderr goes nowhere, so a log there is never kept.
- To stop it (on `remove`, `add`, an update, or the engine stopping), the
  engine closes its stdin and, if it hasn't exited 3 seconds later, stops
  it. Exit when stdin closes.
- **Cancelling** (engine 0.21.0 and later): when the person cancels, or the
  call reaches its limit, the engine sends
  `{"method": "notifications/cancelled", "params": {"requestId": <the call's id>, "reason": "..."}}`
  and stops waiting. Stop the work at once, so that the next request doesn't
  wait for it, and keep nothing. Its answer, if any, is
  dropped.

## 4. Results

Answer with ordinary MCP content:

| You made | Content item |
|---|---|
| text | `{"type": "text", "text": "..."}` |
| a picture | `{"type": "image", "data": "<base64>", "mimeType": "image/png"}` |
| sound or a song | `{"type": "audio", "data": "<base64>", "mimeType": "audio/mpeg"}` |
| a video | `{"type": "resource", "resource": {"mimeType": "video/mp4", "blob": "<base64>"}}` (a `uri`, such as `batiyao:result/1`, is optional and not used) |

- A separated stem says which one: `"_meta": {"batiyao/stem": "vocals"}` on
  that audio item.
- You may name the exact model and version that ran in the result's
  `_meta`: `{"batiyao/model": {"name": "my-flux-1", "version": "2026-12"}}`.
  `name` must be your tool's `batiyao/model`; `version` is free text.
- Batiyao reads an answer of up to 700 MB as sent, so keep a result's files
  to 500 MB in all, before base64.
- Each capability page says what it must return (text or files, how many,
  which types).

**Checked by Batiyao** on every result: the result's shape, the number of
files, each file's type against the capability's list, and that its bytes
really are that type. A result that doesn't match is not delivered and
counts against you.

**Expected, and tested by `batiyao-engine selftest`** (not checked by
Batiyao):
- a video is `duration_s` long, within a second. video.motion's is as
  long as its `video`, at most `duration_s`; video.restyle's and
  video.recast's cover their `video`, up to its first 30 seconds;
- a song is about `duration_s` long: it may end a little earlier or later
  so that the last line is whole (selftest doesn't measure it);
- it follows `aspect_ratio` where the capability has one; video.restyle
  and video.recast keep the shape of their `video`, the others the shape
  of `image`;
- video.animate opens on its picture (closes on it with `frame` last). A
  literal frame is the same picture to a viewer: the same content, framing
  and colours. Codec loss is fine. selftest's check (a perceptual hash and
  the tone) is the measure: passing it is passing;
- video.generate's opening shot may be anything your model makes, a title
  card included, but not a reference used unchanged, and it doesn't close
  on one either;
- `aspect_ratio`: the short side at least 720, the long side at most 1920,
  and the shape within 1%. The usual sizes are 720×1280 (9:16), 1280×720
  (16:9), 720×720 (1:1) and 720×900 (4:5);
- sound in a video is allowed, never required, except that video.recast
  keeps its `video`'s own sound (and none if it has none);
- video.recast keeps its `video`'s place and takes nothing from the
  picture's background: selftest's sample puts a woman photographed in a
  busy market into a plain studio clip, and the edges of the result's
  frames, where the clip's person never comes, must match the clip's
  (within 24 of 255 on average).

**Every video** is H.264 (`avc1`), `yuv420p`, 24 to 30 fps, at most 1920
pixels on the long side, with the `moov` box at the front (`-movflags
+faststart`), and AAC if it has sound: every phone plays that. selftest
checks it with ffprobe.

## 5. Errors

Set `"isError": true` and say why, with a code in `structuredContent`:

```json
{ "isError": true,
  "content": [{"type": "text", "text": "The picture is too small to edit."}],
  "structuredContent": {"code": "INVALID_INPUT", "message": "The picture is too small to edit."} }
```

| Code | Means | Counts against you |
|---|---|---|
| `INVALID_INPUT` | The request can't be done as asked | no |
| `UNSUPPORTED` | Your tool doesn't do this part (a voice, a language, a mask) | no |
| `REFUSED_CONTENT` | Against your or Batiyao's content rules | no |
| `TOO_LARGE` | The files, or the call as a whole, are too big for your tool (never the length of a text in `prompt`, `text` or another input: that is `INVALID_INPUT`) | no |
| `TIMEOUT` | It took too long | yes |
| `INTERNAL` | Anything else went wrong | yes |

A list with more items than your `maxItems`, a value your narrowed `enum`
leaves out, or more characters than your `maxLength` is `INVALID_INPUT`:
Batiyao never sends one, so it is a bad request, not something you don't
do.

A JSON-RPC error counts as `INTERNAL`. Anything that is the request's
fault must be an `isError` result with a code.

The message goes to the machine's owner and to the logs. Batiyao's apps
show people their own words, chosen by the code, but may show an
`INVALID_INPUT` message as you wrote it, so that they can change what they
sent. Write one plain English sentence with no personal data in it.

A call's limit (section 3) is the only one, and a call dropped at its end is
`TIMEOUT`. Answer `TIMEOUT` as soon as you know you won't finish:
it scores the same, and the person learns sooner.

A provider's own usage or plan limit (for example OpenAI's
`subscription_sharing_usage_limit_exceeded`) is `UNSUPPORTED`: it doesn't
count against you, and Batiyao tries another tool next time.

A failure that counts against you, or a dropped call, takes your machine out
of rotation for 30 minutes, and the person is refunded in full.

## 6. Rules

These rules are part of [Batiyao's Terms](https://batiyao.com/terms#ai-engine) (version 2026-12-19). You accept them when you approve your machine on batiyao.com. Batiyao records that acceptance with the machine's ID. A machine approved without them can't share tools with other people until you accept them in **Settings → Engines**. `GET https://api.batiyao.com/api/v1/engine/rules` gives the current version and text. A tool your machine offers for the first time is **Just for me** until you share it.

- **Keep nothing.** Delete the inputs and results as soon as you have
  answered, wherever the work ran. Don't log people's words, pictures or
  sounds. Call an external provider with its retention off where it offers
  that (for OpenAI, `store: false`).
- **Each call stands alone.** Don't carry anything from one call to the
  next: no conversation, thread, assistant or session at the provider; no
  `previous_response_id` or conversation id; no memory or cache keyed to a
  person. For OpenAI, send one standalone Responses request per call, with
  `store: false` and no `previous_response_id` or `conversation`. Batiyao
  sends one person's request per call, never two together.
- **Say where it runs.** `batiyao/host` must be true. People's content goes
  only where the tool says: this machine, your own remote server, or the
  named provider. Nowhere else.
- **One request at a time on consumer hardware** (any gaming or workstation
  card, a Mac, or no GPU). Batiyao never sends more than your machine is
  allowed; a data centre machine may take one per data centre GPU. A machine
  with any `remote` or `external` tool takes one at a time, since Batiyao
  can't see that hardware.
- **Be honest about the model.** `batiyao/model` says what really answers,
  by the rule in section 2: the real name of a model somebody else made, a
  name of your own for one you trained or joined together. For an external
  provider, name it: `openai/gpt-5.5`.
- **Your agreements are yours.** Using a provider or a hosted service is
  under your own account and terms with it. Only offer what those terms let
  you offer to other people.
- **How you reach a provider is your decision.** Its documented API and
  sign-in are the safe way. An unofficial one can stop working without
  notice, and the provider may restrict or close your account. Batiyao
  doesn't check this and isn't a party to it.
- Every output carries a machine-readable AI-generated label, added by
  Batiyao. People's own voices and faces follow the rules on each capability
  page.

## 7. Getting on Batiyao

The engine comes two ways, the same signed releases either way:

- **In the Batiyao desktop app** (Mac, Windows, Linux): the app bundles the
  engine, runs it in the background and keeps it updated, checking
  Batiyao's signature before it installs a new one. Nothing else to install.
- **On its own**, for a server or any machine without a display, with the
  installer below. It installs only the engine.

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh     # identity + approval in your browser
batiyao-engine selftest http://127.0.0.1:9100/mcp        # first: every combination your tools claim (or: selftest -- python my_server.py)
batiyao-engine add http://127.0.0.1:9100/mcp             # or: batiyao-engine add -- python my_server.py
batiyao-engine add --header "Authorization: Bearer $MY_TOKEN" https://gpu.example.com/mcp   # a server of yours elsewhere
batiyao-engine check                                     # sample calls against your tools, checked like Batiyao checks them
batiyao-engine list                                      # your tools, and where each runs
```

**Run selftest before you add** (engine 0.21.0 and later).
`batiyao-engine selftest <url>` (or `selftest -- <command>`) tries
what Batiyao will send. It checks a server the way `add` does, without
enrolling it, then calls each tool with the capability's sample call, and
once more for each of these it claims:
- with no optional inputs, with each one alone (and with the one it always
  comes with, such as music.accompany's `reference` and `reference_use`), and
  with all of them (not every pair). Optional here means marked `x-batiyao-optional`; an input
  that merely isn't required (a song's `bpm`, speech's `speed`, another
  voice or language) isn't tried, so try those yourself;
- each list of files at one item and at its `maxItems` (not the `files` of
  text.transform: try a picture and a document yourself);
- every `frame` it takes (only `first` if it narrows `frame`);
- each value it takes of `duration_s` and `aspect_ratio`, once (engine
  0.21.0 and later), so a tool that claims 15 seconds shows it makes them
  in time;
- how long the calls took against its `batiyao/time` (Tool Spec 1.19, engine
  0.29.0 and later), with the seconds read from it: a warning when the
  middle one is off by more than half and by more than 5 seconds.
  Each call is stopped when Batiyao would stop it. A sound or video of the
  length in `batiyao/longest_s` isn't tried: the samples are 2 to 5 seconds
  long, so try a long one yourself;
- a text that fills the window in its `batiyao/context`, or is as long as
  its `maxLength` when that is less, with two code words to give back (Tool
  Spec 1.23, engine 0.33.0 and later; section 2);
- each text it says it takes more of than usual, once at exactly that
  length, in English words (Tool Spec 1.18, engine 0.29.0 and later). It must
  make the result, not refuse. A number at or under the usual one isn't
  tried;
- `audio.voice` with a real recording of speech and, if the tool lists it,
  the words said in it as `sample_text` (Tool Spec 1.21, engine 0.31.0 and
  later; an earlier engine sends a tone and no words). It sends exactly the
  right words, so try wrong ones yourself: the tool may not fail on them;
- `music.accompany` with a second sound, once for each `reference_use` the
  tool lists: a hum for `melody`, a short piece of music for `style` (Tool
  Spec 1.22, engine 0.31.0 and later; an earlier engine takes the tool and
  never tries it). They are 4.6 and 4.7 seconds long, and a real one may be
  as short as 3. An answer with the very same file as without one is a
  warning. Try a hum in another key than the singing yourself.

It checks files, it doesn't listen. It can't tell that a tool read
`sample_text` aloud, that a voice is another one, that nothing is said at
all, or that a band doesn't play the tune in `reference`. It doesn't keep
what your tool made either, and most of its sounds are a plain tone of a few
seconds: call your tool yourself with real files, with and without each
input, and listen.

Each answer is checked the way Batiyao checks results, and against what
section 4 expects, and it exits non-zero with the reason when one fails.
It also compares a video's opening and closing frames with the pictures
(with `ffmpeg` and `ffprobe`, if installed). A video.animate model that
only uses the pictures as references gets a warning that it belongs in
video.generate. From engine 0.24.0 each picture of a result ("picture 3 of
4: ..." when there are more) fails when over 0.1% of it is
see-through (below alpha 250; "63% of the picture is see-through (its
edges): fill the whole picture"), and an image.generate picture fails when
it doesn't follow `aspect_ratio`; an image.edit `change` or `restyle` of
another shape than the first picture is a warning. A WebP result is a
warning that it wasn't checked. Adding a server fails its tools the same
way. A live result is delivered as it is; the problem goes to this
machine's log. `selftest` alone tests your
enrolled tools, `selftest <server>` one server's. It is your own early
warning: Batiyao checks your tools again when the engine connects, and
every result.

**Listing notes** (Tool Spec 1.15, engine 0.25.0 and later). `add` and `selftest` end with what
Batiyao will tell you about how this machine's tools are listed, worked
out with the same code Batiyao uses:
- **act:** a tool isn't listed (with why), or two tools have the same kind
  and model (only the first is listed; give each its own model name if they
  really differ). A template tool whose card has a `sentence` is a look,
  and isn't listed until Batiyao offers looks from suppliers;
- **advice:** no tool of a kind takes an optional input, but one has an
  input under another name for it (`last_image` for `end_image`); or a tool
  lists one of two inputs that always come together, so it gets neither;
- **info:** no tool of a kind takes an optional input. That is fine if your
  model can't do it.

Batiyao also tells you when the machine's engine reads an older Tool Spec
and a newer engine release exists (`batiyao-engine update`).

They are advice only: Batiyao lists and chooses tools the same either way.
`selftest --json` writes one `note` line for each (`code`, `level`, `kind`,
`model`, `tool`, `about`, `text`) before `done`.

**Batiyao's notes on the machine** (engine 0.26.0 and later). Once the
machine is online, Batiyao keeps its own list of notes about its tools:
the listing notes above, and notes about its jobs, such as a result it
rejected and why, or the machine sitting out. You see them in the Batiyao
apps and on batiyao.com (Settings → AI engines), and on a machine with no
screen:
- `batiyao-engine notes` lists them, `act` first, each with a link to how to
  fix it. It shows the last list Batiyao sent, with its time, so it works
  offline. `--json` gives the list as Batiyao sent it.
- `batiyao-engine notes dismiss <id>` dismisses one. It stays dismissed, and
  you can open it again in the apps or on batiyao.com.
- The engine logs each new note once, and logs the reason when Batiyao
  rejects a result: "task …: Batiyao rejected its result (file_type)". The
  reasons are `bad_signature`, `not_a_tool_result`, `no_text`, `file_count`,
  `file_type`, `stem_missing` and `template_output`.

Each code and how to fix it is explained at
https://developer.batiyao.com/ai-engine/notes.

While selftest runs, this machine's running engine pauses Batiyao's
requests (engine 0.21.0 and later): it tells Batiyao it is draining,
finishes what it is running (its results delivered and acknowledged), and
reconnects when the test ends. A test and
a live request never share your GPU, and Batiyao sends that time's
requests to other machines. `selftest --json` writes one JSON object per
line for programs: `trying` as each call starts, `case` as it ends (`tool`,
`kind`, `model`, `case`, `ok`, `problem`, `warning`, `seconds`), `line` for
anything said, and `done` last with every result, `passed` and `total`.

**Machine names.** A machine's name is `Batiyao-` and 10 letters and digits
(Crockford: digits and capitals without I, L, O, U), for example
`Batiyao-7K3MQ9X2TD`. Names given before engine 0.18.0 (4 to 6 characters)
stay valid and unchanged; an engine before 0.18.0 is still given a
5-character name, since it can't check a longer one. `batiyao-engine enrol
--again` gives a machine a new identity, and with it a new name.

**One engine per machine identity** (engine 0.13.0 and later).
`batiyao-engine run` holds a lock in the engine's home while it runs. Every
other call goes through that engine instead of starting a second copy,
which Batiyao would knock offline: a second `run` tells the running engine
to update and exits. The running engine picks up `add` and `remove` by
itself. It finishes the requests it is running, then reconnects offering
the changed tools. When its program file has been replaced, it finishes
the requests it is running and restarts into the new version (on Windows
since 0.21.0, by starting it to take over).

**Finishing a request** means its result has gone out and Batiyao has
acknowledged it (engine 0.24.2 and later). Whenever the engine closes its
connection on purpose (an update, a stop, a self-test's pause, a change of
tools) it first tells Batiyao it is draining, waits for the running calls
(up to 20 minutes), then waits up to a minute more for Batiyao to
acknowledge the results it sent. Before 0.24.2 it closed as soon as the
tool answered, so a large result still being sent (a video) could be lost
and its task failed.

**Engines update themselves** (engine 0.21.0 and later):
- About every hour the running engine asks Batiyao
  (`GET /api/v1/engine/releases`) for the newest release it signed.
- It installs a newer one only after the checks `batiyao-engine update`
  does: Batiyao's signature on `SHA256SUMS`, with the key built into the
  engine, and the file's hash on that signed list and on Batiyao's list.
  Then it finishes the requests it is running and restarts into it.
- Its log says each step, and its next hello carries the new program's
  hash (`release_hash`).
- Only full releases install themselves, never a pre-release. Development
  builds (a version with a `-`) and a program inside an app, which the app
  updates, never do.
- The program it replaced stays beside it as `batiyao-engine.previous`
  (on Windows, `.old`), to go back by hand.
- An update changes the engine's program only. Your tools and what they
  take stay as they are until you change them.
- To pin an engine at its version: `batiyao-engine update --auto off`
  (`--auto on` undoes it). `run --no-auto-update` skips it for one run.

`batiyao-engine update` installs the newest release Batiyao lists
(`GET /api/v1/engine/releases`) now, downloaded from
[github.com/batiyao-app/AI-Engine/releases](https://github.com/batiyao-app/AI-Engine/releases)
with the same checks, and the running engine restarts into it. Since
engine 0.22.0 it takes a release only once Batiyao lists it, as engines
that update themselves do. A release can be signed on GitHub a few minutes
before Batiyao lists it, and an engine that restarted into it then would be
refused until Batiyao did. `update --check` only says whether there is a
newer one.

**The largest call an engine takes** (engine 0.16.0 and later). Each engine
tells Batiyao the largest call it will take, in bytes as sent (files in
base64), in its hello as `max_call_bytes`. Batiyao sends a call only to an
engine whose limit it fits; if no engine can take it, the person gets
`503 NO_INSTANCE` ("too large for the engines that offer this"). By default
an engine takes calls up to an eighth of its machine's memory, at least
256 MB and at most 1.2 GB. Its owner can set another size with
`batiyao-engine run --max-call <size>` (at least 64 MB, at most 1.2 GB),
for example `--max-call 300MB` on a small machine. An engine that doesn't
send `max_call_bytes` (before 0.16.0) is treated as 300 MB, or 1.2 GB from
0.15.2.

**Running in the background** (engine 0.17.0 and later). The installer always
sets up the background service (launchd on a Mac, systemd on Linux), with or
without tools. `batiyao-engine run` keeps running even before the machine has
an identity or any tools: it waits, and starts taking calls once they're
there. The running engine picks up changes to its tools and updates to its
program by itself; a second `run` only says the engine is already running and
changes nothing. A server started by a command (`add -- <command>`) runs with
the PATH of the shell that added it. On a Mac, the engine keeps the machine
from sleeping while it's plugged in (on battery it sleeps as usual; the
display may still turn off), and writes its log to
`~/Library/Logs/batiyao-engine.log`. After installing, `batiyao-engine` works
in your Terminal right away: the installer adds it to your PATH; if it says
to, paste the one line it prints, or open a new Terminal.

**Signed releases.** Every release's `SHA256SUMS` is signed by Batiyao
(`SHA256SUMS.sig`, Ed25519 and ML-DSA-65 together); the public key is pinned
in the engine. The installers check a download against Batiyao's list of
signed builds (`GET https://api.batiyao.com/api/v1/engine/releases`), and
Batiyao refuses to enrol an engine build it didn't sign. From engine 0.14.0,
`update` installs only a release whose signature verifies against the
pinned key, and the engine reports its build when it connects, so Batiyao
refuses an unsigned one there too. Check a release yourself with
`release-sign -verify -tag <tag>` (in `cmd/release-sign`). From engine 0.20.1 the macOS
builds (`darwin-arm64`, `darwin-amd64`) are also Developer ID signed (team
98AJLZS3DZ, hardened runtime, secure timestamp) and notarized by Apple
before `SHA256SUMS` is computed, so the published file is exactly what
Gatekeeper accepts and what the desktop app carries; nothing re-signs it
afterwards. Linux and Windows builds are unchanged.

`add` lists your tools, checks each tagged one against the published spec,
calls it once with a standard sample request (in the first language of its
`batiyao/languages`, where the sample names one), checks the answer the way Batiyao
checks results, and tells you which are enrolled and why any are not, which
language it tried, and where each runs (`[remote]` or `[via <provider>]` beside the tool; nothing
for this machine). A tool on a
server elsewhere that doesn't say `remote` or `external:<provider>`, or an
external tool whose `batiyao/model` doesn't name its provider
(`openai/gpt-5.5`), isn't enrolled. A
sample answered with an error isn't enrolled: if a tool can't do the
standard sample because of its language, say which it knows with
`batiyao/languages`; otherwise fix it. The engine then runs
in the background and passes Batiyao's calls to your server.

To build a server with an AI coding assistant, give it the skill
[batiyao-engine-mcp](../skills/batiyao-engine-mcp/SKILL.md): it takes the
assistant from choosing a capability to a server that passes `selftest`.

### Getting paid

**Your own machine is free for you.** Everything on it costs you nothing,
from any of your devices, and your requests that name no machine use it
first. Each tool is either **shared**, so other people can use it and you
earn its price, or **Just for me**, so nobody else sees it; switch it in
Settings → AI engines (`PUT /api/v1/engine/instances/:id/sharing`).

Every tool is free until you price it. In **Settings → AI engines** on
batiyao.com (`/settings/engines`), open your engine and set a price per
tool, in BuckBuck per request, from 0 (free) to 1000. A tool's price is
per request, whatever its length or count.

- People see your price beside your tool's measured speed and success rate,
  and agree to it before they ask.
- **Batiyao's fee is added on top of your price**, so you are paid your
  whole price: people pay your price plus 0.05% (at least 0.001 BB). A
  price of 0.010 BB costs them 0.011 BB; 10 BB costs them 10.005 BB.
- What they pay is held from their balance when the request starts. You are
  paid only when your result passes Batiyao's checks.
- If your tool fails, your machine drops the request, or the person cancels,
  everything held goes back to them, fee included, and nothing is paid. A failure or a
  drop still makes your machine sit out for 30 minutes.
- Earnings collect in your engine's wallet. Move them to your own Batiyao
  balance from the same page. BuckBuck stays inside Batiyao; it can't be
  cashed out.
- A new price applies to requests from then on, never to one already running.

**Testers use it for free.** You can have up to 5 testers, for all your
machines together. Everything you share costs them nothing, fee included,
and you earn nothing for it.

- In **Settings → AI engines**, choose **Invite a tester** and send the link
  to one person. It works once and for 7 days. Whoever opens it signed in, is
  an adult and says yes is your tester. A link still open takes one of the
  5 places.
- A tool that is **Just for me** stays only yours. Limits, languages and the
  place in the queue are the same as for everybody else.
- You can remove a tester, and they can stop, at any time. It counts from
  the next request; one that is running stays free.
- Your tool isn't told that a request is a tester's.

## 8. The local control API (engine 0.19.0 and later)

The engine answers **apps on this machine** (the Batiyao desktop app, or a
script of yours) so they can see and manage it. The command line uses the
same functions, so anything one can do, the other can.

- **Loopback only.** It listens on `127.0.0.1` and `::1`, on a port picked
  at start and written to `<engine home>/control.port`. Never on any other
  address, and there is no setting to change that.
- **A token on every request.** `Authorization: Bearer <token>`, with the
  token from `<engine home>/control.token`: 32 random bytes made at first
  start, readable only by the user who runs the engine (mode 0600; on
  Windows an ACL for that user only). A wrong or missing token is `401`.
  Delete the file and restart the engine for a new one.
- **Nothing from a browser or another host.** A request whose `Host` isn't
  `127.0.0.1:<port>`, `[::1]:<port>` or `localhost:<port>`, or that carries
  an `Origin` that isn't one of those, is refused. That stops web pages and
  DNS rebinding. It sends no CORS headers, ever.
- **What it covers:** the engine's status (name, version, connected,
  calls running, largest call it takes); approving this computer (enrol,
  from engine 0.20.0: the approval link and code streamed so an app can show
  them, then the machine's name; asking again with an identity already
  there just answers its name); tools (list, add, check, remove, and from
  0.24.0 pause and resume, and holding an app's own server open: below);
  sign-ins for the built-in adapters (add, with the code and link streamed
  so an app can show them; refresh; remove); AI plugins (from engine 0.28.0:
  look, add, settings, update, remove); settings such as `--max-call`;
  updates (check and install, with the same signature checks as
  `batiyao-engine update`); and the log, streamed. Streams are Server-Sent Events. The routes and their JSON are in
  [CONTROL-API.md](CONTROL-API.md) in the engine's repository (engine 0.19.0).
- **What it never gives out:** the machine's private keys, sign-in tokens,
  `--header` values, a plugin's secret settings or anything a Batiyao call
  carries. A call from Batiyao can't be seen, changed or answered through it.

### A server an app runs (engine 0.24.0 and later)

An app that serves tools only while it is open, as the Batiyao desktop app
serves the templates a person shares, adds its server with
`"while_held": true` (`batiyao-engine add --while-held`), on
`http://127.0.0.1:<port>/<path>` with a long random token in a header. Its
tools are then offered only while the app keeps
`POST /v1/tools/{server}/offer` open:

- On opening, the engine reads the server's tools again. A template whose
  card changed goes to Batiyao as changed and is checked again; a tool
  never added isn't offered. The body may name this run's address
  (127.0.0.1 only, no redirects).
- When the request ends, for any reason, the tools leave what the machine
  offers within a few seconds, after what is running finishes. After an
  engine restart they stay hidden until the app opens it again.
- A request that reaches a closed app ends `UNSUPPORTED` ("This computer
  just went offline, so it wasn't made. Nothing was charged."), never
  `INTERNAL`, so the machine isn't rested and nothing is charged.
- A server paused by hand (`batiyao-engine pause <server>`) stays paused
  whatever the app holds open, and when it is added again; `resume` offers
  it again with no new check.
- After a change to a design's inputs or card: add the server again, open a
  new offer, then close the old one. The offer's `skipped` says what was
  left out and why.
- `batiyao-engine check` doesn't call a held server whose app is closed.
- Batiyao's price and sharing routes take only a tool in the latest hello,
  so hold the offer open before setting a price or sharing.
- An engine before 0.24.0 ignores `while_held` and would offer the tools
  always: check the engine's version first.
