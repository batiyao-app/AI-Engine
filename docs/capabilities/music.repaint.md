# music.repaint

Since 1.3. Remake one stretch of the person's track (3 to 90 seconds); the rest stays identical.

**Family:** music · **Priced per:** request · **Since spec:** 1.3

## What good work is

Remake only the stretch from `start_s` to `end_s` (3 to 90 seconds) of the person's `track`; everything else stays identical. Return the whole song as one MP3.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "music.repaint", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "end_s": {
      "exclusiveMinimum": 0,
      "type": "number"
    },
    "lyrics": {
      "maxLength": 3000,
      "type": "string"
    },
    "prompt": {
      "description": "What the person asked for, in their own words.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    },
    "start_s": {
      "minimum": 0,
      "type": "number"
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
    "start_s",
    "end_s"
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
      "end_s": 3,
      "prompt": "a softer bridge",
      "start_s": 0,
      "track": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/mpeg"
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
