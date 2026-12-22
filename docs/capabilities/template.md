# template

Since 1.7. Make a template's result on the supplier's machine: the person's slot values in, one finished picture or video out, at the tool's one price. A template tool's inputs are its card's slots, not a fixed list: the card rides in the tool's _meta as batiyao/template, its id is the tool's batiyao/model, and the result is checked against the card's output. New template tools are reviewed before they are listed, and only adults are sent them.

**Family:** template · **Priced per:** request · **Since spec:** 1.7

## What good work is

One finished picture or video that looks like the template's cover and preview, with the person's photo, name and words where the card says, made the same way every time. A template must work with less: the person may leave out every slot the card doesn't require (selftest makes each such call). No AI in the result unless the person asked for it with this template.

## Your MCP tool

A template is one tool. Write its card ([template.json](../../spec/v1/template.json), described in [the spec README](../../spec/README.md#templates)) with `author.type` `engine` and no steps, layout or fee, then:

- `_meta`: `batiyao/kind` `template`, `batiyao/model` the card's `id`, and `batiyao/template` the card itself.
- `inputSchema`: the card's `slots` (the same inputs, the same required ones, the same list caps; files arrive inline as `{data, mime_type, name}`). `model` is optional: list it only if you want the template's id.
- Price: your tool's one price per request (the card has no fee). Batiyao adds its platform fee.
- Cover and preview: clean plates (no photo or name) at any https URL. Batiyao copies both into its own storage at review and serves only its copies; a changed URL or card is a new version, reviewed again.
- Music: Batiyao's library's, or your own with a `credit`, or none.
- A new template tool is reviewed before it is listed, and only adults are sent it.

Run `batiyao-engine selftest` first: it checks the card and calls the tool with no optional slots, with each one alone and with all of them, and with each list at its fewest and most items, then checks every result against the card's `output` (a video's size and length with ffprobe).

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
        "mime_type": "image/jpeg",
        "url": "https://kites.example.com/tpl_kite_festival/cover.jpg"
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
        "mime_type": "video/mp4",
        "url": "https://kites.example.com/tpl_kite_festival/preview.mp4"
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

One file of a type the card's `output` lists, at its size: a video as a `resource` content item (at most `max_seconds` long), a picture as an `image` item. Batiyao checks the file's actual bytes against its type.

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

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
