# text.generate

Write text from a prompt: answers, writing, captions.

**Family:** text · **Priced per:** request

## What good work is

Write text from the prompt. Answer in the prompt's language unless `language` says otherwise. Return only the answer: no thinking, no preamble. Respect `max_tokens`.

## Your MCP tool

Tag it with `"_meta": {"batiyao/kind": "text.generate", "batiyao/model": "<your model>"}` and give it this `inputSchema`: these inputs, plus any optional ones of your own, which Batiyao never sends (files arrive inline as `{data, mime_type, name}`):

```json
{
  "additionalProperties": false,
  "properties": {
    "language": {
      "description": "A BCP 47 language tag, such as en, hi or pt-BR.",
      "pattern": "^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$",
      "type": "string"
    },
    "max_tokens": {
      "default": 1024,
      "maximum": 8192,
      "minimum": 1,
      "type": "integer"
    },
    "prompt": {
      "maxLength": 20000,
      "minLength": 1,
      "type": "string",
      "x-batiyao-longest": 400000
    }
  },
  "required": [
    "prompt"
  ],
  "type": "object"
}
```

**Text you may take more or less of** (Tool Spec 1.18): `prompt` (usually 20000, at most 400000). Give the input your own `maxLength`, a whole number, 100 or more, written on the input itself (not inside an `anyOf` or a `$ref`): the most characters (Unicode code points) your model reads in the script it reads best, usually English. Batiyao sends you no more than that, and `selftest` tries a number above the usual one. A text within your number that you still can't read whole, such as one in Hindi script, which takes more tokens, is `INVALID_INPUT` with about how much you take. Never cut a text silently. A request has one price whatever its length: state only a number your price covers.

**Say how long it takes** (Tool Spec 1.19): `"batiyao/time": {"fixed_s": <seconds>, "per": {"prompt": <seconds>}}` in the tool's `_meta`. `per` may name `prompt` (for each 1,000 characters). People see the time before they ask, and a job is stopped 5 minutes after it; without it, at 15 minutes. How to measure it: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say how much the model reads at once** (Tool Spec 1.23): `"batiyao/context": {"window": 32768, "answer": 4096}` in the tool's `_meta`. `window` is the tokens one request really gets on the running model, the question and its answer together (2048 to 2000000), never the number on the model's card. `answer` is the most of one answer (at most 8192, and half the window). Give `prompt` a larger `maxLength` with it, about 4 characters for each token of `window` less `answer`: Batiyao never sends more than that, and without one it stays at 20,000. `add` and `selftest` try it with a long text. Where to read the number, and how to keep a server from cutting a text: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

**Say which languages it knows** (optional): `"batiyao/languages": ["hi", "my"]` in the tool's `_meta` is only Hindi and Burmese: the languages it answers in (it reads at least those). Batiyao sends you no request that names another. One that names none can still come: answer `UNSUPPORTED` if you don't know its language. `["*"]` is any language (Tool Spec 1.20). Write what the model's documentation says, and leave it out if it doesn't say. The codes: [MCP-INTERFACE.md](../MCP-INTERFACE.md).

## What to return

One `text` content item with the answer. No files.

## Example

The call (the sample request `batiyao-engine add` sends first; `batiyao-engine selftest` sends it, and the other calls [MCP-INTERFACE.md](../MCP-INTERFACE.md) lists under selftest):

```json
{
  "id": 7,
  "jsonrpc": "2.0",
  "method": "tools/call",
  "params": {
    "arguments": {
      "language": "en",
      "prompt": "Write a two-line poem about the monsoon."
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
        "text": "...",
        "type": "text"
      }
    ]
  }
}
```

Errors use the codes in [MCP-INTERFACE.md](../MCP-INTERFACE.md#5-errors): `INVALID_INPUT`, `UNSUPPORTED`, `REFUSED_CONTENT` and `TOO_LARGE` don't count against you.
