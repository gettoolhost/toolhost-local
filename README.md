<p align="center">
  <img src="assets/mark.svg" width="56" height="56" alt="">
</p>

<h1 align="center">ToolHost Local</h1>

<p align="center">
  <b>The tools you chose, as you chose them.</b><br>
  A local MCP gateway. Your agents connect to one endpoint and see only the tools you approved,<br>
  pinned to the schema you reviewed, with a log of their tool calls, refused ones included.
</p>

<p align="center">
  <a href="https://github.com/gettoolhost/toolhost-local/actions/workflows/ci.yml"><img src="https://github.com/gettoolhost/toolhost-local/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/gettoolhost/toolhost-local/releases"><img src="https://img.shields.io/github/v/release/gettoolhost/toolhost-local?label=release&color=1e4431" alt="Release"></a>
  <img src="https://img.shields.io/badge/Go-1.26.11-1e4431" alt="Go 1.26.11">
  <a href="LICENSE"><img src="https://img.shields.io/badge/licence-MIT-1e4431" alt="MIT licence"></a>
</p>

<p align="center">
  <a href="#quickstart">Quickstart</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#works-with-your-clients">Clients</a> ·
  <a href="#reference">Docs</a>
</p>

![ToolHost Local between an agent and a filesystem server: 16 tools discovered, 2 approved, 4.9 KB of tool definitions instead of 19.4 KB](assets/readme-hero.svg)

## Two tools, not sixteen

Every MCP server you connect puts all of its tools in your agent's context, and within its reach. The official filesystem server lists 16, including `write_file`, `move_file` and `edit_file`. Connect a few servers and your agent picks from dozens of tools it was never meant to use, while each client config keeps its own copy of your server credentials.

ToolHost Local sits between your agents and your servers:

- Your agent sees one server, `local-gateway`, carrying only the tools you approved.
- A tool you didn't approve is never registered, so the agent can't call it.
- Server credentials stay in ToolHost Local. Your clients hold one local key.

| `server-filesystem` 2.4.0 | Tools in the agent's list | Tool definitions |
|---|---|---|
| Connected directly | 16 | 19.4 KB |
| Through ToolHost Local, 2 approved | 2, plus 5 `gateway__` verbs | 4.9 KB |

Reproduce it with [`scripts/measure-tools-list.sh`](scripts/measure-tools-list.sh); the recorded run is in [docs/MEASUREMENTS.md](docs/MEASUREMENTS.md).

One Go binary and a JSON file. No account, no database, no telemetry: it talks only to the servers you add and their sign-in endpoints.

## Quickstart

Install:

```bash
# macOS or Linux: verifies the release checksum, installs to ~/.local/bin (--dir to change)
curl -fsSL https://raw.githubusercontent.com/gettoolhost/toolhost-local/main/install.sh | bash

# or Homebrew
brew install gettoolhost/tap/toolhost

# or from source, with Go 1.26.11+
git clone https://github.com/gettoolhost/toolhost-local && cd toolhost-local
go build -o toolhost ./cmd/toolhost
```

Windows builds are on the [releases page](https://github.com/gettoolhost/toolhost-local/releases).

Add a server, approve two of its tools, and attach your client. This path needs no second terminal, no port and no key: the client spawns the gateway itself. The example server runs through `npx`, so it needs Node.js:

```console
$ toolhost init
wrote ~/.toolhost/toolhost.json

$ toolhost mcp add fs -- npx -y @modelcontextprotocol/server-filesystem ~/notes
added backend fs (stdio)

$ toolhost discover    # lists all 16 tools; none is callable yet

$ toolhost approve fs__read_text_file fs__list_directory
approved fs__list_directory
approved fs__read_text_file
every running gateway picks this up within ~2s

$ toolhost attach claude --stdio
created local-gateway server entry in ~/.claude.json
wrote ~/.claude/skills/toolhost-gateway/SKILL.md — Claude Code learns the gateway__* tools

$ toolhost doctor
✓ config ~/.toolhost/toolhost.json parses
✓ gateway token resolves
- 127.0.0.1:8080 free — run toolhost serve or toolhost install
✓ audit log dir ~/.toolhost writable
✓ backend fs         stdio "npx" on PATH
- service not installed (toolhost install to persist)
all checks passed
```

`init` writes a token, but only the HTTP front door uses one; stdio clients don't. An approval or enable reaches every client that shares the config within about two seconds.

### One gateway for several clients

Each `--stdio` client spawns its own gateway, with its own copy of every backend: three clients and four `npx` servers run twelve backends. One HTTP gateway runs each backend once for all clients:

```console
$ toolhost serve        # terminal 1 — or: toolhost install
toolhost serving 2 tools on http://127.0.0.1:8080/mcp (audit: toolhost_audit.jsonl, watching config)

$ toolhost attach claude     # terminal 2 — adds the local-gateway entry, with the local key
```

`mcp add` takes the same `name -- command args` form as the `mcp add` command in most client CLIs. Already set servers up in a client? `toolhost mcp import claude` copies them across.

## What your agent sees

Your agent's tool list holds `fs__read_text_file`, `fs__list_directory` and the five `gateway__` verbs. Everything else gets an exact answer:

```text
call fs__list_directory          → [FILE] note.txt
call fs__write_file              → unknown tool "fs__write_file"
gateway__call fs__write_file     → "fs__write_file" is discovered but not approved
                                   — ask a human with gateway__request
gateway__request fs__write_file  → {"requested":["fs__write_file"],
                                    "note":"a human reviews petitions — nothing is granted yet"}
```

You answer from the terminal:

```console
$ toolhost requests
  tool   fs__write_file                   just now
        reason: save the summary

grant:  toolhost requests --accept <name>
deny:   toolhost requests --deny <name> --reason …
```

`--accept` approves the tool exactly as `toolhost approve` does, schema pinned. A denied request stays denied, and `gateway__discover` shows the agent your reason, so it doesn't ask again.

## How it works

**Exact.** One function, `core.Resolve`, builds the tool list from three sets: what your servers report, what you approved, and what is enabled. Only tools in all three are registered on the endpoint. Each registered tool's handler is wired straight to its server, so there is no lookup for a hidden tool to slip through. Two servers claiming the same tool name is an error, not a guess. A tool whose definition the MCP SDK can't register — a missing input schema, say — is skipped with a reason, and the server's other tools still serve. A server that is down contributes no tools until it reconnects, and a server that says its tool list changed is read again and republished, so a new tool you approve goes live without a restart.

**Held.** `toolhost approve` records a SHA-256 of each tool's input and output schema. If a server later changes that schema, the tool leaves the list as soon as the gateway sees the change — when the server announces a new tool list, or at its next reconnect — and `gateway__call` says why. It stays off until you approve the new schema. The pin covers the schemas only: a changed description or annotation doesn't hold the tool; it reaches the agent's list on the next refresh.

**Honest.** Calls that run, refused calls (direct or through `gateway__call`), failed key checks, the agent's enables, disables and requests, and reloads are appended to a JSONL audit log. Records carry the tool, timing and error, never arguments or results. A call that reaches the backend and fails comes back to the agent as a tool result marked as an error, in plain words, while the audit keeps the raw error. The log is best-effort: if a write fails, that record is lost and the call goes ahead. Past `audit_max_mb` (10 MiB by default) the file moves to `.1`, replacing the previous one.

```console
$ toolhost audit -n 3
2026-11-27T10:17:05Z  tool_call       backend=fs  tool=fs__list_directory  6ms
2026-11-27T10:17:06Z  tool_forbidden  tool=fs__write_file
2026-11-27T10:17:06Z  govern          tool=request:fs__write_file
```

### Discovered, approved, enabled

![Three steps: the server discovers a tool, you approve it with its schema pinned, then you or the agent enable it](assets/readme-steps.svg)

| Step | Who decides | What it means |
|---|---|---|
| Discovered | the server | Listed in the catalogue. Not callable. |
| Approved | you, with `toolhost approve` | Pinned to the schema you saw. Eligible for the list. |
| Enabled | you or the agent, from the approved set | On the agent's list and callable as `server__tool`. |

With no `enabled` list in the config, every approved tool is enabled. `"enabled": []` enables none. The agent can never approve anything.

### The agent's five verbs

| Verb | What it does |
|---|---|
| `gateway__discover` | Searches the whole catalogue and shows each tool's state: enabled, approved, discovered or denied. |
| `gateway__enable` | Puts approved tools on the list. Subscribed clients get `tools/list_changed`. |
| `gateway__disable` | Takes tools off the list. They stay approved. |
| `gateway__call` | Calls an enabled tool by name, for clients that don't refresh their tool list. A refusal says why, and a failed call comes back marked as an error. |
| `gateway__request` | Asks you for an unapproved tool, or proposes a whole server: an address or a command, never credentials. |

Health and history are not tools: `toolhost status` (or `GET /status` with the key) and `toolhost audit`.

## Works with your clients

`toolhost attach <client>` merges one `local-gateway` entry, with the local key, into the client's own config file and leaves every other entry alone. Codex and Devin are attached through their own `mcp add` commands; Codex reads the key from `$TOOLHOST_TOKEN`. For Claude Code and Devin, attach also writes a `SKILL.md` that teaches the `gateway__` verbs into the client's user skills folder.

```text
claude  claude-desktop  cline  codex  cursor  devin  gemini  opencode  roo  vscode  windsurf  zed
```

- `toolhost attach` with no client lists which clients are installed and which are already attached.
- `--project` writes the client's project file in this folder, as a tokenless stdio spawn.
- `--stdio` has the client spawn its own `toolhost serve --stdio` instead of calling HTTP — no token or port involved.
- Each `--stdio` client runs its own gateway and its own copy of every backend. All of them read one config, so an approval or enable reaches every client within about two seconds.
- `--dry-run` shows the merge; `--print` prints the entry for any other client.

Any client that speaks Streamable HTTP can use `http://127.0.0.1:8080/mcp` with `Authorization: Bearer <token>`.

## Servers and credentials

- **Transports:** stdio, Streamable HTTP and SSE upstreams. Another ToolHost Local can be an upstream too (`passthrough`).
- **Upstream auth, per server:** static headers, a bearer token, OAuth client credentials, or OAuth with PKCE through `toolhost mcp auth <name>`. OAuth grants live in the state directory, never in `toolhost.json`.
- **Credentials stay on their origin:** headers and tokens go only to the server's own scheme, host and port. A redirect to another origin is refused.
- **Secrets by reference:** `env:NAME` stays literal in the config and resolves when the server connects. An unset or empty variable stops the connection.
- **Least environment:** a stdio server gets a baseline (`PATH`, `HOME`, `SHELL`, `TERM`, `USER`, `LOGNAME`, `LANG`, `LC_ALL`, temp dirs, `XDG_CONFIG_HOME`, `XDG_CACHE_HOME`, and their Windows counterparts) plus only the variables you name in `env` or `env_allowlist`. `env_inherit: true` passes everything through.
- **Live config:** edits to `toolhost.json`, from the CLI, the agent or your editor, apply in about two seconds without a restart. A dead server reconnects with backoff, from 2 seconds up to 5 minutes.

## Security defaults

- Listens on `127.0.0.1:8080`.
- One bearer key, compared in constant time. A wrong key gets `401` and an `auth_failed` record.
- A request from a web page on another site (an `Origin` that isn't local) gets `403` before the key is checked. So does a `Host` header that isn't local on a loopback connection, which stops DNS rebinding from a browser tab.
- Config, audit log and request queue are written `0600` in a `0700` directory under `~/.toolhost`. Nothing is written into a project folder unless you ask: `toolhost init --shared` writes `./.toolhost/`, and `attach --project` writes the client's project file.
- Upstream calls time out after 60 seconds by default (`call_timeout`, with a per-server override).
- Release checksums are signed with cosign (keyless) and carry build provenance attestations.
- No telemetry. If you search the dependencies you'll find `check-proxy-existence.com` in the MCP Go SDK: it builds a request for that URL only to ask Go's proxy settings whether a proxy applies, and never sends it (`oauthex/oauth2.go`, `proxyConfigured`).

Please report vulnerabilities as described in [SECURITY.md](SECURITY.md).

## Run it as a service

```bash
toolhost install     # a launchd (macOS) or systemd --user (Linux) service; no root
toolhost status      # backends, tool counts and pending requests
```

## Not in ToolHost Local

One gateway, one key, one machine. ToolHost Local doesn't have users or teams, a key per client, per-client tool sets, rate limits, a web console, or prompts before each call.

## ToolHost, hosted

ToolHost Local is the open-source edition of ToolHost. The hosted edition:

- connects remote MCP servers over HTTPS;
- gives each client its own key and its own exact tool set;
- holds changed tools for your review;
- asks before each call to a destructive tool;
- shows activity in plain words.

Early access is by invitation from the waitlist.

## Reference

| Guide | Covers |
|---|---|
| [Configuration](docs/CONFIGURATION.md) | Every `toolhost.json` field, and where config and state live. |
| [CLI](docs/CLI.md) | Every command and flag. |
| [Approvals and requests](docs/GOVERNANCE.md) | The three steps, the five verbs, requests and the audit log. |
| [Transports](docs/TRANSPORTS.md) | Stateless and stateful modes, stdio, upstreams, chaining gateways. |
| [Authentication](docs/AUTHENTICATION.md) | The local key, upstream auth, `env:` references. |
| [Operations](docs/OPERATIONS.md) | The service, reloads, status, troubleshooting. |
| [Architecture](docs/ARCHITECTURE.md) | Ports and adapters, the resolver, a call from end to end. |

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md). Every change passes:

```bash
go vet ./... && gofmt -l . && go test ./... -count=1
go test -race ./... -count=1    # CI also runs govulncheck
```

## Licence

MIT. See [LICENSE](LICENSE).
