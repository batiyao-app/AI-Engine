# video.speak

Since 1.2. A person in the picture speaks or sings the recording, lip-synced; the recording is the soundtrack. One or two speakers.

**Family:** video · **Priced per:** request · **Since spec:** 1.2

## What good work is

Make the person in `image` speak or sing `audio`, lip-synced; the audio is the soundtrack. With `second_audio`, two people side by side (`layout`), speaking in `sequence` or `together`. Return one MP4. Answer `UNSUPPORTED` for two speakers if your model takes one, and `INVALID_INPUT` if the audio is longer than your model allows.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.speak", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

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
    "audio": {
      "additionalProperties": false,
      "description": "The speech or singing that drives the lips and becomes the soundtrack (speaker 1).",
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
    },
    "duration_s": {
      "description": "At most the audio's length; default the whole audio. An engine says its own limit (30 s or 60 s) by refusing longer.",
      "exclusiveMinimum": 0,
      "maximum": 60,
      "type": "number"
    },
    "image": {
      "additionalProperties": false,
      "description": "The person who speaks or sings (both people, side by side, for two speakers). Framed at the output's shape, face inside the frame.",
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
    "layout": {
      "default": "left_right",
      "description": "With two speakers: which side speaker 1 is on.",
      "enum": [
        "left_right",
        "right_left"
      ],
      "type": "string"
    },
    "prompt": {
      "description": "The person, their manner and the scene; the words come from the audio.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string",
      "x-batiyao-longest": 5000
    },
    "second_audio": {
      "additionalProperties": false,
      "description": "A second speaker's track, for two people in one picture.",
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
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    },
    "speakers": {
      "default": "sequence",
      "description": "With two tracks: one after the other, or both on one timeline (a conversation).",
      "enum": [
        "sequence",
        "together"
      ],
      "type": "string"
    }
  },
  "required": [
    "image",
    "audio",
    "prompt"
  ],
  "type": "object"
}
```

**Values you may narrow** (Tool Spec 1.8): `aspect_ratio` (1:1, 4:5, 9:16, 16:9). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"duration_s": <seconds>}}` in the tool's `_meta`. `per` may name `audio` (for each second of it), `duration_s` (for each second), `prompt` (for each 1,000 characters), `second_audio` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. Name `duration_s` for the seconds each second of finished video takes: left out, it counts as long as what is said (two speakers in turn: both added up; together: the longer one). If it takes only so long a sound or video (`audio`, `second_audio`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"audio": 30, "second_audio": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say which languages it knows** (optional): `"batiyao/languages": ["hi", "my"]` in the tool's `_meta` is only Hindi and Burmese: the languages of the voices it moves lips to. People see them beside your tool. Requests of this kind don't name a language, so any can still come: answer `UNSUPPORTED` if you don't know its language. `["*"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

## What to return

1 `resource` content item(s), of type video/mp4. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "audio": {
        "data": "\u003cbase64\u003e",
        "mime_type": "audio/wav"
      },
      "duration_s": 7,
      "image": {
        "data": "\u003cbase64\u003e",
        "mime_type": "image/png"
      },
      "prompt": "A woman speaks warmly to the camera"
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
