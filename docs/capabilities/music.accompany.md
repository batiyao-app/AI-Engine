# music.accompany

Since 1.3. Build a band around a single part of the person's (an a-cappella vocal, a guitar).

**Family:** music · **Priced per:** request · **Since spec:** 1.3

## What good work is

Build a band of `instruments` around the person's single part (an a-cappella vocal, a guitar) in the style `prompt` says. Return the song as one MP3.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "music.accompany", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "instruments": {
      "items": {
        "description": "Added in 1.3. One part (stem) of a song.",
        "enum": [
          "vocals",
          "backing_vocals",
          "drums",
          "bass",
          "guitar",
          "keyboard",
          "strings",
          "synth",
          "percussion",
          "brass",
          "woodwinds",
          "fx"
        ],
        "type": "string"
      },
      "maxItems": 8,
      "minItems": 1,
      "type": "array",
      "uniqueItems": true
    },
    "lyrics": {
      "maxLength": 3000,
      "type": "string"
    },
    "prompt": {
      "description": "The style of the band.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    },
    "track": {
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
    }
  },
  "required": [
    "track",
    "instruments",
    "prompt"
  ],
  "type": "object"
}
```

## What to return

1 `audio` content item(s), of type audio/mpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it and every other combination your tool claims):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "instruments": [
        "guitar",
        "drums",
        "bass"
      ],
      "prompt": "gentle folk",
      "track": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/wav"
      }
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
