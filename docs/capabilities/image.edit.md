# image.edit

Change the person's picture by a prompt: restyle, change, extend, upscale or remove the background.

**Family:** image · **Priced per:** request

## What good work is

Change the person's picture(s) as `prompt` says. `images[0]` is the one to change; the others are references ("picture 2"...). `operation`: `change` (default), `restyle`, `extend`, `upscale`, `remove_background` (return a PNG with transparency). Keep the framing unless asked. Edits of real people pass Batiyao's moderation before anyone sees them. Answer `UNSUPPORTED` for an operation or `mask` you don't do.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "image.edit", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "images": {
      "items": {
        "additionalProperties": false,
        "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
        "properties": {
          "data": {
            "contentEncoding": "base64",
            "type": "string"
          },
          "mime_type": {
            "enum": [
              "image/png",
              "image/jpeg",
              "image/webp"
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
      "maxItems": 4,
      "minItems": 1,
      "type": "array"
    },
    "mask": {
      "additionalProperties": false,
      "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
      "properties": {
        "data": {
          "contentEncoding": "base64",
          "type": "string"
        },
        "mime_type": {
          "enum": [
            "image/png",
            "image/jpeg",
            "image/webp"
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
    "operation": {
      "default": "change",
      "description": "change: any edit asked for, a new background included. remove_background: only cut the subject out, nothing behind it. restyle: new look. extend: add around it. upscale: larger.",
      "enum": [
        "change",
        "restyle",
        "extend",
        "upscale",
        "remove_background"
      ],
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
    "strength": {
      "default": 0.6,
      "maximum": 1,
      "minimum": 0,
      "type": "number"
    }
  },
  "required": [
    "images",
    "prompt"
  ],
  "type": "object"
}
```

## What to return

1 `image` content item(s), of type image/png or image/jpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it and every other combination your tool claims):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "images": [
        {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/jpeg",
          "name": "me.jpg"
        }
      ],
      "operation": "restyle",
      "prompt": "Make it a watercolour"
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
        "mimeType": "image/png",
        "type": "image"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
