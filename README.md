# Batiyao AI Engine

The Batiyao AI Engine is the open-source app that compute providers run to
serve Batiyao's AI tools: text, pictures, video, speech and music, with
and without a reference file. People use these tools inside Batiyao; every
request reaches an engine instance through Batiyao, and every instance is
named by Batiyao (`Batiyao-7K3MQ9X2TD`: 10 letters and digits; machines named before engine 0.18.0 keep their 4 to 6) and bound to the hardware it runs on.

**Status: phase 0, under construction.** This repository holds Tool Spec v1
today. The engine app (Linux, Windows, macOS), enrolment and the conformance
test follow; see the roadmap below.

## Tool Spec v1

[`spec/`](spec/) defines the 14 tool kinds every instance speaks, with the
same inputs and outputs on every host, so Batiyao's apps behave the same
whoever runs the work. Read [the spec](spec/README.md), or use the Go
package:

```go
s, err := spec.Load()
err = s.CheckRequest(requestJSON)
```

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

## Roadmap (phase 0)

1. Tool Spec v1 (this repository, now)
2. Batiyao's engine service: enrolment, names, certificates
3. The engine app on Linux, with the ComfyUI adapter
4. The conformance test (`batiyao-engine selftest`)
5. Windows and macOS builds

## Licence and name

The code is licensed under the [Apache License 2.0](LICENSE). "Batiyao" and
the Batiyao logo are trademarks of Batiyao and are not licensed; see
[TRADEMARKS.md](TRADEMARKS.md).
