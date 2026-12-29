# music.generate

Make music from a prompt, with or without lyrics.

**Family:** music · **Priced per:** request

## What good work is

Make a `duration_s` second song. It is about that long: it may end a little earlier or later so that the last line is whole. With `lyrics`, `prompt` is the style (genre, instruments, mood, voice), and the lyrics are sung even when `instrumental` is true. Without them and not `instrumental`, `prompt` describes the song and you write family-safe words for it in `language`. Respect `bpm`, `key`, `time_signature` when given. Return one MP3.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "music.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "bpm": {
      "description": "Added in 1.3.",
      "maximum": 300,
      "minimum": 30,
      "type": "integer"
    },
    "duration_s": {
      "maximum": 360,
      "minimum": 5,
      "type": "integer"
    },
    "instrumental": {
      "default": false,
      "type": "boolean"
    },
    "key": {
      "description": "Added in 1.3, e.g. \"C major\".",
      "maxLength": 20,
      "type": "string"
    },
    "language": {
      "description": "Added in 1.3. The sung language (ISO 639-1, e.g. en, hi, ta, or ISO 639-3 for a language without a two-letter code), or omit for automatic.",
      "pattern": "^[a-z]{2,3}$",
      "type": "string"
    },
    "lyrics": {
      "maxLength": 3000,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "prompt": {
      "description": "Without lyrics: a description of the song, and the tool writes the words. With lyrics: the style (genre, instruments, mood, voice).",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    },
    "time_signature": {
      "description": "Added in 1.3.",
      "enum": [
        "2",
        "3",
        "4",
        "6"
      ],
      "type": "string"
    }
  },
  "required": [
    "prompt",
    "duration_s"
  ],
  "type": "object"
}
```

**Text you may take more or less of** (Tool Spec 1.18): `lyrics` (usually 3000, at most 5000), `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"duration_s": <seconds>}}` in the tool's `_meta`. `per` may name `duration_s` (for each second), `lyrics` (for each 1,000 characters), `prompt` (for each 1,000 characters). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say which languages it knows** (optional): `"batiyao/languages": ["hi", "my"]` in the tool's `_meta` is only Hindi and Burmese: the languages of the words it sings; it says nothing about songs without words. Batiyao sends you no request that names another. One that names none can still come: answer `UNSUPPORTED` if you don't know its language. `["*"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

## What to return

1 `audio` content item(s), of type audio/mpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "duration_s": 30,
      "instrumental": true,
      "prompt": "Calm sitar over soft rain"
    },
    "name": "\u003cyour tool\u003e"
  }
}
```

A result:

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "result": {
    "_meta": {
      "batiyao/model": {
        "name": "\u003cyour model\u003e",
        "version": "\u003cversion\u003e"
      }
    },
    "content": [
      {
        "data": "\u003cbase64\u003e",
        "mimeType": "audio/mpeg",
        "type": "audio"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
