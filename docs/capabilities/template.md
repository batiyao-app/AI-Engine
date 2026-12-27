# template

Since 1.7. Make a template's result on the supplier's machine: the person's slot values in, one finished picture or video out, at the tool's one price. A template tool's inputs are its card's slots, not a fixed list: the card rides in the tool's _meta as batiyao/template, its id is the tool's batiyao/model, and the result is checked against the card's output. New template tools are reviewed before they are listed, and only adults are sent them.

**Family:** template · **Priced per:** request · **Since spec:** 1.7

## What good work is

One finished picture or video that looks like the template's cover and preview, with the person's photo, name and words where the card says, made the same way every time. Your card may require slots: it's your tool (the sample requires the name). Only a template Batiyao hosts with no steps never requires the photo or the name. Every slot the card doesn't require may be left out, and selftest makes each such call. A slot left out is simply absent, and the tool doesn't draw it. The phone fills a slot's default before sending, in the person's app language, falling back to the card's language; Batiyao doesn't fill defaults. No AI in the result unless the person asked for it with this template.

Never draw "Template by <name>" or the AI label, and leave no room for them. The app shows the credit in its own UI and in the caption, and shows "Made with AI" outside the picture for a result with AI in it. The engine writes Batiyao's AI marker into every result file.

## Your MCP tool

A template is one tool. Write its card ([template.json](../../spec/v1/template.json), described in [the spec README](../../spec/README.md#templates)) with `author.type` `engine` and no fee, then:

- `_meta`: `batiyao/kind` `template`, `batiyao/model` the card's `id`, and `batiyao/template` the card itself.
- `inputSchema`: the card's `slots`: the same inputs, the same required ones and the same constraints (`minLength`, `maxLength`, `minItems`, `maxItems`, `enum`); only descriptions may differ. The card's file slots are links (`{url, mime_type, name}`, as apps send them); your tool receives files inline as `{data, mime_type, name}`, as for every kind. Lengths count Unicode code points, as JSON Schema does, so a name in an Indic script shows fewer letters than its number suggests; Batiyao's own cards allow 40. `model` is optional: list it only if you want the template's id, and selftest then sends it.
- `batiyao/languages`, if you give it, is the language of the template's words.
- `batiyao/time` (Tool Spec 1.19), such as `{"fixed_s": 90}`, is how long it usually takes, in seconds: people see it before they ask, and a job is stopped 5 minutes after it (without it, at 15 minutes).
- Price: your tool's one price per request (the card has no fee). Batiyao adds its platform fee.
- Cover and preview: clean plates (no photo or name), kept on your machine and served by your tool, never at a URL (Tool Spec 1.10). The cover is always a picture (PNG, JPEG or WebP) of at most 100 KB: your own clean frame, with no default words. The preview may be an MP4, at most 400 KB. The card names each as `{"file": "cover.jpg", "mime_type": "image/jpeg", "bytes": 41872, "sha256": "<hex>"}`, and your MCP server serves it as a resource at `batiyao-file://<tool>/<file>` (your MCP tool name, then the file): declare the `resources` capability, list each in `resources/list`, and answer `resources/read` with `{"contents": [{"uri": ..., "mimeType": ..., "blob": "<base64>"}]}`. Batiyao asks your engine for each file at review, checks its size, type and hash against the card, and serves only its own copy; a changed file or card is a new version, reviewed again. A template on a Streamable HTTP server (one added with a URL, the Batiyao desktop app's included) needs engine 0.24.3 or later for Batiyao to get its files: older engines refuse them, and the review never starts. The engine reads each file in an MCP session of its own, opened for that file and closed after.
- Layout (optional, Tool Spec 1.12): if your template is a composition (a background, the person's photo, their words, pictures, music), give it as a [batiyao-layout/1](../../spec/v1/layout.json) layout too, and the phone makes it on the person's device instead of your machine. The card then has `"layout": {"format": "batiyao-layout/1", "file": "layout.json"}` and `package`: `{file, mime_type, bytes, sha256}` for layout.json (`application/json`) and every file the layout names, nothing else, at most 10 MB in all, each served like the cover. Fonts are Batiyao's shared fonts by id, never files. A text layer with `"recolor": true` (Tool Spec 1.14) lets people change its colour; that needs engine 0.23.0 or later, and older engines refuse the layout. No `video` layers yet. With a layout you may leave out `overlay`, and you may add `steps` (engine requests the phone runs first, as in a template Batiyao hosts). Your tool must still make the template by itself: Batiyao uses it when the phone can't, and selftest checks both the tool and the layout.
- Example (optional, Tool Spec 1.11): a finished sample, served the same way: `{"file": "example.mp4", "mime_type": "video/mp4", "bytes": ..., "sha256": ..., "poster": {"file": "example-poster.jpg", ...}}`. A video or picture of at most 2 MB; the poster, only for a video, is a picture of at most 200 KB. Every file the card names has its own name.
- Overlay (Tool Spec 1.9, optional): where your tool draws the person's photo and words on its output, so the phone can place them over the cover and preview while the person picks a template. `at_ms` is the moment your cover and preview show (0 for a picture); each layer is a `photo` (`box`, `source` `{"slot": "photo"}`, `cutout` or `frame`) or a `text` (`box`, `text` such as `"{name}"`, a font from Batiyao's shared fonts by id, `min_px` to `max_px`, `color`), with boxes in fractions of the frame and `when_missing` `hide`. Draw them there: a face small at the bottom on the overlay is a face small at the bottom in the result. The fields are a layout's photo and text layers (see [the spec README](../../spec/README.md#templates)).
- Music: Batiyao's library's, or your own with a `credit`, or `none`: no sound track at all.
- A new template tool is reviewed before it is listed, and only adults are sent it.

Run `batiyao-engine selftest` first: it checks the card, reads each file the card names (cover, preview, example, poster, layout and package) through your resources, checks the layout against the card and package, and calls the tool with no optional slots, with each one alone and with all of them, and with each list at its fewest and most items, then checks every result against the card's `output` (a video's size and length with ffprobe).

The sample card's tool:

```json
{
  "_meta": {
    "batiyao/kind": "template",
    "batiyao/model": "tpl_kite_festival",
    "batiyao/template": {
      "author": {
        "name": "Kite Studio",
        "type": "engine"
      },
      "cover": {
        "bytes": 48211,
        "file": "cover.jpg",
        "mime_type": "image/jpeg",
        "sha256": "e7bc2c20b102a66ffd14de3b7e423c357c5bd97e62e3ac2ddc7655086a425f47"
      },
      "description": {
        "en": "You and up to two friends flying kites, with your name in the sky.",
        "hi": "आप और दो दोस्त पतंग उड़ाते हुए, आसमान में आपका नाम।"
      },
      "id": "tpl_kite_festival",
      "language": "hi",
      "music": {
        "credit": "Patang, by Kite Studio",
        "source": "author_owned"
      },
      "occasions": [
        "makar_sankranti"
      ],
      "output": {
        "height": 1280,
        "max_seconds": 6,
        "mime_types": [
          "video/mp4"
        ],
        "width": 720
      },
      "preview": {
        "bytes": 352110,
        "file": "preview.mp4",
        "mime_type": "video/mp4",
        "sha256": "93c0650b094e65e39d4f51e61dd0bdbb7d26acb62194fc5724407c1c30f5beba"
      },
      "regions": [
        "IN"
      ],
      "slots": {
        "additionalProperties": false,
        "properties": {
          "friends": {
            "items": {
              "additionalProperties": false,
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
            "maxItems": 2,
            "minItems": 1,
            "type": "array",
            "x-batiyao-slot": {
              "label": {
                "en": "Friends' photos",
                "hi": "दोस्तों की फ़ोटो"
              },
              "type": "ImageRef"
            }
          },
          "name": {
            "maxLength": 40,
            "minLength": 1,
            "type": "string",
            "x-batiyao-slot": {
              "default": "profile_name",
              "label": {
                "en": "Your name",
                "hi": "आपका नाम"
              },
              "type": "Prompt"
            }
          },
          "photo": {
            "additionalProperties": false,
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
            "x-batiyao-slot": {
              "default": "profile_photo",
              "label": {
                "en": "Your photo",
                "hi": "आपकी फ़ोटो"
              },
              "type": "ImageRef"
            }
          }
        },
        "required": [
          "name"
        ],
        "type": "object"
      },
      "title": {
        "en": "Kite festival",
        "hi": "पतंग उत्सव"
      },
      "version": 2,
      "window": {
        "after_days": 1,
        "before_days": 10
      }
    }
  },
  "description": "Kite festival: you and up to two friends flying kites",
  "inputSchema": {
    "additionalProperties": false,
    "properties": {
      "friends": {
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
        "maxItems": 2,
        "minItems": 1,
        "type": "array",
        "x-batiyao-slot": {
          "label": {
            "en": "Friends' photos",
            "hi": "दोस्तों की फ़ोटो"
          },
          "type": "ImageRef"
        }
      },
      "name": {
        "description": "What the person asked for, in their own words.",
        "maxLength": 40,
        "minLength": 1,
        "type": "string",
        "x-batiyao-slot": {
          "default": "profile_name",
          "label": {
            "en": "Your name",
            "hi": "आपका नाम"
          },
          "type": "Prompt"
        }
      },
      "photo": {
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
        "type": "object",
        "x-batiyao-slot": {
          "default": "profile_photo",
          "label": {
            "en": "Your photo",
            "hi": "आपकी फ़ोटो"
          },
          "type": "ImageRef"
        }
      }
    },
    "required": [
      "name"
    ],
    "type": "object"
  },
  "name": "kite_festival"
}
```

## What to return

Exactly one file of a type the card's `output` lists, at its size, and no text items: a video as a `resource` blob (at most `max_seconds` long), a picture as an `image` item. There is no way yet to ask for a template's picture version, so return the first type the card lists. Batiyao checks the file's actual bytes against its type.

## Example

The call, with every slot:

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "friends": [
        {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/png",
          "name": "picture.png"
        },
        {
          "data": "\u003cbase64\u003e",
          "mime_type": "image/png",
          "name": "picture2.png"
        }
      ],
      "name": "Asha",
      "photo": {
        "data": "\u003cbase64\u003e",
        "mime_type": "image/png",
        "name": "picture.png"
      }
    },
    "name": "kite_festival"
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you. `UNSUPPORTED` from a template tool means that the person sees "This template can't do that right now", nothing is charged, and no other tool is tried.
