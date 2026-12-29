# video.recast

Since 1.17. Put the person in the picture in the place of a person in the video (recast): the video's place, camera, other people and sound stay, and only that person changes, taking at least the picture's person's face (and their hair and clothes where the model can) while keeping the replaced person's movements and expressions. The person replaced is the one `who` names, or, without it, the main person (the one most in view); when several match `who`, the one most in view of them. The prompt says what else to keep or change; it never picks the person. At most the video's first 30 seconds are used; a longer video is never refused. The result covers the whole video, or its first 30 seconds: the video's shape (its short side at least 720), its frame rate within 24 to 30 fps, and the video's own sound; a video without sound stays without sound. A tool answers UNSUPPORTED, in a plain sentence that doesn't repeat the person's words, when the video has nobody to replace, when nobody matches `who`, or when the video is longer than its model can do; it never replaces somebody else. It adds no AI mark of its own: Batiyao draws a visible one and encodes the video once more, so the result should be good quality, without heavy compression of its own.

**Family:** video · **Priced per:** request · **Since spec:** 1.17

## What good work is

Put the person in `image` in the place of a person in `video`: keep the video's place, camera, other people and sound, and change only that person, who takes at least the picture's person's face (and their hair and clothes where your model can) and keeps the replaced person's movements and expressions. Replace the person `who` names, or without it the one most in view (of several who match, the one most in view); the prompt says what else to keep or change and never picks the person. Cover the whole video, or its first 30 seconds when it is longer; never refuse a longer one. Return one MP4 in the video's shape (short side at least 720), its frame rate within 24 to 30 fps, and its own sound, or none if it has none; add no audio and no AI mark of your own: Batiyao draws a visible one and encodes the video once more, so return good quality, without heavy compression of your own. Answer `UNSUPPORTED`, in a plain sentence that doesn't repeat the person's words, when the video has nobody to replace, nobody matches `who`, or the video is longer than your model can do; never replace somebody else. Needs an engine with Tool Spec 1.17 (0.27.0 and later).

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.recast", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "image": {
      "additionalProperties": false,
      "description": "The person who takes the place: the result has their face and look.",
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
      "description": "The recording a person is replaced in. At most its first 30 seconds are used; a longer one is never refused.",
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
    },
    "who": {
      "description": "Since 1.17. Which person in the video to replace, in the person's own words and language, like the prompt (\"the man on the left\"). Left out: the main person, the one most in view. Several match: the one most in view of them. Nobody matches: UNSUPPORTED, never somebody else. Optional for tools: a tool lists it only if it can pick one person among several by words (a model that picks by a box or a number turns the words into one itself, or doesn't list it). Batiyao sends a request with who only to tools that list it, never without it to another tool.",
      "maxLength": 200,
      "minLength": 1,
      "type": "string",
      "x-batiyao-optional": true,
      "x-batiyao-other-names": [
        "target_person",
        "target_description",
        "person_to_replace",
        "replace_who"
      ]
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

**Optional inputs:** `who` (marked `"x-batiyao-optional": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.

**Other names for `who`** (Tool Spec 1.15): `target_person`, `target_description`, `person_to_replace`, `replace_who`. Batiyao sends `who` only under its own name: if your tool takes the same thing under one of these, call it `who`.

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"prompt": <seconds>}}` in the tool's `_meta`. `per` may name `prompt` (for each 1,000 characters), `video` (for each second of it). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. If it takes only so long a sound or video (`video`), say the most in seconds, by the input's name: `"batiyao/longest_s": {"video": 30}` (5 or more). Batiyao sends nothing longer, but up to half a second over counts as fitting: take it. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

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
        "mime_type": "image/jpeg",
        "name": "person-market.jpg"
      },
      "prompt": "Keep the walk, the wave and the background as they are",
      "video": {
        "data": "\u003cbase64\u003e",
        "mime_type": "video/mp4",
        "name": "walk.mp4"
      },
      "who": "the man walking toward the camera"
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
