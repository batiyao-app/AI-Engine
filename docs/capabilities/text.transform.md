# text.transform

Change the person's text, document or picture by an instruction: translate, summarise, rewrite, describe a picture.

**Family:** text · **Priced per:** request

## What good work is

Change the given `text` as `instruction` says (rewrite, translate, summarise, fix). Keep the meaning and any names. `files` (documents or pictures) are context to read.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "text.transform", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "anyOf": [
    {
      "required": [
        "text"
      ]
    },
    {
      "required": [
        "files"
      ]
    }
  ],
  "properties": {
    "files": {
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
              "application/pdf",
              "text/plain",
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
    "instruction": {
      "maxLength": 4000,
      "minLength": 1,
      "type": "string"
    },
    "language": {
      "description": "A BCP 47 language tag, such as en, hi or pt-BR.",
      "pattern": "^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$",
      "type": "string"
    },
    "max_tokens": {
      "default": 1024,
      "maximum": 8192,
      "minimum": 1,
      "type": "integer"
    },
    "text": {
      "maxLength": 100000,
      "minLength": 1,
      "type": "string"
    }
  },
  "required": [
    "instruction"
  ],
  "type": "object"
}
```

## What to return

One `text` content item with the answer. No files.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it and every other combination your tool claims):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "instruction": "Translate into Hindi.",
      "text": "Good morning, everyone."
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
        "text": "...",
        "type": "text"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
