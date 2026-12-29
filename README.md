# Batiyao AI Engine

The Batiyao AI Engine is the open-source app that compute providers run to
serve Batiyao's AI tools: text, pictures, video, speech and music, with
and without a reference file. People use these tools inside Batiyao; every
request reaches an engine instance through Batiyao, and every instance is
named by Batiyao (`Batiyao-7K3MQ9X2TD`: 10 letters and digits; machines named before engine 0.18.0 keep their 4 to 6) and bound to the hardware it runs on.

**In use.** The engine is released for Linux, macOS and Windows (Intel/AMD
and ARM): see [Releases](https://github.com/batiyao-app/AI-Engine/releases).
It comes inside the Batiyao desktop app, or on its own for a server or any
machine without a display:

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh
```

## Connect your models

You write an ordinary MCP server for your models; the engine connects it to
Batiyao. [`docs/MCP-INTERFACE.md`](docs/MCP-INTERFACE.md) is the guide, and
[`docs/capabilities/`](docs/capabilities/) has one page for each capability:
its inputs, what to return, and an example call and answer.

```sh
batiyao-engine selftest -- python my_server.py    # shows exactly what Batiyao will send, and checks the answers
batiyao-engine add -- python my_server.py         # or: batiyao-engine add http://127.0.0.1:9100/mcp
```

With an AI coding assistant, give it the skill
[`batiyao-engine-mcp`](skills/batiyao-engine-mcp/SKILL.md) and say which model
you want to offer.

Small servers to start from are in [`examples/`](examples/). The engine also
has adapters of its own, for ComfyUI among others, so some models need no
server.

## Tool Spec v1

[`spec/`](spec/) defines the 22 capabilities ("kinds") an instance can offer,
with the same inputs and outputs on every host, so Batiyao's apps behave the
same whoever runs the work: text, pictures, video, speech, music, and
templates. An instance offers the ones it has tools for. Read
[the spec](spec/README.md), use the JSON schemas in [`spec/v1/`](spec/v1/),
or the Go package:

```go
s, err := spec.Load()
err = s.CheckRequest(requestJSON)
```

What is published on [developer.batiyao.com](https://developer.batiyao.com/ai-engine)
is taken from this repository.

## Principles

- **One outbound connection.** An instance talks to Batiyao and to the MCP
  servers its owner added (on the machine, on their own server over HTTPS,
  or a provider they have an agreement with, each labelled for people). It
  opens no ports.
- **Content is purged on delivery.** Requests, people's files and outputs are
  deleted from the instance as soon as Batiyao has the result, or on failure.
- **Post-quantum safe from the first release.** Connections use the hybrid
  X25519MLKEM768 key exchange; content is sealed with ML-KEM-768 and X25519;
  every signature is ML-DSA-65 together with a classical signature.
- **Signed releases only.** Every release's `SHA256SUMS` is signed by
  Batiyao with Ed25519 and ML-DSA-65 together (`SHA256SUMS.sig`), with a key
  only Batiyao holds; its public half is pinned in the engine
  (`protocol.ReleaseKey`). The installers install only a build on Batiyao's
  signed list (`https://api.batiyao.com/api/v1/engine/releases`), `update`
  installs only a release whose signature verifies, and Batiyao refuses to
  enrol or connect an engine that reports a build it didn't sign. The
  report comes from the engine itself, so this stops old and unsigned
  builds, not a deliberately altered one.
- **No remote control.** Batiyao sends work and checks; it can never run
  commands on a host's machine.

## Licence and name

The code is licensed under the [Apache License 2.0](LICENSE). "Batiyao" and
the Batiyao logo are trademarks of Batiyao and are not licensed; see
[TRADEMARKS.md](TRADEMARKS.md).
