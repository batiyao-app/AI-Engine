# video.animate

Animate the person's picture into a short video: the picture as its first or last frame, or, with end_image, a video that starts on the picture and ends on the second one.

**Family:** video · **Priced per:** second

## What good work is

Animate the person's picture into a `duration_s` second MP4, the picture as its `frame` (first or last). With `end_image`, the video starts on `image` and ends on `end_image` (`frame` is then `first` or left out). Keep the person's look.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "video.animate", "batiyao/model": "<your model>"}` and give it this `inputSchema` exactly (files arrive inline as `{data, mime_type, name}`):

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
      "type": "integer"
    },
    "end_image": {
      "additionalProperties": false,
      "description": "Since 1.4. The picture the video ends on; it starts on image. With end_image, frame is first or left out. Optional for tools: a tool lists it in its inputSchema only if it takes it.",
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
      "x-batiyao-optional": true
    },
    "frame": {
      "default": "first",
      "description": "Which frame image is. With end_image, only first.",
      "enum": [
        "first",
        "last"
      ],
      "type": "string"
    },
    "image": {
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
    "prompt": {
      "description": "What the person asked for, in their own words.",
      "maxLength": 2000,
      "minLength": 1,
      "type": "string"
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

## What to return

1 `resource` content item(s), of type video/mp4. Batiyao checks the file's actual bytes against its type.

## Example

The call:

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
