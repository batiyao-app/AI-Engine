# The engine's local control API

From engine 0.19.0. The rules are in [MCP-INTERFACE.md section 8](MCP-INTERFACE.md#8-the-local-control-api-engine-0190-and-later);
this page lists the routes and their JSON.

The running engine (`batiyao-engine run`, usually the background service)
answers apps on **this machine only**: the Batiyao desktop app, or a script
of yours. The command line and the control API use the same functions.

## Reaching it

| | |
|---|---|
| Address | `http://127.0.0.1:<port>` or `http://[::1]:<port>`. Never any other address. |
| Port | In `<engine home>/control.port`, written at start (the same port as last time when it's free) and removed when the engine stops. |
| Token | In `<engine home>/control.token`: 32 random bytes as 64 hex characters, readable only by the user who runs the engine. Send `Authorization: Bearer <token>` on every request. Delete the file and restart the engine for a new one. |
| Refused | `401` without the right token. `403` when `Host` isn't `127.0.0.1:<port>`, `[::1]:<port>` or `localhost:<port>`, or when an `Origin` is sent that isn't `http://` one of those. No CORS headers are ever sent, so web pages can't use it. |

The engine home is `~/Library/Application Support/batiyao-engine` on a Mac,
`$XDG_CONFIG_HOME/batiyao-engine` (or `~/.config/batiyao-engine`) on Linux,
`%APPDATA%\batiyao-engine` on Windows, or `$BATIYAO_ENGINE_HOME`.

```sh
H="$HOME/Library/Application Support/batiyao-engine"
curl -H "Authorization: Bearer $(cat "$H/control.token")" "http://127.0.0.1:$(cat "$H/control.port")/v1/status"
```

Errors are JSON: `{"error": "<what went wrong>"}`, with `400` for a bad
request, `404` for something that isn't there, `502` when GitHub can't be
reached, and `503` while the engine is starting.

## Streams

Long work (approving this computer, adding, checking, signing in, updating, the log) answers with
**Server-Sent Events** (`text/event-stream`). Each event is one of:

| Event | Data |
|---|---|
| `line` | `{"text": "..."}`: a line the person would read in the terminal. |
| `code` | `{"link": "https://...", "code": "ABCD-1234"}`: a code to show, with the page to enter it on (enrol adds `expires_at`). |
| `done` | The result (see each route). Ends the stream. |
| `error` | `{"message": "..."}`. Ends the stream. |

Closing the connection cancels the work.

## Routes

### `GET /v1/status`

```json
{
  "name": "Batiyao-7K3MQ9X2TD", "enrolled": true,
  "version": "0.19.0", "release_hash": "sha256:...",
  "state": "connected",
  "calls_running": 0, "calls_at_once": 1,
  "max_call_bytes": 1073741824, "max_call_set": false,
  "log_path": "/Users/you/Library/Logs/batiyao-engine.log"
}
```

`state` is `waiting_for_identity` (not enrolled yet), `waiting_for_tools`,
`connecting`, `connected`, `paused` (a self-test is using this machine,
from 0.21.0) or `stopped`. `log_path` is empty except on a Mac.

### `POST /v1/enrol` (stream, from 0.20.0)

Approves this computer with a Batiyao account, like `batiyao-engine enrol`.
The body is empty, `{}`, or `{"again": true}` to enrol again as a new
instance. The stream sends:

- `code`: `{"link": "https://batiyao.com/...", "code": "ABCD-1234", "expires_at": "2026-12-18T14:05:00Z"}`.
  Show both: the person opens the link while signed in to Batiyao and
  approves this computer. It waits until they do, the code expires, or the
  connection is closed.
- `done`: `{"name": "Batiyao-7K3MQ9X2TD", "enrolled_now": true}`. If this
  computer already has an identity (and `again` isn't set), `done` comes at
  once with its name and `"enrolled_now": false`.

The running engine picks the new identity up within a few seconds.

### `GET /v1/tools`

```json
{
  "servers": [
    {"name": "my-mcp", "url": "http://127.0.0.1:9100/mcp", "headers": ["Authorization"]},
    {"name": "chatgpt-codex", "adapter": "chatgpt"},
    {"name": "comfyui", "adapter": "comfyui"}
  ],
  "tools": [
    {"server": "chatgpt-codex", "name": "generate_image_gpt-image-2", "kind": "image.generate",
     "model": "openai/gpt-image-2", "host": "external:openai"}
  ]
}
```

`headers` lists names only; values are never given out. `host` is `local`,
`remote` or `external:<provider>`. From 0.24.0 each server also says
`while_held` (offered only while an app holds it open), `paused` (taken out
by hand) and `offered` (its tools are in what this machine offers now).

### `POST /v1/tools` (stream)

Enrols an MCP server's tools, like `batiyao-engine add`.

```json
{"name": "my-mcp", "url": "http://127.0.0.1:9100/mcp", "headers": {"Authorization": "Bearer ..."}, "try": true}
{"name": "my-mcp", "command": ["python3", "server.py"], "path": "/opt/homebrew/bin:/usr/bin:/bin"}
```

Give `url` or `command`, not both. `path` is the PATH a command server runs
with (default: the engine's). `try: false` skips the sample calls.
`"while_held": true` (from 0.24.0) is for a server an app runs, at
`http://127.0.0.1:<port>/<path>`: its tools are offered only while the app
holds them open (`POST /v1/tools/{server}/offer`). An engine before 0.24.0
ignores it and would offer them always, so check `GET /v1/status` first.
Adding a server again keeps it paused if the person paused it. The
`done` event:

```json
{"passed": 1, "total": 1, "reports": [
  {"tool": "generate_qwen", "kind": "text.generate", "model": "qwen2.5", "host": "local", "ok": true, "problem": "", "seconds": 1.4}
]}
```

### `POST /v1/tools/check` (stream)

Tries every enrolled tool with a sample request, like `batiyao-engine check`.
`done` as above. From 0.24.0 a `while_held` server no app holds open isn't
called (its saved address may belong to another program by then): its
tools report "the app that runs it isn't open".

### `DELETE /v1/tools/{server}`

Forgets a server and its tools: `{"removed": "my-mcp"}`. For a ChatGPT
account (`chatgpt` or `chatgpt-<label>`) it also revokes and deletes the
sign-in: `{"removed": "chatgpt-codex", "sign_in_deleted": true, "revoked": true}`.
For a ComfyUI workflow (`comfyui` or `comfyui-<label>`) it also deletes its
mapping: `{"removed": "comfyui", "mapping_deleted": true}`.

### `PATCH /v1/tools/{server}` (from 0.24.0)

`{"paused": true}` takes a server's tools out of what this machine offers,
keeping its setup, like `batiyao-engine pause`; `{"paused": false}` puts
them back, with no new check. The answer is `{"server": "my-mcp", "paused":
true}`; `404` for an unknown server. The running engine finishes what it is
running, then says hello again. A paused server stays paused whatever an
app holds open, and when the server is added again.

### `POST /v1/tools/{server}/offer` (stream, from 0.24.0)

For a server added with `while_held`: its tools are offered for as long as
this request stays open. The app that runs the server holds it while the
app is there to answer (the Batiyao desktop app does, for the templates a
person shares). The body may name this run's address, since an app's port
can change between runs:

```json
{"url": "http://127.0.0.1:53817/mcp"}
```

Only plain `http` to `127.0.0.1` with a port, and the engine follows no
redirects there: the server's saved headers (its token) go to it. Without
a body the saved address is used.

On opening, the engine reads the server's tools again: a template whose
card changed goes to Batiyao as changed (and is checked again there), and a
tool that was never added, or no longer passes the standard's check, is not
offered. Then the running engine finishes what it is running and says hello
again. Once Batiyao has welcomed it, the stream sends `offered`:

```json
{"tools": ["tpl_my_birthday"], "paused": false,
 "skipped": [{"tool": "tpl_old_card", "problem": "batiyao/template: ... (after a change to its inputs, add the server again)"}]}
```

`skipped` lists what was left out and why: a tool not added on this
machine yet, one whose kind or model changed, one the server no longer
lists, or a template whose card no longer passes against the inputs it was
added with. A keep-alive comment follows every 30 seconds. A paused server
sends `{"tools": [], "paused": true, ...}` at once and offers nothing; if
the person resumes it (or pauses it) while the request is open, `offered`
comes again with the new state.

**A changed design** (new inputs or card): add the server again (`POST
/v1/tools`, so the new inputs and card are checked), then open a new offer,
then close the old one. The tools held are those of the newest offer: if
the app only adds again, the old card stays held beside the new inputs and
Batiyao refuses the tool until a new offer is opened.

When the request ends, for any reason (the app quits, crashes or is
killed), the tools leave what this machine offers: after 3 seconds, so an
app that reopens at once causes no second reconnect, and after what is
running finishes. The state is never saved: after an engine restart the
tools stay hidden until the app opens the request again, so an app should
reopen it whenever it ends while the app runs (waiting 1 to 30 seconds
between tries). A request that reaches a closed app ends `UNSUPPORTED`
("This computer just went offline, so it wasn't made. Nothing was
charged."), never `INTERNAL`, so the machine isn't rested.

Errors: `404` for an unknown server; `409` with `"code": "NOT_WHILE_HELD"`
for a server not added with `while_held`; `400` for an address that isn't
`http://127.0.0.1:<port>/<path>`; `502` when the server's tools can't be
read.

Batiyao's price and sharing routes take only a tool that is in the
latest hello: hold the offer open before setting a template's price or
sharing it.

### `POST /v1/adapters/chatgpt` (stream)

Connects a ChatGPT account, like `batiyao-engine add chatgpt`.

```json
{"account": "codex", "method": "device-code", "try": true}
```

`method` is:

- `device-code`: the warning comes as `line` events, then a `code` event
  with the link and code to show the person. It waits up to 15 minutes for
  them to enter it.
- `browser`: Sign in with ChatGPT, opened in this machine's browser.
- `refresh`: enrols the account's tools again from its saved sign-in, with
  no new code.

`account` is the label (empty for the default `chatgpt`). `done` carries
the tool reports, as for `POST /v1/tools`.

### `POST /v1/adapters/comfyui` (stream, from 0.21.0)

Offers one of the owner's ComfyUI workflows as a tool, like `batiyao-engine
add comfyui` (MCP-INTERFACE, "ComfyUI").

```json
{"label": "", "url": "http://127.0.0.1:8188", "dir": "/Users/me/ComfyUI",
 "kind": "video.animate", "model": "wan2.2-flf2v-a14b",
 "workflow": {"1": {"class_type": "LoadImage", "inputs": {"image": "start.png"}}, "...": {}},
 "bind": [{"node": "6", "input": "text", "from": "prompt"},
          {"node": "1", "input": "image", "from": "first_image"}],
 "unlink": [{"node": "5", "input": "end_image", "unless": "last_image"}],
 "output": "9", "frames": {"5": 81}, "long_side": 832, "takes": ["end_image"],
 "try": true}
```

video.generate gives `"sizes": {"9:16": [480, 832]}` instead of
`long_side`. The mapping is checked before anything starts (400 with the
reason): ComfyUI on this machine, a real model tag, every input bound
present in the workflow. The stream then runs it once for real (unless
`try` is false) and `done` carries the report, as for `POST /v1/tools`. A
mapping that fails its try changes nothing.

### `GET /v1/adapters/comfyui/{server}` (from 0.21.0)

The saved mapping, in the same form, to change and send again.

### `GET /v1/settings`, `PATCH /v1/settings`

```json
{"max_call_bytes": 314572800, "max_call_set": true, "max_call_default": 1073741824,
 "auto_update": true, "auto_update_never": ""}
```

`PATCH` with `{"max_call_bytes": 314572800}` sets the largest call this
engine takes (64 MB to 1.2 GB, where 1 MB is 2^20 bytes and 1 GB is
1000 MB); `{"max_call_bytes": null}` goes back to the default. It answers
with the settings. The running engine picks a change up within a few
seconds.

`auto_update` is whether the engine installs new releases Batiyao signed by
itself (engine 0.21.0 and later; on unless the owner turned it off).
`PATCH` with `{"auto_update": false}` pins it at its version, as
`batiyao-engine update --auto off` does. `auto_update_never` says why this
engine never updates itself whatever the setting (a development build, or
a program inside an app), or is empty.

### `GET /v1/update`, `POST /v1/update` (stream)

`GET`: `{"current": "0.19.0", "latest": "0.19.1", "newer": true}`.

`latest` is the newest release Batiyao lists (`GET /api/v1/engine/releases`;
GitHub's latest release before engine 0.22.0). `POST` installs it with the
same checks as `batiyao-engine update` (Batiyao's signature on `SHA256SUMS`,
then the file's hash, on that list and on Batiyao's). `done`: `{"updated": true, "version": "0.19.1", "restarts": true}`.
The engine then restarts into it, so the app should reconnect (on Windows
since 0.21.0 too; earlier engines there answered `restarts: false` and
took it at the next start).

### `POST /v1/selftest` (stream, from 0.21.0)

Runs a self-test, like `batiyao-engine selftest`: every combination each
tool claims, each answer checked as Batiyao checks it. The body names an
enrolled server, `{"server": "my-models"}`, or one not added yet,
`{"url": "http://127.0.0.1:9100/mcp", "headers": {...}}` or
`{"command": ["python3", "server.py"], "path": "..."}`; `{}` tests every
enrolled tool. While it runs the engine pauses Batiyao's requests (as
`POST /v1/hold`). The stream sends:

- `trying`: `{"tool": "animate", "kind": "video.animate", "model": "wan2.2-flf2v-a14b", "case": "with end_image, frame first"}`
- `case`: the same with `"ok": true` or `false`, `"problem"`, `"warning"`
  (for example a video that doesn't open on its picture) and `"seconds"`
- `line`: `{"text": "..."}`
- `done`: `{"ok": true, "passed": 5, "total": 5, "tools": [...], "cases": [...], "notes": [...]}`;
  `tools` lists servers or tools that failed before any call (each with a
  `problem`). `notes` (from 0.25.0) are Batiyao's listing notes for this
  machine with the tools tested: `{"code", "level", "kind", "model",
  "tool", "about", "text"}`, advice only (see MCP-INTERFACE.md, section 7).
- `error`: `{"message": "..."}`

One self-test runs at a time; a second waits for the first. From 0.24.0 the
pause outlasts the engine reopening (a change to its tools, or an app
opening or closing what it holds).

### `GET /v1/notes` (from 0.26.0)

The notes Batiyao last sent about this machine's tools (PLATFORM_REQUIREMENTS
§161.5), kept by the engine, so it answers offline too:
`{"received_at": "2026-12-24T15:46:00Z", "notes": [...]}`. Each note is as
Batiyao sent it: `{id, code, level, state, kind, model, tool, about, text,
more, since, last_at}`, with `kind`, `model` and `tool` absent for a note
about the whole machine. Codes are only ever added: show `text` for one you
don't know, and read a `level` you don't know as `info`. Before Batiyao has
sent any, it is `{"notes": []}`, without `received_at`.

### `PUT /v1/notes/{id}` (from 0.26.0)

`{"state": "dismissed"}` dismisses an open note: the engine tells Batiyao
and takes it off its list. That is the only state it sets (a note is opened
again in the apps or on batiyao.com). `204` when done; `404` for an id not in
the list; `409` when the engine isn't connected to Batiyao; `400` for any
other body.

### `POST /v1/hold` (stream, from 0.21.0)

Pauses Batiyao's requests to this engine for as long as the request stays
open: the engine tells Batiyao it is draining, finishes what it is
running (from 0.24.2, until Batiyao has acknowledged each result, up to a
minute after the last call ends), then sends `held` (`{"paused": true}`, or `false` when no engine
is running) and a keep-alive comment every 30 seconds. Closing the
request ends the hold, and the engine reconnects at once. For a test the
app runs itself on this machine's GPU.

### `GET /v1/log` (stream)

The engine's last 500 log lines as `line` events, then each new line as it
happens. A keep-alive comment comes every 30 seconds.

## What it never gives out

The machine's private keys, sign-in tokens, `--header` values, or anything
a call from Batiyao carries. A call from Batiyao can't be seen, changed or
answered through it.
