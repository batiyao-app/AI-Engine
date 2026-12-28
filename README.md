# Batiyao AI Engine

The Batiyao AI Engine is the open-source app that compute providers run to
serve Batiyao's AI tools: text, pictures, video, speech and music, with
and without a reference file. People use these tools inside Batiyao; every
request reaches an engine instance through Batiyao, and every instance is
named by Batiyao (`Batiyao-7K3MQ9X2TD`: 10 letters and digits; machines named before engine 0.18.0 keep their 4 to 6) and bound to the hardware it runs on.

The engine app is released for Linux, Windows and macOS. Signed builds are
on [GitHub Releases](https://github.com/batiyao-app/AI-Engine/releases).
The engine runs no models: it gives this machine a Batiyao identity and
passes Batiyao's calls to an MCP server you add, or to a built-in adapter
you connect.

## Install

The engine comes two ways, the same signed releases either way:

- **In the Batiyao desktop app** (Mac, Windows, Linux): the app bundles the
  engine, runs it in the background and keeps it updated. Nothing else to
  install.
- **On its own**, for a server or any machine without a display, with the
  installer below. It installs only the engine.

Linux and macOS:

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://batiyao.com/engine/install.ps1 | iex
```

The installer downloads the latest release, checks its SHA-256 checksum and
that Batiyao signed the build, puts `batiyao-engine` on your PATH, asks you
to approve this machine in the browser with your Batiyao account, and starts
the engine in the background (launchd on a Mac, systemd on Linux, Task
Scheduler on Windows). If it prints a PATH line, paste it, or open a new
terminal.

You can name an MCP server in the same command:

```sh
curl -fsSL https://batiyao.com/engine/install.sh | sh -s -- http://127.0.0.1:9100/mcp
curl -fsSL https://batiyao.com/engine/install.sh | sh -s -- -- python3 my_server.py
```

On Windows, set `$env:BATIYAO_MCP` to the server URL before running the
installer.

## After install

Add tools, then check them. The running engine picks up `add` and `remove`
by itself.

```sh
batiyao-engine add http://127.0.0.1:9100/mcp             # Streamable HTTP on this machine
batiyao-engine add -- python3 my_server.py              # or a server the engine starts (stdio)
batiyao-engine add --header "Authorization: Bearer $MY_TOKEN" https://gpu.example.com/mcp
batiyao-engine check                                    # sample calls, checked like Batiyao checks them
batiyao-engine list                                     # servers, tools, and where each runs
```

To connect a ChatGPT plan, turn on device code sign-in at
[chatgpt.com/#settings/Security](https://chatgpt.com/#settings/Security),
then:

```sh
batiyao-engine add chatgpt --account codex --device-code
```

`--device-code` is not Sign in with ChatGPT. The engine prints the warning
when you connect. Details, including the official browser sign-in, are in
[the MCP interface](docs/MCP-INTERFACE.md).

Other commands:

```sh
batiyao-engine enrol                  # identity, if you skipped the installer
batiyao-engine run                    # stay connected; the installer already starts this
batiyao-engine update                 # latest signed release
batiyao-engine update --check
batiyao-engine version
batiyao-engine remove <server>
```

On a Mac the background log is `~/Library/Logs/batiyao-engine.log`. Full
setup, the tool contract, and the local control API:
[docs/MCP-INTERFACE.md](docs/MCP-INTERFACE.md) and
[developer.batiyao.com/ai-engine](https://developer.batiyao.com/ai-engine).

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

## Licence and name

The code is licensed under the [Apache License 2.0](LICENSE). "Batiyao" and
the Batiyao logo are trademarks of Batiyao and are not licensed; see
[TRADEMARKS.md](TRADEMARKS.md).
