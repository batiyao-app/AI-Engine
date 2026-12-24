# audio.speech

Read text aloud in a voice from Batiyao's voice list.

**Family:** audio · **Priced per:** request

## What good work is

Read `text` aloud in `language` with the `voice` from Batiyao's voice list: `female-1`...`female-5`, `male-1`...`male-5` ([voices.json](https://github.com/batiyao-app/AI-Engine/blob/main/spec/v1/voices.json)). Map each id to a voice of yours; answer `UNSUPPORTED` for a voice or language you don't have. `speed` 0.5 to 2. Return one MP3.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "audio.speech", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "language": {
      "description": "A BCP 47 language tag, such as en, hi or pt-BR.",
      "pattern": "^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$",
      "type": "string"
    },
    "speed": {
      "default": 1,
      "maximum": 2,
      "minimum": 0.5,
      "type": "number"
    },
    "text": {
      "maxLength": 1200,
      "minLength": 1,
      "type": "string"
    },
    "voice": {
      "description": "An id from Batiyao's voice list.",
      "pattern": "^[a-z0-9-]{2,40}$",
      "type": "string"
    }
  },
  "required": [
    "text",
    "voice",
    "language"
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
      "language": "en",
      "text": "Hello from Batiyao.",
      "voice": "female-1"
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
