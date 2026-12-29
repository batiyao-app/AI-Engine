# music.restyle

Give the person's own track, or one from Batiyao's music library, a new style or new vocals.

**Family:** music · **Priced per:** request

## What good work is

Re-perform the person's `track` in the style `prompt` describes (a cover). `strength` near 0.3 is a big change, 0.8 subtle. Keep its words unless `lyrics` replaces them. Return one MP3.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "music.restyle", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "keep_vocals": {
      "default": true,
      "type": "boolean"
    },
    "lyrics": {
      "description": "Added in 1.3. New words; without them the original's are kept.",
      "maxLength": 3000,
      "type": "string",
      "x-batiyao-longest": 5000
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
      "default": 0.5,
      "description": "Added in 1.3. How far from the original: 0.3 a big genre change, 0.8 subtle.",
      "maximum": 1,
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
    "prompt"
  ],
  "type": "object"
}
```

**Text you may take more or less of** (Tool Spec 1.18): `lyrics` (usually 3000, at most 5000), `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"lyrics": <seconds>}}` in the tool's `_meta`. `per` may name `lyrics` (for each 1,000 characters), `prompt` (for each 1,000 characters), `track` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. If it takes only so long a sound or video (`track`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"track": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say which languages it knows** (optional): `"batiyao/languages": ["hi", "my"]` in the tool's `_meta` is only Hindi and Burmese: the languages of the words it sings; it says nothing about songs without words. People see them beside your tool. Requests of this kind don't name a language, so any can still come: answer `UNSUPPORTED` if you don't know its language. `["*"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

## What to return

1 `audio` content item(s), of type audio/mpeg. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "keep_vocals": false,
      "prompt": "As a jazz trio",
      "track": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/mpeg",
        "name": "song.mp3"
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
