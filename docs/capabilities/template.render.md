# template.render

Render a batiyao-layout/1 template exactly as Batiyao's apps draw it (README, Drawing a layout): the layout, the files and fonts it names, the person's values and any step results in; one finished video, or its picture version, out. Batiyao sends it when a person asks Batiyao to make a template for them ("Make it for me") rather than their phone, for its own templates and suppliers' alike. Batiyao charges a fixed render fee for it, whatever the tool's own price.

**Family:** template · **Priced per:** request · **Since spec:** 1.13

## What good work is

Draw `layout` exactly as Batiyao's apps do ([Drawing a layout](https://github.com/batiyao-app/AI-Engine/blob/main/spec/README.md#drawing-a-layout)), with the `files` and `fonts` it names, the person's `slots` and any `steps` results. `output` `video`: one MP4 of the canvas's size, `fps` and `duration_ms`, with the music (see the video requirements in MCP-INTERFACE.md, section 4). `output` `picture`: one JPEG or PNG of the canvas's size, the picture version. A slot left out is missing: draw its layer as `when_missing` says. Shape words with the font (HarfBuzz, as libass does), so Devanagari and Myanmar come out right. Batiyao charges the person a fixed render fee for this kind, whatever your tool's price, and pays it to the machine that renders. Answer `INVALID_INPUT` for a file or font you can't read. A reference renderer is in examples/render-mcp.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "template.render", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "files": {
      "additionalProperties": {
        "additionalProperties": false,
        "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
        "properties": {
          "data": {
            "contentEncoding": "base64",
            "type": "string"
          },
          "mime_type": {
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
      "description": "Every file the layout names (background, music, pictures, replacements), by its name in the layout.",
      "maxProperties": 64,
      "propertyNames": {
        "pattern": "^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$"
      },
      "type": "object"
    },
    "fonts": {
      "additionalProperties": {
        "allOf": [
          {
            "additionalProperties": false,
            "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
            "properties": {
              "data": {
                "contentEncoding": "base64",
                "type": "string"
              },
              "mime_type": {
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
          {
            "properties": {
              "mime_type": {
                "enum": [
                  "font/ttf",
                  "font/otf"
                ],
                "type": "string"
              }
            }
          }
        ]
      },
      "description": "Every font the layout names, by its id: Batiyao's shared fonts.",
      "maxProperties": 16,
      "propertyNames": {
        "pattern": "^[a-z0-9][a-z0-9_-]{1,63}$"
      },
      "type": "object"
    },
    "layout": {
      "description": "The layout (batiyao-layout/1, layout.json), as JSON. Batiyao sends only layouts that pass its checks for their card.",
      "type": "object"
    },
    "output": {
      "description": "video: the whole canvas as an MP4 (its size, fps and duration_ms, with the music). picture: the frame at still_at_ms (a video canvas) or the picture canvas, as a JPEG or PNG at the canvas size.",
      "enum": [
        "video",
        "picture"
      ],
      "type": "string"
    },
    "slots": {
      "additionalProperties": {
        "anyOf": [
          {
            "maxLength": 300,
            "minLength": 1,
            "type": "string"
          },
          {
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
          {
            "additionalProperties": false,
            "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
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
        ]
      },
      "description": "The person's values the layout draws, by slot key: a photo or picture as a picture file, a video as a video file, words as text. A slot left out is missing (the person left it empty or hid it): draw the layer as its when_missing says.",
      "maxProperties": 16,
      "propertyNames": {
        "pattern": "^[a-z][a-z0-9_]{0,31}$"
      },
      "type": "object"
    },
    "steps": {
      "additionalProperties": {
        "anyOf": [
          {
            "maxLength": 2000,
            "minLength": 1,
            "type": "string"
          },
          {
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
          {
            "additionalProperties": false,
            "description": "A file the person gave, inline. Already prepared on their device (location removed, re-encoded). At most 100 MB.",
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
        ]
      },
      "description": "What the template's steps made, by step id, for a layout whose layers draw a step: a picture, a video or text. Batiyao runs the steps first. Absent when the layout draws no step.",
      "maxProperties": 8,
      "propertyNames": {
        "pattern": "^[a-z][a-z0-9_]{0,31}$"
      },
      "type": "object"
    }
  },
  "required": [
    "layout",
    "files",
    "fonts",
    "slots",
    "output"
  ],
  "type": "object"
}
```

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>}` in the tool's `_meta`. People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes.

**Languages:** leave `batiyao/languages` out. It is about words that are spoken, heard, answered or sung, not about the language of a prompt or of words in a picture.

## What to return

1 `resource` content item(s), of type video/mp4 or image/jpeg or image/png. Batiyao checks the file's actual bytes against its type.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "files": {
        "diya-dhun.m4a": {
          "data": "\u003cbase64\u003e",
          "mime_type": "audio/mp4",
          "name": "diya-dhun.m4a"
        },
        "lamps.mp4": {
          "data": "\u003cbase64\u003e",
          "mime_type": "video/mp4",
          "name": "lamps.mp4"
        },
        "sparkles.png": {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/png",
          "name": "sparkles.png"
        }
      },
      "fonts": {
        "noto-sans-devanagari-bold": {
          "data": "\u003cbase64\u003e",
          "mime_type": "font/ttf",
          "name": "NotoSansDevanagari-Bold.ttf"
        },
        "noto-sans-devanagari-regular": {
          "data": "\u003cbase64\u003e",
          "mime_type": "font/ttf",
          "name": "NotoSansDevanagari-Regular.ttf"
        }
      },
      "layout": {
        "background": {
          "file": "lamps.mp4",
          "fit": "cover",
          "type": "video"
        },
        "canvas": {
          "duration_ms": 8000,
          "fps": 30,
          "height": 1280,
          "still_at_ms": 5000,
          "width": 720
        },
        "format": "batiyao-layout/1",
        "layers": [
          {
            "border": {
              "color": "#FFD54F",
              "width_px": 6
            },
            "box": {
              "h": 0.42,
              "w": 0.6,
              "x": 0.2,
              "y": 0.18
            },
            "cutout": "preferred",
            "fallback_frame": "circle",
            "in": "pop",
            "source": {
              "slot": "photo"
            },
            "start_ms": 500,
            "type": "photo",
            "when_missing": "hide"
          },
          {
            "align": "center",
            "box": {
              "h": 0.1,
              "w": 0.84,
              "x": 0.08,
              "y": 0.64
            },
            "color": "#FFF8E1",
            "fit": "shrink",
            "font": "noto-sans-devanagari-bold",
            "in": "fade",
            "max_lines": 2,
            "max_px": 64,
            "min_px": 32,
            "pad_bottom": 8,
            "pad_top": 12,
            "replacement": {
              "text": "शुभ दीपावली"
            },
            "scripts": [
              "Deva",
              "Latn"
            ],
            "shadow": {
              "blur_px": 8,
              "color": "#00000099",
              "dx": 0,
              "dy": 2
            },
            "start_ms": 1500,
            "text": "{greeting}",
            "type": "text",
            "when_missing": "replace"
          },
          {
            "align": "center",
            "box": {
              "h": 0.08,
              "w": 0.8,
              "x": 0.1,
              "y": 0.75
            },
            "color": "#FFF8E1",
            "fit": "shrink",
            "font": "noto-sans-devanagari-regular",
            "in": "typewriter",
            "max_lines": 1,
            "max_px": 52,
            "min_px": 28,
            "pad_bottom": 8,
            "pad_top": 12,
            "scripts": [
              "Deva",
              "Latn"
            ],
            "shadow": {
              "blur_px": 8,
              "color": "#00000099",
              "dx": 0,
              "dy": 2
            },
            "start_ms": 2500,
            "text": "{name}",
            "type": "text",
            "when_missing": "hide"
          },
          {
            "box": {
              "h": 1,
              "w": 1,
              "x": 0,
              "y": 0
            },
            "in": "fade",
            "out": "fade",
            "source": {
              "file": "sparkles.png"
            },
            "start_ms": 6000,
            "type": "picture"
          }
        ],
        "music": {
          "end_ms": 20000,
          "fade_in_ms": 500,
          "fade_out_ms": 1000,
          "file": "diya-dhun.m4a",
          "gain": 0.8,
          "start_ms": 12000
        },
        "text_plain": {
          "en": "{greeting}, {name}",
          "hi": "{greeting}, {name}"
        }
      },
      "output": "video",
      "slots": {
        "greeting": "शुभ दीपावली",
        "name": "Asha",
        "photo": {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/jpeg",
          "name": "me.jpg"
        }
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
