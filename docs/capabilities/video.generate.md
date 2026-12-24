# video.generate

Make a short video from a prompt, or from a prompt and reference pictures of who or what should appear; the video doesn't open or close on a reference used unchanged.

**Family:** video · **Priced per:** request

## What good work is

Make a `duration_s` second video (5, 10 or 15) at `aspect_ratio` from the prompt. With `reference_images`, the pictures show who or what should appear ("picture 1", "picture 2"... in the prompt): they guide who or what appears, and a likeness inside the scene is the point, but don't open or close on a reference used unchanged. Return one MP4 (see the video requirements in MCP-INTERFACE.md, section 4).

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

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
      "enum": [
        5,
        10,
        15
      ],
      "type": "integer",
      "x-batiyao-narrowable": true
    },
    "prompt": {
      "description": "What the person asked for, in their own words.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
    },
    "reference_images": {
      "description": "Since 1.5. The pictures guide who or what appears: a likeness inside the scene is the point, but the video doesn't open or close on a reference used unchanged. Optional for tools: a tool lists it only if it takes it, and may give it a lower maxItems (at least 1).",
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
      "type": "array",
      "x-batiyao-optional": true,
      "x-batiyao-other-names": [
        "references",
        "reference",
        "reference_image",
        "ref_images",
        "subject_images",
        "subject_reference",
        "character_images",
        "input_images",
        "images"
      ]
    },
    "seed": {
      "maximum": 4294967295,
      "minimum": 0,
      "type": "integer"
    }
  },
  "required": [
    "prompt",
    "duration_s",
    "aspect_ratio"
  ],
  "type": "object"
}
```

**Optional inputs:** `reference_images` (marked `"x-batiyao-optional": true`). Leave one out of your `inputSchema` if your model can't do it; Batiyao sends it only to tools that list it, and the example below shows them all.

**Other names for `reference_images`** (Tool Spec 1.15): `references`, `reference`, `reference_image`, `ref_images`, `subject_images`, `subject_reference`, `character_images`, `input_images`, `images`. Batiyao sends `reference_images` only under its own name: if your tool takes the same thing under one of these, call it `reference_images`.

**Lists you may cap:** `reference_images` (1 to 4). If your model takes fewer, give the list a lower `maxItems` in your `inputSchema` (at least the minimum); Batiyao sends you no more than that.

**Values you may narrow** (Tool Spec 1.8): `aspect_ratio` (1:1, 4:5, 9:16, 16:9), `duration_s` (5, 10, 15). If your model can't do some of them, list only the ones it can in that input's `enum`; Batiyao sends you only requests with one of those, and `selftest` tries each one you list. Change only the `enum`.

## What to return

1 `resource` content item(s), of type video/mp4. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it and every other combination your tool claims):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "aspect_ratio": "9:16",
      "duration_s": 5,
      "prompt": "The girl from picture 1 flies the red kite from picture 2 on a windy beach at sunset",
      "reference_images": [
        {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/png",
          "name": "girl.png"
        },
        {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/png",
          "name": "red-kite.png"
        }
      ]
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
