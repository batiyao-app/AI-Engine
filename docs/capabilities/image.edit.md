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
      "type": "string",
      "x-batiyao-longest": 5000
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

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"images": <seconds>}}` in the tool's `_meta`. `per` may name `images` (for each item), `prompt` (for each 1,000 characters). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Languages:** leave `batiyao/languages` out. It is about words that are spoken, heard, answered or sung, not about the language of a prompt or of words in a picture.

## What to return

1 `image` content item(s), of type image/png or image/jpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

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
