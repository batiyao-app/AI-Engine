# video.motion

Since 1.2. The person in the picture performs the movements of the video (motion copy).

**Family:** video · **Priced per:** request · **Since spec:** 1.2

## What good work is

Make the person in `image` perform the movements of `video` (motion copy). The result is as long as `video`, at most `duration_s`, or 15 s when it's left out: of a longer video, use its first `duration_s` seconds (15 when left out), never refuse it. Return one MP4.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.motion", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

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
    "duration_s": {
      "exclusiveMinimum": 0,
      "maximum": 15,
      "type": "number"
    },
    "image": {
      "additionalProperties": false,
      "description": "The person who performs.",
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
    "video": {
      "additionalProperties": false,
      "description": "The video whose movements are copied. The result is as long as it, at most duration_s, or 15 s when duration_s is left out: of a longer video, its first duration_s seconds (15 when left out) are used, and it is never refused.",
      "properties": {
        "data": {
          "contentEncoding": "base64",
          "type": "string"
        },
        "mime_type": {
          "enum": [
            "video/mp4"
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
    "image",
    "video",
    "prompt"
  ],
  "type": "object"
}
```

**Values you may narrow** (Tool Spec 1.8): `aspect_ratio` (1:1, 4:5, 9:16, 16:9). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"duration_s": <seconds>}}` in the tool's `_meta`. `per` may name `duration_s` (for each second), `prompt` (for each 1,000 characters), `video` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. Name `duration_s` for the seconds each second of finished video takes: left out, it counts as long as the video, at most 15. If it takes only so long a sound or video (`video`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"video": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Languages:** leave `batiyao/languages` out. It is about words that are spoken, heard, answered or sung, not about the language of a prompt or of words in a picture.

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
      "image": {
        "data": "\u003cbase64\u003e",
        "mime_type": "image/png"
      },
      "prompt": "She dances in a sunny park",
      "video": {
        "data": "\u003cbase64\u003e",
        "mime_type": "video/mp4"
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
