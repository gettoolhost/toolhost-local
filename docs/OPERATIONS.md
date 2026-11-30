# Operations

## Install it

```bash
brew install gettoolhost/tap/toolhost      # or: go install github.com/gettoolhost/toolhost-local/cmd/toolhost@latest
                                           # or: curl -fsSL https://raw.githubusercontent.com/gettoolhost/toolhost-local/main/install.sh | bash
toolhost init                              # global env: ~/.toolhost/toolhost.json
toolhost init --project                    # or a private env for this folder
toolhost doctor                            # verify: config, token, port, backends, grants, service
toolhost attach                            # survey every known client — attached or not
toolhost attach <client>                   # register with your agent — claude · claude-desktop · cline · codex · cursor · devin · gemini · opencode · roo · vscode · windsurf · zed
toolhost install                           # persist as a user service (launchd / systemd --user)
```

Default config resolution, nearest scope first: `-c` → this folder's
private env (`~/.toolhost/projects/<id>/toolhost.json`, created by
`init --project`) → `./.toolhost/toolhost.json` → `~/.toolhost/toolhost.json`
(`$TOOLHOST_HOME` relocates the whole home).

All runtime state lives in the environment's **state dir** — beside the
config for home envs, in the keyed `projects/<id>/` dir for folder envs.
Tokens, grants, audit log, and the agent request queue land there, never
in the working folder: a committed `./.toolhost/toolhost.json` produces no
artifacts. A relative `audit_log` anchors to the state dir.

## Run it

```bash
toolhost serve                    # foreground, HTTP mode
toolhost serve --stdio            # as a client's spawned subprocess
toolhost install && toolhost uninstall   # user service
```

- macOS: `~/Library/LaunchAgents/ai.toolhost.gateway.plist` — RunAtLoad +
  KeepAlive; stdout/stderr → `toolhost_serve.log` beside the config.
- Linux: `~/.config/systemd/user/toolhost.service` — `Restart=always`.
- The unit points at the `toolhost` found on `PATH` when that is the same
  binary (Homebrew's `bin/toolhost` symlink, say), so a `brew upgrade`
  keeps it working; otherwise it records the resolved absolute path. A
  relative `PATH` entry is ignored. The config path is the one you invoked
  `install` with. Build first, don't install a `go run` temp.
- Re-install is safe: bootout + bootstrap picks up the new unit.

Each `serve --stdio` client runs its own gateway and its own copy of every
backend: three clients with four `npx` servers run twelve backends.
They share one config, request queue and audit log, so an enable in one
client reaches the others within about two seconds. `toolhost serve` and
`toolhost install` run each backend once for all clients.

## Observe it

```bash
toolhost status          # gateway up: live report; down: config-only view
toolhost audit           # tail the audit log — -n <count>, -kind <kind>
curl localhost:8080/healthz
tail -f toolhost_audit.jsonl
```

Status shows: mode, listen, per-backend up/down + transport + tool count,
pending agent requests, schema-drifted tools awaiting re-approval, and (in
the fallback) which oauth backends hold stored grants.

The tool line, when an HTTP gateway answers, is
`tools: N served / N approved`. Served is what the front door actually
registers, so it reads 0 while a name clash fails the resolve, and keeps
the previous surface while a broken config edit is on disk. With no HTTP
gateway answering, `status` says so and adds that a stdio gateway runs
inside the client that spawned it, where `status` can't see it.

## Backend reconnect

A backend that fails to connect at boot — or whose session dies later —
is retried automatically with exponential backoff (2s doubling to a 5m
cap, ±25% jitter). Reconnects never block the control plane: dials run
outside the live-set lock, and a config reload that lands mid-dial wins
the slot. Death signals carry the session identity, so a stale signal
can't kill a replacement session. A failed tool call is also a liveness
signal — an HTTP session can look alive after the wire dies, so a
transport-level `Call` error retires the session (caller-side timeouts
and cancellations don't). Removing the backend from config stops its
retries. Every drop and reconnect is audited (`backend_error` /
`backend_up`) and `toolhost status` shows the backend `down` meanwhile.

## Change it live

`serve` polls the config every ~1.5s — edit by hand or via CLI.

- Hot: `approved`, `enabled`, `backends` (unchanged sessions
  kept; changed re-dialed; removed closed), `call_timeout`. The request
  queue (`toolhost_requests.json` in the state dir) is re-read on demand.
- Restart-required: `listen`, `token`, `audit_log`, `mode` — logged,
  current values kept.
- Atomic saves (tmp+rename) mean the watcher never reads a torn write.
- A config that doesn't load (invalid, unreadable or deleted) keeps the
  current surface and audits `reload` + err. `status` and `doctor` report
  `config invalid since <time>: <error>; still running the previous
  config`, and `doctor` exits 1, until it loads again.
- A resolve that fails (two servers claim one name) serves no tools from
  any server until it resolves; the five `gateway__` verbs stay. `status`
  and `doctor` report `could not resolve the tools since <time>: <error>`,
  and `doctor` exits 1, until it does. GET /status carries
  `resolve_error`.
- Every writer (the CLI, the agent's enable and disable, petitions and
  verdicts) takes the file's lock first, waiting up to 10s for another
  writer. A save from a stale read fails with `config changed on disk
  since it was read — nothing written to <path>; run the command again`.
- Modern stateless subscribers, legacy stateful clients, and stdio clients
  can receive `tools/list_changed`. The `gateway__discover`/`call`
  meta-tools provide a pull path when the client does not refresh.

## Files

| path | purpose |
|---|---|
| `toolhost.json` | config — policy; lives in the env (home or project dir for `--shared`) |
| `toolhost_tokens.json` | upstream OAuth grants (state dir) |
| `toolhost_audit.jsonl` | the audit log, best-effort and rotated at `audit_max_mb` (state dir) |
| `toolhost_requests.json` | pending agent requests (state dir) |
| `~/.toolhost/locks/*.lock` | write locks, one per config or request queue, keyed by the file's real path; empty, safe to leave |
| `degraded/<pid>.json` | a running gateway's note that it isn't serving what the config says: the config doesn't load, or the tools don't resolve. Status and doctor read it (state dir). The gateway holds `<pid>.lock` while the note is true, so a note left by a gateway that died is ignored |
| `toolhost_serve.log` | service-mode stdout/stderr (beside config) |

For the global env the state dir is `~/.toolhost/` itself; for a
folder's private env it's `~/.toolhost/projects/<id>/`. A project folder
therefore stays free of credentials and runtime state — the only file it
may hold is a deliberately `init --shared`-created `toolhost.json`.

## Troubleshooting

| symptom | check |
|---|---|
| `env var X is unset or empty` | export it before `serve`/`status` — load fails closed |
| `backend X unreachable` | stderr line at boot/reload + `backend_error` audit; `toolhost status` shows it `down`. A stdio backend's error ends with the last 3 lines of its stderr (up to 2 KiB), e.g. `— stderr: fatal: GITHUB_TOKEN is not set` |
| `status` says no HTTP gateway is answering | a stdio gateway runs inside the client that spawned it — `status` can't see one; check the client's log, or run an HTTP gateway with `toolhost serve` or `toolhost install` |
| `skipped be__tool: ...` | name can't be safely namespaced — audited `backend_error` |
| `skipped be__tool: the gateway can't register it: ...` | the backend's tool definition is invalid — a missing input schema, an input schema that isn't a JSON object, an output schema that isn't JSON, or malformed `x-mcp-header` annotations. The server's other tools still serve; audited `backend_error`. Fix the definition or remove the tool |
| a backend that downloads through a proxy fails | proxy and CA variables aren't in the stdio baseline — name them in that backend's `env_allowlist`: `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE` |
| oauth backend fails | `toolhost status` shows `grant MISSING` → `toolhost mcp auth <name>` |
| `client is closing` after a denied call | go-sdk < v1.8.0 bug — upgrade; denied calls must not kill sessions |
| call hangs | impossible past `call_timeout` — check the audit for the `err` |
| service won't start | `toolhost_serve.log` (macOS) / `journalctl --user -u toolhost` (Linux) |

## Upgrade

`brew upgrade toolhost`, `go install ...@latest`, or rebuild from source
and restart the process / reinstall the service. Config format is
additive; `mode`/`call_timeout` default when absent. Releases are
`v0.0.x` patch bumps — breaking changes land only between minor series.

## Release trust chain

Tag `v0.0.x` and push — `.github/workflows/release.yml` does the rest. It
runs `go test` first, then GoReleaser builds the archives and
`checksums.txt` as a **draft** GitHub release. The Homebrew cask is written
to `dist/` and kept as a run artifact, not uploaded. CI signs
`checksums.txt` with cosign keyless (`checksums.txt.sigstore.json`) and
attests build provenance for every artifact. It then re-downloads the
assets and verifies them: `cosign verify-blob`, pinned to the release
workflow's certificate identity; every checksum against the signed file;
and `gh attestation verify` on each archive. Only then is the release
un-drafted. Only then, too, is the cask pushed to
`gettoolhost/homebrew-tap` — and only if the `TAP_GITHUB_TOKEN` secret is
set. Without it the step warns and the cask waits in the `homebrew-cask`
artifact. Nothing else is published: no container image, no MCP-registry
entry.

The signature and attestation are for consumers to verify:

```bash
gh attestation verify toolhost_darwin_arm64.tar.gz -R gettoolhost/toolhost-local
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp 'https://github.com/gettoolhost/toolhost-local/.github/workflows/release.yml@.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
```

OpenSSF Scorecard runs on every push to main and weekly.

`TAP_GITHUB_TOKEN` needs `contents: write` on `homebrew-tap`; the Actions
`GITHUB_TOKEN` can't write to another repo. Without the secret, push the
kept artifact by hand.
