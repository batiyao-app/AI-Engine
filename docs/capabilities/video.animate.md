# video.animate

Animate the person's picture into a short video that opens on the picture itself (or closes on it, with frame last), or, with end_image, opens on the picture and closes on the second one. The pictures are literal frames, not references for who appears: a model that only uses pictures as references (reference-to-video) belongs in video.generate with reference_images.

**Family:** video · **Priced per:** request

## What good work is

Animate the person's picture into a `duration_s` second MP4. The picture is a literal frame: the video opens on that picture itself (or closes on it, with `frame` last), not on a new shot of who is in it. With `end_image`, the video opens on `image` and closes on `end_image` (`frame` is then `first` or left out); an `end_image` of another shape is fitted inside the frame, keeping its shape (letterbox or pad, never stretch), and the frame is judged after fitting. Keep the person's look. A model that only uses pictures as references for who appears (reference-to-video) doesn't belong here: offer it as `video.generate`, listing `reference_images`.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.animate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "if": {
    "required": [
      "end_image"
    ]
  },
  "properties": {
    "duration_s": {
      "enum": [
        5,
        10,
        15
      ],
      "type": "integer",
      "x-batiyao-narrowable": true
    },
    "end_image": {
      "additionalProperties": false,
      "description": "Since 1.4. The video's literal last frame: it opens on image and closes on this picture itself. A picture of another shape is fitted inside the frame, keeping its shape (letterbox or pad, never stretch); the frame is judged after fitting. With end_image, frame is first or left out. Optional for tools: a tool lists it in its inputSchema only if it takes it.",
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
      "type": "object",
      "x-batiyao-optional": true,
      "x-batiyao-other-names": [
        "last_image",
        "last_frame",
        "last_frame_image",
        "end_frame",
        "final_image",
        "final_frame",
        "tail_image",
        "image_tail"
      ]
    },
    "frame": {
      "default": "first",
      "description": "Which frame image is: first (the video opens on it) or last (it closes on it). With end_image, only first. A request that leaves it out means first. Since 1.16 a tool that can't close a video on the picture narrows it to [\"first\"]; a narrowed frame always keeps first.",
      "enum": [
        "first",
        "last"
      ],
      "type": "string",
      "x-batiyao-narrowable": true
    },
    "image": {
      "additionalProperties": false,
      "description": "The video's literal first frame (its last, with frame last): the video opens (or closes) on this picture itself, not on a new shot of who or what is in it.",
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
    }
  },
  "required": [
    "image",
    "prompt",
    "duration_s"
  ],
  "then": {
    "properties": {
      "frame": {
        "const": "first"
      }
    }
  },
  "type": "object"
}
```

**Optional inputs:** `end_image` (marked `"x-batiyao-optional": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.

**Other names for `end_image`** (Tool Spec 1.15): `last_image`, `last_frame`, `last_frame_image`, `end_frame`, `final_image`, `final_frame`, `tail_image`, `image_tail`. Batiyao sends `end_image` only under its own name: if your tool takes the same thing under one of these, call it `end_image`.

**Values you may narrow** (Tool Spec 1.8; `frame` 1.16): `duration_s` (5, 10, 15), `frame` (first, last). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`. `frame` is different: a request that leaves it out means `first`, so a narrowed `frame` always keeps `first` (and its `default` stays `"first"` or goes). A model that can't close a video on the picture lists `"enum": ["first"]`; one that can only close a video on the picture can't be offered as video.animate.

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 2000, at most 5000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"duration_s": <seconds>}}` in the tool's `_meta`. `per` may name `duration_s` (for each second), `prompt` (for each 1,000 characters). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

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
      "duration_s": 10,
      "end_image": {
        "data": "\u003cbase64\u003e",
        "mime_type": "image/png",
        "name": "kite-landed.png"
      },
      "image": {
        "data": "\u003cbase64\u003e",
        "mime_type": "image/png",
        "name": "kite.png"
      },
      "prompt": "The kite drifts left and lands in the grass"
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
