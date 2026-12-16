# video.generate

Make a short video from a prompt.

**Family:** video · **Priced per:** second

## What good work is

Make a `duration_s` second video (5, 10 or 15) at `aspect_ratio` from the prompt. Return one MP4 (H.264, with sound if your model makes it).

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema` exactly (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "aspect_ratio": {
      "enum": [
        "1:1",
        "4:5",
        "9:16",
        "16:9"
      ],
      "type": "string"
    },
    "duration_s": {
      "enum": [
        5,
        10,
        15
      ],
      "type": "integer"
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
    }
  },
  "required": [
    "prompt",
    "duration_s",
    "aspect_ratio"
  ],
  "type": "object"
}
```

## What to return

1 `resource` content item(s), of type video/mp4. Batiyao checks the file's actual bytes against its type.

## Example

The call:

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "aspect_ratio": "9:16",
      "duration_s": 5,
      "prompt": "Waves at sunset"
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
        "resource": {
          "blob": "\u003cbase64\u003e",
          "mimeType": "video/mp4",
          "uri": "batiyao:result/1"
        },
        "type": "resource"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
