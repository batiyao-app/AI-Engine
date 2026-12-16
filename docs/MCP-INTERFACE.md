# Plugging your AI into Batiyao: the MCP interface

You run the models, on your own machine and GPU. Batiyao sends you work. The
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
  to your MCP server unchanged, signing the answer. It opens no port: it
  connects out to Batiyao.
- **Your MCP server** does one thing: turn a call into a result.

## 1. Your MCP server

Any MCP server works (any language, any SDK), on one of two transports:

| Transport | How the engine reaches it |
|---|---|
| **stdio** | The engine starts your server itself: `batiyao-engine add -- <command> [args...]` |
| **Streamable HTTP** | Your server listens on this machine (e.g. `http://127.0.0.1:9100/mcp`): `batiyao-engine add http://127.0.0.1:9100/mcp`. Keep it on loopback; nothing needs to be public. |

The engine speaks MCP `2025-06-18`: `initialize`, `notifications/initialized`,
`tools/list` and `tools/call`.

## 2. One tool per capability and model

Each tool says which Batiyao capability it serves, and with which model, in
its `_meta`:

```json
{
  "name": "make_picture",
  "description": "Pictures with my FLUX model",
  "inputSchema": { ... exactly the capability's input schema ... },
  "_meta": { "batiyao/kind": "image.generate", "batiyao/model": "my-flux-1" }
}
```

- `batiyao/kind` is one of the capabilities in [capabilities/](capabilities/README.md).
  Tools without it are ignored, so your server can offer other tools too.
- `batiyao/model` names your model: letters, digits, `.`, `_`, `:`, `/`, `-`,
  2 to 80 characters. People choose by it, and Batiyao keeps a measured
  record (response time, success rate) per model per supplier. Two tools may
  serve the same kind with different models.
- `batiyao/languages` (optional) lists the only languages the tool serves,
  as ISO 639-1 codes: `["hi", "my"]`. Batiyao then sends it only requests in
  those languages, and `batiyao-engine add` tries it in the first one. Leave
  it out if the tool takes any language the capability allows.
- `inputSchema` must be the capability's input schema as published (each
  capability page has it, and the engine checks it when you enrol). Your tool
  may accept less only by answering `UNSUPPORTED` for what it can't do.

## 3. Calls

`tools/call` arguments are the capability's inputs. **Files the person gave
arrive inline**, never as links:

```json
{ "data": "<base64>", "mime_type": "image/png", "name": "kite.png" }
```

They are already prepared on the person's device (location removed,
re-encoded), at most 50 MB each. Your server needs no internet access and
never sees Batiyao's links or who the person is.

A call may take as long as the work takes; Batiyao waits up to 15 minutes.
If the person cancels, the engine stops waiting for your answer (a stdio
call's reply is dropped; an HTTP call's request is closed): stop the work if
you can, and keep nothing.

## 4. Results

Answer with ordinary MCP content:

| You made | Content item |
|---|---|
| text | `{"type": "text", "text": "..."}` |
| a picture | `{"type": "image", "data": "<base64>", "mimeType": "image/png"}` |
| sound or a song | `{"type": "audio", "data": "<base64>", "mimeType": "audio/mpeg"}` |
| a video | `{"type": "resource", "resource": {"uri": "batiyao:result/1", "mimeType": "video/mp4", "blob": "<base64>"}}` |

- A separated stem says which one: `"_meta": {"batiyao/stem": "vocals"}` on
  that audio item.
- You may name the exact model and version that ran in the result's
  `_meta`: `{"batiyao/model": {"name": "my-flux-1", "version": "2026-12"}}`.
- Each capability page says what it must return (text or files, how many,
  which types). Batiyao checks every result, including each file's actual
  bytes against its type; a result that doesn't match is not delivered and
  counts against you.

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
| `TOO_LARGE` | Over your limits | no |
| `TIMEOUT` | It took too long | yes |
| `INTERNAL` | Anything else went wrong | yes |

A failure that counts against you, or a dropped call, takes your machine out
of rotation for 30 minutes, and the person is refunded in full.

## 6. Rules

- **Keep nothing.** Delete the inputs and results as soon as you have
  answered. Don't log people's words, pictures or sounds.
- **Use only your own machine.** Don't send people's content to other
  services.
- **One request at a time on consumer hardware** (any gaming or workstation
  card, a Mac, or no GPU). Batiyao never sends more than your machine is
  allowed; a data centre machine may take one per data centre GPU.
- **Be honest about the model.** `batiyao/model` must be what runs.
- Every output carries a machine-readable AI-generated label, added by
  Batiyao. People's own voices and faces follow the rules on each capability
  page.

## 7. Getting on Batiyao

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh     # identity + approval in your browser
batiyao-engine add http://127.0.0.1:9100/mcp             # or: batiyao-engine add -- python my_server.py
batiyao-engine check                                     # sample calls against your tools, checked like Batiyao checks them
```

`add` lists your tools, checks each tagged one against the published spec,
calls it once with a standard sample request (in its first
`batiyao/languages`, if it lists any), checks the answer the way Batiyao
checks results, and tells you which are enrolled and why any are not. A
sample answered with an error isn't enrolled: if a tool can't do the
standard sample, narrow it with `batiyao/languages` or fix it. The engine then runs
in the background and passes Batiyao's calls to your server.

To build a server with an AI coding assistant, give it this page and the
capability pages you want to offer.

### Getting paid

Every tool is free until you price it. In **Settings → AI engines** on
batiyao.com (`/settings/engines`), open your engine and set a price per
tool, in BuckBuck per request, from 0 (free) to 1000.

- People see your price beside your tool's measured speed and success rate,
  and agree to it before they ask.
- The price is held from their balance when the request starts. You are
  paid only when your result passes Batiyao's checks; Batiyao keeps a 0.05%
  fee.
- If your tool fails, your machine drops the request, or the person cancels,
  the whole price goes back to them, and nothing is paid. A failure or a
  drop still makes your machine sit out for 30 minutes.
- Earnings collect in your engine's wallet. Move them to your own Batiyao
  balance from the same page. BuckBuck stays inside Batiyao; it can't be
  cashed out.
- A new price applies to requests from then on, never to one already running.
