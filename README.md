# Batiyao AI Engine

The Batiyao AI Engine is the open-source app that compute providers run to
serve Batiyao's AI tools: text, pictures, video, speech and music, with
and without a reference file. People use these tools inside Batiyao; every
request reaches an engine instance through Batiyao, and every instance is
named by Batiyao (`Batiyao-7KQ2X`) and bound to the hardware it runs on.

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
- **Signed releases only.** An instance runs and updates only to builds
  Batiyao has signed.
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
