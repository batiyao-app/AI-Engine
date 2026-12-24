# image.generate

Make pictures from a prompt.

**Family:** image · **Priced per:** request

## What good work is

Draw `count` pictures (1 to 4) at `aspect_ratio`. Return them as PNG or JPEG, about a megapixel or more. `seed` must make the same picture again. `negative_prompt` and `style` are hints you may follow.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "image.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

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
      "type": "string",
      "x-batiyao-narrowable": true
    },
    "count": {
      "default": 1,
      "maximum": 4,
      "minimum": 1,
      "type": "integer"
    },
    "negative_prompt": {
      "maxLength": 1000,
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
    "style": {
      "maxLength": 60,
      "type": "string"
    }
  },
  "required": [
    "prompt",
    "aspect_ratio"
  ],
  "type": "object"
}
```

**Values you may narrow** (Tool Spec 1.8): `aspect_ratio` (1:1, 4:5, 9:16, 16:9). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.

## What to return

As many as `count` asks (1 to 4) `image` content item(s), of type image/png or image/jpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it and every other combination your tool claims):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "aspect_ratio": "1:1",
      "count": 2,
      "prompt": "A small red kite over green hills",
      "seed": 42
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
