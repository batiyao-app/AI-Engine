---
name: batiyao-engine-mcp
description: Build, fix or test an MCP server that offers an AI model (text, pictures, video, speech, music) to people on Batiyao through the Batiyao AI Engine, following the Batiyao Tool Spec. Use when someone wants to connect their own GPU, model, ComfyUI or AI provider account to Batiyao, become a Batiyao AI provider, add a tool with batiyao/kind, or fix a failing "batiyao-engine selftest", "add" or "check".
license: Apache-2.0
metadata:
  source: https://github.com/batiyao-app/AI-Engine/blob/main/skills/batiyao-engine-mcp/SKILL.md
---

# Build an MCP server for the Batiyao AI Engine

You write an ordinary MCP server. The Batiyao AI Engine, a program on the same machine, passes people's requests to it and sends the results back. Your server only turns one call into one result: it needs no account, no internet address and no Batiyao library.

**You are done when `batiyao-engine selftest` passes for every tool.** Work towards that, not towards your memory of the spec.

This file is the way to work. The spec itself is on these pages, and they win where they say something else:

- The interface: <https://developer.batiyao.com/ai-engine.md>
- The kinds of work, one page each: <https://developer.batiyao.com/ai-engine/README.md>, then `https://developer.batiyao.com/ai-engine/<kind>.md`
- The current Tool Spec version: <https://batiyao.com/spec/ai-engine/v1/index.json>
- The source and examples: <https://github.com/batiyao-app/AI-Engine>

It's the wrong skill for a service that people's own Batiyao AI connects to (<https://developer.batiyao.com/mcp.md>), for a plugin (<https://developer.batiyao.com/ai-plugins.md>) and for a mini app (<https://developer.batiyao.com/miniapps.md>).

## 1. Settle what it offers

Find out what you can by looking at the machine, and ask the person the rest:

1. **Which model runs**, with its exact version. If there is none yet, build a test tool: its `batiyao/model` has `test` or `reference` as a whole word (`my-test-model`), only its owner ever sees it, and it alone may ignore inputs.
2. **Which kind it serves.** Read the list of kinds and pick by what the model really does. One tool is one kind with one model; a server can have many.
3. **Where it runs**: `local` (this machine), `remote` (the person's own server elsewhere) or `external:<provider>` (a provider's API, on the person's account).
4. **Whether they may offer it to others.** The model's licence or the provider's terms decide. Say what you found and let the person decide.

If the model runs in ComfyUI, or the provider is ChatGPT, look first at the engine's built-in adapters (section 1 of the interface page). They may need no server at all.

## 2. Take the schema from the spec

Read the whole page of each kind before you write code: "What good work is" says what the result must be. Then save the page's `inputSchema`. Never write it from memory, and never let a library make it from a function's arguments:

```sh
kind=image.generate
curl -fsSL "https://developer.batiyao.com/ai-engine/$kind.md" |
  awk '/^```json$/{f=1;next} /^```$/{if(f)exit} f' > "$kind.schema.json"
grep -q '"properties"' "$kind.schema.json" && echo saved
```

(`template` has no fixed schema: follow its page instead.)

If the model can do less, or takes more text, change only this, in the saved schema:

| The model | Change |
|---|---|
| doesn't do an input marked `"x-batiyao-optional": true` | take that input out, and every input that `dependentRequired` names with it: those come only together |
| takes fewer items of an optional list | give the list a lower `maxItems` |
| does only some values of an input marked `"x-batiyao-narrowable": true` | leave only those in its `enum`, and always the input's `default`: a request that leaves the input out means that one |
| reads less or more text in an input marked `x-batiyao-longest` | set its `maxLength`: 100 or more, up to that number |

Everything else stays: every other input is there, and nothing more is `required`. A smaller `maximum` or a `pattern` of your own is not read, so you would still get the full range. What the model can't do and the schema can't say is an answer: `UNSUPPORTED` (section 5).

## 3. Describe the tool

In the tool's `_meta`:

| Key | Write |
|---|---|
| `batiyao/kind` | the kind, such as `image.generate` |
| `batiyao/model` | what answers, in lowercase letters, digits and `. : / -`: the real name and version of a model somebody else made, such as `flux-2-klein-9b`, or a name and version of the person's own for a model they trained or several they joined into one tool, such as `my-song-1`. For a provider, start with its name: `openai/gpt-5.5`. Never "batiyao", or a name that makes people think of a model or company that isn't in it |
| `batiyao/host` | `local`, `remote` or `external:<provider>`. It must be true: people see it |
| `batiyao/time` | how many seconds it usually takes, such as `{"fixed_s": 4, "per": {"count": 9}}`: 4, and 9 more for each picture. The kind's page says which inputs `per` may name. A unit is one second of `duration_s` or of a sound or video, 1,000 characters of a text, or one item. Guess now and measure when it works (section 6). A job is stopped 5 minutes after this time, or after 15 minutes if you leave it out |
| `batiyao/languages` | only for words spoken, heard, answered or sung: the languages in the model's own documentation, such as `["hi", "en"]`. Leave it out if the documentation doesn't say |
| `batiyao/longest_s` | the longest sound or video it takes in seconds, such as `{"audio": 30}`, if there is a limit |
| `batiyao/context` | only for `text.generate` and `text.transform`: the tokens one request really gets on the running model, question and answer together, and the most one answer takes, such as `{"window": 32768, "answer": 4096}`. Never the number on the model's card: read it from the server, or send it with each request (Ollama's `/api/chat`: `num_ctx` in `options`, and beside `options` `"truncate": false` and `"shift": false`, or it drops the beginning of a long text without a word). `answer` is at most 8192, and half the window. A text too long for the model is `INVALID_INPUT`. Then give `prompt` a `maxLength` of about 4 characters for each token of `window` less `answer`, at most 400000. Leave it out if you don't know it |

## 4. Write the server

**stdio** is simplest: the engine starts your program and keeps it running, so the model stays loaded (with a `remote` or `external` tool in it, it is started for each call). Use Streamable HTTP if the server is on another machine (HTTPS only) or already runs by itself.

This is a complete stdio server in Python with no libraries. Change the marked parts and nothing else. Requests can arrive at the same time, each in a thread of its own: if the model can do only one, let the others wait their turn, and end that wait too when `stop` is set.

```python
#!/usr/bin/env python3
"""An MCP server for the Batiyao AI Engine, over stdio."""
import base64, json, os, pathlib, shutil, subprocess, sys, tempfile, threading, time

# Only MCP messages may reach stdout, so everything else goes to stderr.
wire = os.fdopen(os.dup(1), "w", encoding="utf-8", newline="\n")
os.dup2(2, 1)
HERE = pathlib.Path(__file__).resolve().parent


class Refused(Exception):
    """Why a request can't be done: a code of section 5 and one plain sentence."""
    def __init__(self, code, message):
        super().__init__(message)
        self.code = code


def text(s): return {"type": "text", "text": s}
def picture(data, mime="image/png"): return {"type": "image", "data": base64.b64encode(data).decode(), "mimeType": mime}
def sound(data): return {"type": "audio", "data": base64.b64encode(data).decode(), "mimeType": "audio/mpeg"}
def video(data): return {"type": "resource", "resource": {"uri": "batiyao:result/1", "mimeType": "video/mp4", "blob": base64.b64encode(data).decode()}}
def file_bytes(f): return base64.b64decode(f["data"])  # a person's file: {data, mime_type, name}


def run(command, stop):
    """Run a program such as ffmpeg, and end it when the person cancels."""
    p = subprocess.Popen(command, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    while p.poll() is None:
        if stop.wait(0.05):
            p.kill()
            p.wait()
    if p.returncode:
        raise RuntimeError("the program failed")


# ---- change this: load the model once, here, and do the work ----
def make_picture(inputs, folder, stop):
    """One request in, a list of content items out. inputs has the defaults
    filled in. folder is this call's own, deleted afterwards. When
    stop.is_set(), the person cancelled: end the work at once."""
    raise Refused("UNSUPPORTED", "This tool isn't finished yet.")


# ---- change this: one line for each kind and model ----
def tool(name, description, kind, model, make, **meta):
    schema = json.loads((HERE / f"{kind}.schema.json").read_text(encoding="utf-8"))
    return name, make, {"name": name, "description": description, "inputSchema": schema,
                        "_meta": {"batiyao/kind": kind, "batiyao/model": model, **{f"batiyao/{k}": v for k, v in meta.items()}}}


TOOLS = [
    tool("make_picture", "Pictures with my model", "image.generate", "my-test-model", make_picture,
         host="local", time={"fixed_s": 4, "per": {"count": 9}}),
]

# ---- nothing to change below ----
BY_NAME = {name: (make, listed["inputSchema"]) for name, make, listed in TOOLS}
MINE = "my-batiyao-tools-"
writing, running = threading.Lock(), {}


def send(message):
    with writing:
        wire.write(json.dumps(message, separators=(",", ":")) + "\n")
        wire.flush()


def checked(inputs, schema):
    """The inputs with the defaults filled in, or why they don't fit."""
    known = schema["properties"]
    for name in schema.get("required", []):
        if name not in inputs:
            raise Refused("INVALID_INPUT", f"{name} is missing.")
    for name, others in schema.get("dependentRequired", {}).items():
        if name in inputs and not all(other in inputs for other in others):
            raise Refused("INVALID_INPUT", f"{name} comes only with {' and '.join(others)}.")
    for name, value in inputs.items():
        if name not in known:
            raise Refused("INVALID_INPUT", "There is an input this tool doesn't take.")
        if value not in known[name].get("enum", [value]):
            raise Refused("INVALID_INPUT", f"{name} has a value this tool doesn't take.")
        most = known[name].get("maxLength" if isinstance(value, str) else "maxItems")
        if most and isinstance(value, (str, list)) and len(value) > most:
            raise Refused("INVALID_INPUT", f"{name} is too long: at most {most}.")
    return {**{name: p["default"] for name, p in known.items() if "default" in p}, **inputs}


def answer(params, stop):
    try:
        if params.get("name") not in BY_NAME:
            raise Refused("INVALID_INPUT", "There is no such tool.")
        make, schema = BY_NAME[params["name"]]
        with tempfile.TemporaryDirectory(prefix=MINE) as folder:
            return {"content": make(checked(params.get("arguments") or {}, schema), pathlib.Path(folder), stop)}
    except Refused as e:
        code, message = e.code, str(e)
    except Exception as e:  # say what broke, never what the person sent
        print(f"{params.get('name')} failed: {type(e).__name__}", file=sys.stderr)
        code, message = "INTERNAL", "The model failed."
    return {"isError": True, "content": [text(message)], "structuredContent": {"code": code, "message": message}}


def call(id_, params, stop):
    result = answer(params, stop)
    if not stop.is_set():
        send({"jsonrpc": "2.0", "id": id_, "result": result})
    running.pop(id_, None)


for old in pathlib.Path(tempfile.gettempdir()).glob(MINE + "*"):  # left by a crash; a newer one may be at work
    if time.time() - old.stat().st_mtime > 7200:
        shutil.rmtree(old, ignore_errors=True)
for line in sys.stdin.buffer:  # one message a line, up to 1.2 GB with files in it
    if not line.strip():
        continue
    m = json.loads(line)
    method, id_, params = m.get("method"), m.get("id"), m.get("params") or {}
    if method == "notifications/cancelled":
        if params.get("requestId") in running:
            running[params["requestId"]].set()
    elif id_ is None:
        pass
    elif method == "tools/call":
        running[id_] = threading.Event()
        threading.Thread(target=call, args=(id_, params, running[id_]), daemon=True).start()
    elif method == "initialize":
        send({"jsonrpc": "2.0", "id": id_, "result": {"protocolVersion": "2025-06-18", "capabilities": {"tools": {}},
              "serverInfo": {"name": "my-batiyao-tools", "version": "1.0.0"}}})
    elif method == "tools/list":
        send({"jsonrpc": "2.0", "id": id_, "result": {"tools": [t for _, _, t in TOOLS]}})
    elif method == "ping":
        send({"jsonrpc": "2.0", "id": id_, "result": {}})
    else:
        send({"jsonrpc": "2.0", "id": id_, "error": {"code": -32601, "message": "Method not found"}})
for stop in list(running.values()):  # the engine closed the connection: end the work and delete its files
    stop.set()
for _ in range(50):  # the engine waits 3 seconds
    if not running:
        break
    time.sleep(0.05)
```

Keep the `.schema.json` files beside it.

### With an MCP library instead

- **Give it your saved schema.** Libraries that make one from a function or a type (FastMCP and `MCPServer` in Python, `McpServer` with zod in TypeScript) write another one, and the tool isn't accepted. Use the low-level server: `mcp.server.lowlevel.Server` in Python, `Server` from `@modelcontextprotocol/sdk/server/index.js` in TypeScript. The TypeScript one is marked deprecated; it's still the right one here.
- **Raise its size limits.** `selftest` sends small files, so a server that refuses real ones passes it. A file can be 100 MB, which is 134 MB as sent: allow that for each file the tool takes. The TypeScript library stops at 10 MB over stdio (`maxBufferSize`) and 4 MB over HTTP (`maxRequestBodySize`), its `createMcpExpressApp()` at 100 KB whatever you set (use plain `node:http`), and the Python one at 4 MB over HTTP (`max_request_body_size`). A proxy in front has a limit of its own.
- **Check the arguments yourself** against your schema and answer `INVALID_INPUT`. The low-level servers don't, or they answer without a code, and that counts against the machine.
- **Over stdio, print nothing to stdout.** Logs go to stderr.

### Over HTTP

- The engine opens an MCP session for each call: `initialize`, one `tools/call`, `DELETE`. Give out session ids and keep the open sessions: a cancellation is a second `POST` in the same session, and a server without sessions can't tell which call it means. Nothing else is kept from one call to the next.
- On this machine, listen on `127.0.0.1` only, and refuse a request with an `Origin` header: it comes from a web page. Elsewhere, use HTTPS and check a token on every request.
- The engine doesn't start your server. It has to run by itself, also after a restart of the machine.

## 5. Take the call, give the result

**In:**

- Files come inline as `{"data": "<base64>", "mime_type": ..., "name": ...}`. The bytes say what the file is; `name` is never a path.
- Turn a picture by its EXIF orientation, flatten what is see-through, and refuse an animated one with `INVALID_INPUT`.
- An input left out means its `default` in the schema. Batiyao doesn't fill it in (the server above does).
- Honour every input. Never cut the person's words silently: if the model can't read all of them, answer `INVALID_INPUT` and say about how much it takes.

**Out:** the content items the kind's page asks for, no more and no fewer.

- A video is H.264, `yuv420p`, 24 to 30 fps, with a long side of at most 1920, and AAC if it has sound: `ffmpeg … -c:v libx264 -pix_fmt yuv420p -movflags +faststart -c:a aac`. If the kind has `aspect_ratio`, the short side is 720 or more; if not, keep the shape of the person's picture or video.
- A picture fills its frame, with nothing see-through (only `image.edit` with `remove_background` may), and follows `aspect_ratio`.
- Sound is MP3. A stem from `audio.separate` says which one it is: `"_meta": {"batiyao/stem": "vocals"}` on the item.
- Add no watermark and no "made with AI" mark: Batiyao does that.

**Errors** are results too: `isError` true, a sentence, and a code in `structuredContent`.

| Code | When | Counts against the machine |
|---|---|---|
| `INVALID_INPUT` | the request can't be done as asked: a file nobody can read, a text too long for the model, a value your schema leaves out | no |
| `UNSUPPORTED` | the tool doesn't do this part, or a provider's limit is reached | no |
| `REFUSED_CONTENT` | against the model's or provider's rules | no |
| `TOO_LARGE` | the files are too big (never a text) | no |
| `TIMEOUT` | it won't finish in time | yes |
| `INTERNAL` | it broke | yes |

One that counts, or no answer at all, and the machine gets no requests for 30 minutes.

The sentence is plain English and never repeats what the person sent. Don't add rules of your own about what people may ask for.

**Rules the person agrees to with Batiyao, so the code must keep them:**

- **Keep nothing.** Delete every file of a call when it ends, also when it fails or is cancelled, and what a crash left when the server starts. A second copy of your server may be running, so never delete the files it is using. Never log words, pictures or sounds.
- **Each call stands alone.** No memory, session or cache from one call to the next. At a provider, turn its keeping off (OpenAI: `store: false`, no `previous_response_id`).
- **Say the truth** about the model and where it runs, and send a person's content nowhere else.
- **Stop when cancelled**, and end the programs you started, so that the next request doesn't wait.

## 6. Test it until it passes

`selftest` needs no account and shows nothing to anybody. If `batiyao-engine` isn't on the machine, take the program alone (on Windows it is `batiyao-engine-windows-amd64.exe`):

```sh
os=$(uname -s | tr A-Z a-z); case "$(uname -m)" in x86_64|amd64) cpu=amd64 ;; *) cpu=arm64 ;; esac
curl -fsSL -o batiyao-engine "https://github.com/batiyao-app/AI-Engine/releases/latest/download/batiyao-engine-$os-$cpu"
sum=$({ sha256sum batiyao-engine 2>/dev/null || shasum -a 256 batiyao-engine; } | cut -d' ' -f1)
[ ${#sum} = 64 ] && curl -fsSL https://api.batiyao.com/api/v1/engine/releases | grep -q "$sum" && chmod +x batiyao-engine || { rm -f batiyao-engine; echo "not a build Batiyao signed"; }
```

Then, with `ffmpeg` and `ffprobe` installed if a tool makes videos (without them the videos aren't checked):

```sh
./batiyao-engine selftest -- python3 /full/path/to/server.py     # stdio
./batiyao-engine selftest http://127.0.0.1:9100/mcp              # Streamable HTTP
```

It lists the tools, says why one isn't accepted, calls each with every combination it claims and checks every answer. It exits 0 when all of them pass. Fix the server, never the test, and run it again. If a tool can't do a combination, take the claim out of its schema (section 2).

Then try what `selftest` doesn't, and look at the results yourself:

- **a real file of 30 MB or more**, if it takes files;
- the inputs that aren't required, one at a time (`speed`, `bpm`, `negative_prompt`, a second voice or language);
- the longest text, sound and video the tool says it takes;
- a second sound for the band (`reference` in `music.accompany`), if it takes one: a hum in another key than the singing, one of 3 seconds, noise, and the same request without it, which must sound different;
- a request in Hindi or another script, if it takes words;
- a cancelled call, and one with the connection closed in the middle: the work stops and no file is left.

Last, time a small and a large request with nothing else running, and put the usual numbers in `batiyao/time`.

## 7. Hand it over

These steps are the person's. Give them the commands and don't do them yourself: approving the machine means accepting [Batiyao's rules for providers](https://batiyao.com/terms#ai-engine).

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh                 # or the Batiyao desktop app, which has the engine in it
batiyao-engine add -- /full/path/to/python3 /full/path/to/server.py   # full paths: the engine runs in the background, from another folder
batiyao-engine add http://127.0.0.1:9100/mcp                          # or a server that is already running here
batiyao-engine list
```

For a server elsewhere: `batiyao-engine add --header "Authorization: Bearer $TOKEN" https://gpu.example.com/mcp`. Never put a secret in the address.

A new tool is **Just for me** until its owner shares it. Sharing, the price and up to 5 free testers are in Batiyao under Settings → AI engines, and `batiyao-engine notes` says what Batiyao noticed about the tools.

Tell the person in a few plain sentences what the tool does, what it can't do, how long it takes, what you tested and what you didn't.
