# Architecture

Ports and adapters. Solid arrows show runtime flow; dashed arrows show code dependencies toward `internal/core`.

```mermaid
flowchart LR
  subgraph Driving
    client["MCP client"] --> frontdoor["frontdoor /mcp<br/>bearer"]
    cli["CLI"] --> app["app"]
  end
  subgraph Core
    resolve["core.Resolve"]
    ports["Upstream / AuditSink"]
  end
  subgraph Driven
    upstream["upstream<br/>stdio / http / sse"]
    audit["audit<br/>JSONL"]
    config["config<br/>toolhost.json"]
  end
  app -->|Resolution| frontdoor
  frontdoor -->|registered call| upstream
  frontdoor -->|record result| audit
  app --> config
  config --> app
  app --> resolve
  frontdoor -.-> ports
  upstream -.-> ports
  audit -.-> ports
```

## Governance

```mermaid
flowchart LR
  discover["Discovered<br/>upstream inventory"] --> approve["Approved<br/>human policy"] --> enable["Enabled<br/>live allowlist"]
  approve --> resolve["core.Resolve"]
  enable --> resolve
  discover --> resolve
  resolve --> surface["Visible and callable"]
  meta["gateway__*<br/>agent control"] --> config["toolhost.json<br/>enabled"] & state["toolhost_requests.json<br/>requests"]
  human["toolhost approve<br/>human CLI"] --> config
  config --> approve
  config --> enable
  config --> reload["Reload"] --> surface
```

- `gateway__discover` reads the catalog; `enable` and `disable` write config; `request` files petitions (tools or proposed servers); `call` dispatches through the live set. Live status is `GET /status`, an admin endpoint, not a tool.
- An absent `enabled` list exposes every approved tool. An explicit empty list exposes none. `Reload` updates the resolved surface; modern subscribers and legacy stateful sessions receive `tools/list_changed`.
- A tool whose definition changed under the same upstream is replaced on the next resolve, not left stale; an upstream's `notifications/tools/list_changed` makes the gateway re-read that server's inventory and republish.

## Governed call

```mermaid
flowchart LR
  request["Request"] --> local["Origin + Host check"] --> bearer["Bearer check"] --> dispatch["Registered dispatch<br/>closure"] --> call["upstream.Call<br/>deadline + cancel<br/>no ctx values"] --> audit["Audit record"] --> response["Response"]
  local -->|foreign| forbidden["403"]
  bearer -->|denied| failure["auth_failed audit"]
```

- Every HTTP route first refuses, with 403, an `Origin` that isn't a loopback origin and, on a loopback connection, a `Host` that isn't loopback (DNS rebinding). Clients that aren't browsers send no `Origin`.
- The front door registers only `core.Resolve` output. Each handler closes over its upstream and original tool name; an invisible tool has no handler.
- `upstream.Call` detaches request context values while preserving deadline and cancellation, then applies `call_timeout` (default `60s`, per-backend override). A call that fails comes back to the agent as a tool result with `isError` — a timeout, a cancellation, or the backend's own error, in plain words — and the audit record keeps the raw error.

## Packages

| Path | Role |
|---|---|
| `internal/core` | Domain model, `Upstream` and `AuditSink` ports, sole visibility resolver. |
| `internal/namespace` | `backend__tool` grammar. |
| `internal/frontdoor` | Bearer-gated HTTP or stdio MCP surface, dispatch closures, meta-tools, reload. |
| `internal/app` | CLI use cases, backend orchestration, config watch. |
| `internal/upstream` | MCP client sessions over stdio, Streamable HTTP, or SSE. |
| `internal/config` | JSON load, validation, atomic saves, approval and enablement. |
| `internal/oauth` | Upstream OAuth handlers and grant store. |
| `internal/audit` | JSONL `AuditSink`. |
| `cmd/toolhost` | CLI flags and command dispatch. |

## Decisions that are load-bearing

- **MCP types in the core:** `*mcp.Tool`, `json.RawMessage`, and `*mcp.CallToolResult` are the gateway's domain vocabulary; translation would duplicate the protocol model.
- **One resolver:** `core.Resolve` intersects discovery, approval, and enablement; registering only its output makes invisible tools uncallable. A fourth input — `approved_schemas` pins — drops approved tools whose live schema drifted from the contract reviewed. A tool the MCP SDK can't register (no input schema, an input schema that isn't a JSON object, an output schema that isn't JSON, malformed `x-mcp-header` annotations) is skipped with a reason; that server's other tools still serve.
- **`__` namespacing:** `backend__tool` fits MCP client tool-name constraints; `::`, `.`, and `/` do not.
- **File-backed policy:** `approved` and `enabled` live in `toolhost.json` (the human's decisions); `requested` lives in `toolhost_requests.json` in the env's state dir (runtime data — a committed config stays clean). Atomic saves and a ~1.5s watcher let `Reload` swap the live surface without a database. Writers lock each file (locks live in `~/.toolhost/locks/`, keyed by the file's real path, so a symlinked spelling shares the lock), and a save from a stale read is refused rather than undoing a newer change.
- **Stateless default:** independent Streamable HTTP requests need no `Mcp-Session-Id`; 2026-07-28 clients can subscribe to list changes, while stateful mode serves older clients that need held sessions.
- **Context boundary:** only deadline and cancellation cross into upstream calls; downstream protocol-version values could break a legacy upstream.
- **Persistent meta-tools:** the five `gateway__*` verbs sit outside the resolved set, so reload cannot remove the agent control plane.
- **Bounded calls:** `call_timeout` defaults to `60s`, permits a per-backend override, and never widens a caller's earlier deadline.
- **Stdio front door:** `serve --stdio` reuses the governed surface for spawn-only clients; the owning process replaces bearer authentication.
- **User service:** `install` uses launchd or systemd user units; it needs neither root nor a separate daemon.
- **Ambiguity denies:** bad names skip, duplicate qualified names error, and unreachable backends contribute zero tools. A resolve that fails serves no upstream tools until one succeeds; the five verbs stay, and `status`, `doctor` and GET /status say why and since when.
- **Reconnecting pool:** dead or unreachable backends retry on exponential backoff (2s→5m, jittered) without holding the live-set lock during dials; session-death signals carry upstream identity so stale sessions can't kill their replacements, and a config change mid-dial closes the stale result unclaimed.
- **Separated auth:** downstream uses one constant-time-checked bearer token; upstream auth is per backend, with OAuth grants stored outside config.
- **Secret references:** `env:NAME` stays literal in saved config and resolves at the boundary; missing or empty variables fail closed.
- **Least-privilege env:** stdio backends get a baseline + explicitly named vars (`env`, `env_allowlist`); `env_inherit` is the opt-out — a subprocess never sees the gateway's whole environment by default.

## Deliberately absent

An OAuth authorization server of our own, per-principal upstream credentials, tenancy, policy beyond the approve-list, rate limiting, config generations, console, portal, Postgres. Add them when a real need appears.
