# audio.voice

Read text aloud in the voice of a short recording. The person recorded the sample in the Batiyao app or attached it, and confirmed that it is their own voice or that they have that person's permission. Never use a sample for anything else, and keep nothing.

**Family:** audio · **Priced per:** request

## What good work is

Read `text` aloud in `language`, in the voice of `voice_sample`: a recording the person made in the Batiyao app or attached, once they confirmed that it is their voice or that they have that person's permission. It is 2 to 30 seconds long and may be in another language. Take only the voice from it, never its words. `sample_text` is what is said in it, for models that copy a voice better with the words: never read it aloud, and never fail because it is a little wrong. A request can come without it, also to a tool that lists it, since Batiyao sends it only when it knows the words: if your model needs them, work them out from the recording yourself. You aren't told which language `sample_text` is in, and it is often not `language`. A recording nobody speaks in is `INVALID_INPUT`; if your model needs more than 2 seconds, repeat a shorter one. Never use a sample for anything else, and keep nothing. Return one MP3, of any sample rate.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "audio.voice", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "language": {
      "description": "A BCP 47 language tag, such as en, hi or pt-BR.",
      "pattern": "^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$",
      "type": "string"
    },
    "sample_text": {
      "description": "Since 1.21. The words spoken in voice_sample, as spoken, in the language they are spoken in. They help a model copy the voice and are never read aloud. They may be a little wrong, so a tool never fails on them. Optional for tools: a tool lists it in its inputSchema only if it takes it.",
      "maxLength": 1000,
      "minLength": 1,
      "type": "string",
      "x-batiyao-optional": true,
      "x-batiyao-other-names": [
        "reference_text",
        "ref_text",
        "prompt_text",
        "sample_transcript",
        "voice_sample_text"
      ]
    },
    "text": {
      "maxLength": 1200,
      "minLength": 1,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "voice_sample": {
      "additionalProperties": false,
      "description": "The recording to take the voice from: 2 to 30 seconds of one person speaking, best 5 to 20 of clear speech. It may be in another language than language. Only the voice is taken from it, never its words.",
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
    "text",
    "voice_sample",
    "language"
  ],
  "type": "object"
}
```

**Optional inputs:** `sample_text` (marked `"x-batiyao-optional": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.

**Other names for `sample_text`** (Tool Spec 1.15): `reference_text`, `ref_text`, `prompt_text`, `sample_transcript`, `voice_sample_text`. Batiyao sends `sample_text` only under its own name: if your tool takes the same thing under one of these, call it `sample_text`.

**Text you may take more or less of** (Tool Spec 1.18): `text` (usually 1200, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"text": <seconds>}}` in the tool's `_meta`. `per` may name `text` (for each 1,000 characters), `voice_sample` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. If it takes only so long a sound or video (`voice_sample`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"voice_sample": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say which languages it knows** (optional): `"batiyao/languages": ["hi", "my"]` in the tool's `_meta` is only Hindi and Burmese: the languages it speaks. Batiyao sends you no request that names another. One that names none can still come: answer `UNSUPPORTED` if you don't know its language. `["*"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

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
      "language": "en",
      "sample_text": "The morning was quiet, and the street smelled of rain. I made tea.",
      "text": "Happy birthday!",
      "voice_sample": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/mp4",
        "name": "voice.m4a"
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
