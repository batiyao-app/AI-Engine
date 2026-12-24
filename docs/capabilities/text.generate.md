# text.generate

Write text from a prompt: answers, writing, captions.

**Family:** text · **Priced per:** request

## What good work is

Write text from the prompt. Answer in the prompt's language unless `language` says otherwise. Return only the answer: no thinking, no preamble. Respect `max_tokens`.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "text.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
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
    "prompt": {
      "maxLength": 20000,
      "minLength": 1,
      "type": "string"
    }
  },
  "required": [
    "prompt"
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
      "language": "en",
      "prompt": "Write a two-line poem about the monsoon."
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
