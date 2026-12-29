# audio.separate

Split the person's own track into vocals, drums, bass and other.

**Family:** audio · **Priced per:** request

## What good work is

Split `audio` into the asked `stems` (vocals, drums, bass, other). Return one MP3 per stem, each audio item marked `"_meta": {"batiyao/stem": "vocals"}`.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "audio.separate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "audio": {
      "additionalProperties": false,
      "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
      "properties": {
        "data": {
          "contentEncoding": "base64",
          "type": "string"
        },
        "mime_type": {
          "enum": [
            "audio/mpeg",
            "audio/mp4",
            "audio/wav"
          ],
          "type": "string"
        },
        "name": {
          "maxLength": 120,
          "type": "string"
        }
      },
      "required": [
        "data",
        "mime_type"
      ],
      "type": "object"
    },
    "stems": {
      "items": {
        "enum": [
          "vocals",
          "drums",
          "bass",
          "other"
        ],
        "type": "string"
      },
      "maxItems": 4,
      "minItems": 1,
      "type": "array",
      "uniqueItems": true
    }
  },
  "required": [
    "audio",
    "stems"
  ],
  "type": "object"
}
```

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"audio": <seconds>}}` in the tool's `_meta`. `per` may name `audio` (for each second of it), `stems` (for each item). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. If it takes only so long a sound or video (`audio`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"audio": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Languages:** leave `batiyao/languages` out. It is about words that are spoken, heard, answered or sung, not about the language of a prompt or of words in a picture.

## What to return

One `audio` content item per stem asked for (audio/mpeg), each with `"_meta": {"batiyao/stem": "<stem>"}`.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "audio": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/mpeg",
        "name": "song.mp3"
      },
      "stems": [
        "vocals",
        "drums"
      ]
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
        "_meta": {
          "batiyao/stem": "vocals"
        },
        "data": "\u003cbase64\u003e",
        "mimeType": "audio/mpeg",
        "type": "audio"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
