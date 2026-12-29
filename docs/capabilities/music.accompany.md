# music.accompany

Since 1.3. Build a band around a single part of the person's (an a-cappella vocal, a guitar).

**Family:** music · **Priced per:** request · **Since spec:** 1.3

## What good work is

Build a band of `instruments` around the person's single part (an a-cappella vocal, a guitar) in the style `prompt` says. Return the whole song as one MP3: the band with the person's part in it, never the band alone.

**A second sound for the band** (Tool Spec 1.22): `reference`, with what it is for in `reference_use`.
- **`melody`**, often a hum: the band plays its tune behind the person's own part, on the instruments. That part stays in front: leave out or change notes that clash with it. People hum in any key and at any speed, and not quite in tune: play the tune they mean. If none of `instruments` can play a tune, add one that can.
- **`style`**, a piece of music: the band sounds like it, and plays neither its tune nor its words.
- **`track` leads.** The person's own part decides the key, the speed and the length of the song, and the reference is fitted to it: a tune shorter than the song may be repeated or come once, and of a longer one play what fits at a natural speed. The result is still the whole song with their part in it.
- **`prompt` and `instruments` still count**, with both uses. Where the words and the reference disagree, follow the words.
- **The recording itself isn't heard in the result,** and a voice in it is never copied. A copied voice is `audio.voice`, where the person confirms that they may use it.
- **A reference has at least 3 seconds.** A tool that needs more repeats it. `add` and `selftest` send 4.6 and 4.7 seconds and don't accept a tool that refuses them; a shorter one it may answer with `INVALID_INPUT` and a sentence that says how much it needs. One in which you hear no tune (`melody`) or no music (`style`) is `INVALID_INPUT` too, with a sentence the person can act on: never make a band that ignores it. The most you take goes in `batiyao/longest_s`.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "music.accompany", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "dependentRequired": {
    "reference": [
      "reference_use"
    ],
    "reference_use": [
      "reference"
    ]
  },
  "properties": {
    "instruments": {
      "items": {
        "description": "Added in 1.3. One part (stem) of a song.",
        "enum": [
          "vocals",
          "backing_vocals",
          "drums",
          "bass",
          "guitar",
          "keyboard",
          "strings",
          "synth",
          "percussion",
          "brass",
          "woodwinds",
          "fx"
        ],
        "type": "string"
      },
      "maxItems": 8,
      "minItems": 1,
      "type": "array",
      "uniqueItems": true
    },
    "lyrics": {
      "maxLength": 3000,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "prompt": {
      "description": "The style of the band.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "reference": {
      "additionalProperties": false,
      "description": "Since 1.22. A second sound for the band to use, at least 3 seconds: a hum whose tune it plays, or a piece of music whose style it takes (reference_use). It is fitted to the key, the speed and the length of track. A voice heard in it is never copied. Optional for tools: a tool lists it in its inputSchema, always together with reference_use, only if it takes it.",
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
      "type": "object",
      "x-batiyao-optional": true,
      "x-batiyao-other-names": [
        "second_audio",
        "second_track",
        "reference_audio",
        "reference_track",
        "ref_audio",
        "melody_audio",
        "style_audio",
        "hum"
      ]
    },
    "reference_use": {
      "description": "Since 1.22. What reference is for. melody: the band plays its tune, behind the person's own part. style: the band sounds like it, without its tune and without its words. Always sent with reference, never without it. A tool that can do only one of the two lists only that one.",
      "enum": [
        "melody",
        "style"
      ],
      "type": "string",
      "x-batiyao-narrowable": true,
      "x-batiyao-optional": true
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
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
    "instruments",
    "prompt"
  ],
  "type": "object"
}
```

**Optional inputs:** `reference`, `reference_use` (marked `"x-batiyao-optional": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.

**They come together:** Batiyao sends `reference` only with `reference_use`, and never one alone. List both or neither: a tool that lists only one gets neither. A call with only one is `INVALID_INPUT`. (That is what `dependentRequired` says; your own `inputSchema` may leave that part out.)

**Other names for `reference`** (Tool Spec 1.15): `second_audio`, `second_track`, `reference_audio`, `reference_track`, `ref_audio`, `melody_audio`, `style_audio`, `hum`. Batiyao sends `reference` only under its own name: if your tool takes the same thing under one of these, call it `reference`.

**Values you may narrow** (Tool Spec 1.22): `reference_use` (melody, style). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.

**Text you may take more or less of** (Tool Spec 1.18): `lyrics` (usually 3000, at most 5000), `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"instruments": <seconds>}}` in the tool's `_meta`. `per` may name `instruments` (for each item), `lyrics` (for each 1,000 characters), `prompt` (for each 1,000 characters), `reference` (for each second of it), `track` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. If it takes only so long a sound or video (`reference`, `track`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"reference": 30, "track": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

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
      "instruments": [
        "guitar",
        "drums",
        "bass"
      ],
      "prompt": "gentle folk",
      "reference": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/mp4",
        "name": "hum.m4a"
      },
      "reference_use": "melody",
      "track": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/wav"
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
