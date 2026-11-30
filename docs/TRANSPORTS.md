# Transports

## Front door (clients → toolhost)

| mode | config | wire |
|---|---|---|
| stateless | `"mode": "stateless"` (default) | Streamable HTTP, no `Mcp-Session-Id` — every POST independent; modern clients can use `subscriptions/listen` for list changes |
| stateful | `"mode": "stateful"` | Legacy Streamable HTTP with held sessions for pushed `tools/list_changed` |
| stdio | `serve --stdio` | MCP over stdin/stdout; no bearer — the spawning process owns the pipe; stops when stdin closes or on SIGTERM/SIGINT |

- Stateless speaks the 2026-07-28 spec (SEP-2567 sessionless +
  `server/discover` negotiation). Older-protocol clients are served
  sessionlessly — same surface, no held session.
- 2026-07-28 clients can opt in to pushed `tools/list_changed` through
  `subscriptions/listen`. Older clients in stateless mode have no held
  session for push. The meta-tools provide a pull-based path in either case.
- Bearer auth gates `/mcp` and `/status` in both HTTP modes; `/healthz`
  needs no key. Before any of that, every route answers 403 to an `Origin`
  that isn't local and, on a loopback connection, to a `Host` that isn't
  local (DNS rebinding). `mode` changes need a restart.
- stdio needs no listen address, port or token: an entry from
  `toolhost attach <client> --stdio` spawns `toolhost serve --stdio` and
  owns the pipe.
- Each stdio client runs its own gateway process, and so its own copy of
  every stdio backend: three clients with four `npx` servers run twelve
  backends. Those gateways share one config, request queue and audit
  log, so an approval or `gateway__enable` in one client reaches the other
  clients' tool lists within about two seconds. One HTTP gateway
  (`toolhost serve` or `toolhost install`) runs each backend once for all
  clients.
- stdio: stdout is protocol-only, status lines go to stderr. Reloads
  still land — `list_changed` travels as a notification. The gateway
  stops when stdin closes and on SIGTERM or SIGINT.

## Upstream (toolhost → backends)

| `transport` | backend shape |
|---|---|
| `stdio` | local subprocess: `command`, `args`, `env` |
| `http` | Streamable HTTP MCP server (`streamable_http` accepted as alias) |
| `sse` | legacy HTTP+SSE server |

- Each backend's connect+discover handshake is bounded (30s), and the
  connects run in parallel: startup waits for the slowest backend, not the
  sum. Three backends that each take 2s answer the client's `initialize`
  in about 2s (it was 6.5s).
- A dead backend contributes zero tools — warned, audited, never silently
  callable.
- A stdio backend's last stderr lines (at most 3 lines, from at most
  2 KiB) are appended to a connect or session failure and recorded in the
  `backend_error` audit record:
  `backend "gh": connect: connection closed: calling "initialize": client is closing: EOF — stderr: fatal: GITHUB_TOKEN is not set`.
- `notifications/tools/list_changed` is honoured: the gateway re-reads
  that server's inventory and republishes. A new tool you approve goes
  live without a restart; a changed description reaches the client's
  `tools/list`; a schema change on an approved, pinned tool drops it as
  drifted straight away, with no reconnect.
- A failed upstream call reaches the agent as a tool result with
  `isError`, not a protocol error:
  `"c__slow" timed out after 300ms — the backend may still be working`,
  `"x__y" was cancelled`, or `"x__y" failed — backend "x": <error>`.
  The audit record keeps the raw error.
- `call_timeout` bounds every upstream call (global default `60s`,
  per-backend override, caller's tighter deadline wins).
- Transport-scoped context values never cross the gateway — deadline and
  cancellation propagate to upstream calls; nothing else does.

## Federation

A gateway is itself a Streamable HTTP server — attach it to another
gateway as a backend with `"passthrough": true`:

- Inner qualified names pass through unchanged: `cbm__search_graph`
  stays `cbm__search_graph` at any depth.
- The inner gateway's `gateway__*` meta-tools are dropped at the edge —
  the outer gateway has its own control plane. Legacy `toolhost__*`
  inner gateways are dropped too.
- Governance composes: the outer `approved` list still gates which
  federated tools go live.
