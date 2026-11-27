# Architecture: mcp

> Date: 2026-11-27
> Status: Approved (2026-11-27, decisions 13 and 14 included)
> Requirements: [mcp-rfp.md](mcp-rfp.md) (approved 2026-11-27). Basis: organization ADR-030
> Specification read: `modelcontextprotocol/modelcontextprotocol` at commit 2bbace5 (2026-11-24),
> `docs/specification/2026-07-28/` and `docs/specification/2025-11-25/`. Pinned to that revision from here on

## 1. Overview

The module `github.com/nlink-jp/mcp` has six packages. All use only the standard library and build with `go 1.23`.

| Package | RFP items it carries | Used by |
|---|---|---|
| `mcp` (root) | 2(a) common | every other package, consumers |
| `mcp/wire` | framing for 2(b) and 2(c) (one message per line, line-length cap) | `server`, `client`, relays (the framing of 2(b)-2) |
| `mcp/server` | 2(b)-1 tool server, 2(b)-2 lower layer | 32 servers, 2 relays |
| `mcp/client` | 2(c) client | gem-agent, lagent, mcp-bridge's `inspect` |
| `mcp/httpwire` | 2(d) HTTP | mcp-bridge, slack-mcp-extender (`server` also uses it to check x-mcp-header marks) |
| `mcp/probe` and `cmd/mcpprobe` | 2(e) probes | every repository's tests, measuring real peers |

```mermaid
flowchart LR
  subgraph consumer_server[Server]
    tools[tools and handlers]
  end
  subgraph consumer_client[Client]
    spawn[launch, sandbox, kill]
  end
  subgraph relay[Relay]
    httpio[POST, SSE, OAuth]
  end
  tools --> S[server.ToolServer]
  S --> F[server.Frontend]
  F --> W[wire]
  spawn --> C[client.Client]
  C --> LC[client.LineConn]
  LC --> W
  httpio --> H[httpwire.Tracker / Classify]
  relay -. client face .-> F
  relay -. inspect .-> C
  S -. mark check .-> H
  P[probe - uses no other package of the module]
```

Data flow:

- **Server**: the consumer hands stdin and stdout to `ToolServer`. `ToolServer` reads one line at a time with `wire` and passes it through `Frontend`. `Frontend` decides the era and answers what is its own to answer (`initialize`, `server/discover`, `ping`, malformed requests). It hands the rest back to `ToolServer`, which answers `tools/list`, passes `tools/call` to the handler, and writes the result in the shape of the request's era.
- **Client**: the consumer launches the child process and hands its stdin, its stdout and a kill function to `LineConn`. `client.Open` probes and falls back to legacy when needed. After that, `ListTools` and `CallTool` write requests and match the answers.
- **Relay**: the relay reads and writes the client-side lines with `wire` (the cap and the handling of over-long lines are the module's) and forwards them as it does today. For each POST upstream it takes the headers from `httpwire.Tracker`. Every upstream answer goes through `Tracker`, which remembers the negotiated version and the tool schemas, and drops tools with invalid marks. A non-2xx answer is classified by `httpwire.Classify`. A request the relay answers itself (slack-mcp-extender's added tools) is read with `server.Inspect` and shaped for its era with `server.ShapeResult`.

## 2. Components and contracts

### 2.1 `mcp` (root)

**Holds**: the version lists (legacy `2025-11-25`, `2025-06-18`, `2024-11-05`; modern `2026-07-28`), `Era` (Legacy, Modern), constants for the reserved `_meta` keys, `Implementation{Name, Version}`, the JSON-RPC error type `*Error{Code, Message, Data}` with code constants, and `IsModernErrorCode`, which says whether a code is a recognized modern error.

**Contract**: constants and small types only; no I/O, no state. `IsModernErrorCode` is true only for the codes 2026-07-28 defines: `-32020`, `-32021`, `-32022`. Other codes in `-32020` to `-32099` are not recognized: the specification forbids emitting undefined codes, so receiving one is no sign of a modern server.

**Does not hold**: 2025-03-26 (ADR-030 §3). No constants for organization-specific codes; if one is ever needed, it goes outside `-32768` to `-32000`.

### 2.2 `wire`

**Holds**: a capped line reader (`Reader`) and a writer that writes each line in one call (`Writer`, serialized). It is exported so that relays get the framing of RFP 2(b)-2 from the module.

**Contract**: `Reader.Next()` returns one line up to the newline. A line over the cap is read through to its newline and discarded, reported as too long, and reading continues with the next line (the client's reading ends at an over-long line instead; detailed design §3.1). Empty lines are skipped. `Writer.Write(msg)` compacts the JSON, adds a newline and writes it with one `Write`. Safe for concurrent use.

**Does not hold**: any meaning of the JSON; deadlines (the caller holds them).

### 2.3 `server`

Two layers.

**`Frontend` (lower layer, RFP 2(b)-2)**

- `Inspect(line) Incoming` — a pure, stateless function. It reads one line and returns the kind (request, notification, response, invalid), `id`, `method`, `params`, `_meta`, era, version, and, when invalid, the JSON-RPC error to return (code and message).
- `Frontend.Route(in) (out, reply, mine)` — the state machine implementing the era-selection table (design §3.3). It remembers whether the process received `initialize`. It writes its own `reply` for `initialize`, `server/discover`, `ping`, notifications, and era or version errors. Everything else goes back to the caller with `mine=true`; a modern request handed back has passed the version check.
- `ShapeResult(in, info, result)` — puts a result the caller built into the shape of the request's era: for modern, it adds `resultType` and `_meta.serverInfo`.
- The `capabilities`, `serverInfo` and `instructions` those answers carry come from the caller in `Info`. A relay that learns them only after opening its upstream replaces them with `SetInfo` (used from the next answer on).

**`ToolServer` (RFP 2(b)-1)**

- `New(info, opts)`, `AddTool(tool, handler) error`, `Serve(ctx, in, out) error`.
- On top of `Frontend`, it holds the tool list (registration order), `tools/list`, `tools/call`, cancellation, the number of workers, and the shutdown procedure.
- A handler is `func(ctx, *Request) (*Result, error)`. `Request` carries the arguments, the request's whole `_meta`, the era and the version.
  - A tool failure is returned as `Result{IsError: true}`.
  - An `error` is for the server's own internal failures only, and becomes `-32603`.
  - A handler panic is caught by the module and also becomes `-32603`.
- On `notifications/cancelled`, a call not yet started is removed from the queue, and a running call has its handler context cancelled. Nothing is written for that request in either case.

**Does not hold**: checking arguments against the schema (each server's strict-args tests do), response size budgets, the content of `{code, message, details}`, the work-directory judgement (pathguard), resources and prompts, log notifications.

### 2.4 `client`

- `Conn` — sends and receives one message at a time: `Send(ctx, msg) error`, `Recv() ([]byte, error)`, `Close() error`.
- `NewLineConn(r, w, abort, opts)` — the stdio `Conn`. `Send` sets its deadline **before** the write. On expiry it calls the consumer's `abort` (the child's kill) to release the stuck write, and returns `ErrNotSent`.
- `Open(ctx, conn, opts) (*Client, error)` — the probe (`server/discover`), selection of the modern version, and the fallback to legacy (`initialize` and `notifications/initialized`). The era found is kept for the life of that `Client`, which is the life of that process.
- `Client.ListTools`, `Client.CallTool` — request ids, building `_meta`, matching answers, reading `resultType`, pagination bounds.
- `Client.Done()`, `Client.Err()` — that reading has ended (the peer exited, an over-long line) and why.
- Requests from the peer: in legacy (or while the era is not yet known), `ping` is answered with `{}` (legacy Ping: either side may send it and the receiver MUST respond), and anything else is refused with `-32601`. Both are written from a separate goroutine with a deadline. In modern, nothing is written; the request is dropped (stdio: the client MUST NOT write responses).

**Does not hold**: process launch, sandboxing, kill-and-respawn (`abort` is the consumer's function), how errors are shown, interpreting tool result content (blocks are returned as they are), result caching, killing after a cancellation.

### 2.5 `httpwire`

- `EncodeValue` (the Base64 sentinel rule) and `ParamValue` (per-type string forms).
- `ValidateMarks(inputSchema) ([]Mark, error)` — checks `x-mcp-header` marks; returns where each mark is (its chain of `properties`) and its header name.
- `RequestHeaders(body, legacyVersion, schemas)` — the standard headers and `Mcp-Param-*` from the body.
- `Tracker` — the state of a relay's upstream face. It remembers the `id` and `method` of each outgoing request. From the answers it remembers the version in the `initialize` result and the tool marks in `tools/list` results, and it drops tools with invalid marks from `tools/list` results. `Outgoing(body) (http.Header, error)`, `Incoming(body) ([]byte, []Rejection, error)`.
- `Classify(id, status, contentType, body) Outcome` — sorts an upstream HTTP answer into "deliver as is", "accepted only (202)", "read the SSE stream" and "deliver a synthesized failure". The last builds a JSON-RPC error that is not a recognized modern error, so that a dual-era client falls back to legacy.

**Does not hold**: the transfer itself (POST, reading SSE, `Mcp-Session-Id`, OAuth, TLS, retries), server-side header validation, era translation.

### 2.6 `probe` and `cmd/mcpprobe`

- Three probe servers (Legacy, Dual, ModernOnly) and three probe clients (LegacyOnly, Dual, ModernOnly).
  - A server records every line it receives and writes, as JSON Lines (to the given place, else stderr).
  - A client goes through the opening and `tools/list` and reports the steps.
- `Expect(clientKind, serverKind)` — the expected outcome, taken from the specification's compatibility matrix.
- `cmd/mcpprobe server -era …` and `cmd/mcpprobe client -era … -- <command>` (used with `go run`).

**Contract**: the probes use no code of `server`, `client` or `httpwire`; they are written straight from the specification text, version strings included. Otherwise the module would be checking itself (§4 decision 7).

**Does not hold**: calling tools (there is one tool, `probe_echo`, called only when a consumer's test wants to), HTTP probes.

## 3. Out of scope

As RFP §3 Out of Scope. The design adds the following.

- Era translation in a relay. It can be written by combining `Frontend`, `client` and `httpwire`, but how to combine them belongs to the relay's design.
- Client-side result caching (`ttlMs` is only returned as a value), and keeping the era across restarts (a MAY in the specification).
- JSON-RPC batches are neither sent nor read (RFP Out of Scope). The server answers an array with `-32600`; the client drops an array line as unreadable.
- A deadline on the server's writes to stdout. No reference requires one (the knowledge entry is about a client writing to a child).
- `tools/list` and a retry after an HTTP `HeaderMismatch` (a SHOULD). That belongs to the relay.

## 4. Non-obvious decisions

| # | Decision | Chosen | Alternatives and why not |
|---|---|---|---|
| 1 | Server concurrency | One goroutine keeps reading without stopping. Only `tools/call` is queued; one worker by default. When the queue is full, that `tools/call` gets `-32603` "server busy" (reading never stops, so `ping` and cancellations are still read) | **All serial** (today's skeleton): `notifications/cancelled` cannot be read while a call runs. **Concurrent by default**: brings data races into handlers written for serial use (DuckDB workspaces, job managers). Each server chooses whether to go concurrent |
| 2 | How a modern request is recognized | Modern when `_meta` holds any modern request key (`protocolVersion`, `clientCapabilities`, `clientInfo`, `logLevel`); a missing required key is `-32602` | **By `protocolVersion` alone**: a broken modern request carrying only `clientCapabilities` would pass as legacy |
| 3 | A request without `_meta` before `initialize` | `-32602` (only `ping` is answered) | **Let it through leniently as legacy** (today's skeleton): the legacy specification makes initialization the first interaction (MUST), and the modern one asks `-32602` for a request missing `_meta`. Either reading gives a single error |
| 4 | Shape of legacy results | Legacy requests get today's shape (no `resultType`, `ttlMs` or `serverInfo`) | **One shape for both eras**: harmless, but what legacy clients see would change and every server's existing tests would have to be rewritten at once |
| 5 | What `supportedVersions` and `UnsupportedProtocolVersionError.data.supported` list | Modern versions only | **Legacy versions too** (as in one of the specification's examples): a modern request has no way to pick a legacy version; listing them invites a wrong retry |
| 6 | Defaults of `ttlMs` and `cacheScope` | 300000 (5 minutes), `private`; a server can change them | **`public`**: reads as permission for a shared relay to mix answers across users, and some servers' tool lists depend on configuration (tools shown only when a key is set). The default is the one that costs nothing when wrong. **A long TTL**: a client keeping it across restarts misses the new tools of an upgrade |
| 7 | How the probes are built | Straight from the specification text, without the module's code | **Build the dual-era probe on the module's `client`**: less code, but in "module server × module client" the same misreading cancels out and disappears |
| 8 | Releasing a stuck write | The consumer hands `abort` (the kill) to `LineConn`; the module calls it on expiry | **The module closes stdin**: closing does not release a stuck `Write`; it returns with EPIPE when the read end closes (knowledge). **No `abort`**: the writing goroutine and its lock outlive the deadline |
| 9 | The legacy version the peer answers | Any string is accepted and remembered (it feeds the HTTP header); an unknown one is logged once to the consumer's logger. **A deliberate deviation from the legacy SHOULD (disconnect)** | **Disconnect on an unknown version** (the SHOULD): breaks connections that work today, such as web-fetch, which names 2025-03-26, as soon as the clients migrate (in ADR-030 §5 clients migrate before servers) |
| 10 | How HTTP failures reach the client | A JSON-RPC error body is delivered as is; anything else (empty, HTML) becomes a synthesized `-32603` | **Map HTTP status codes to JSON-RPC codes**: leaves room for confusion with modern codes, and the specification says synthesized errors must not be mistaken for the peer's |
| 11 | Order of `tools/list` | Registration order | **By name**: changes the order servers present today (e.g. `get_usage` first) and their existing listing tests; both are deterministic |
| 12 | Default line cap | 16 MiB for server and client; consumers can change it | Today's caps range from 1 MiB to 16 MiB (web-fetch 16 MiB, gem-agent 10 MiB, mcp-bridge 8 MiB, the skeleton 1 MiB). No server gets stricter by migrating |
| 13 | Where the opening bodies (probe, `initialize`, `notifications/initialized`) are built | In `client`. On HTTP too: `client` runs over a `Conn` on top of the relay's HTTP (mcp-bridge's `inspect`). `httpwire` builds none. **A change of placement from RFP 2(d)'s wording (opening bodies in `httpwire`); needs the operator's approval** | **Build them in `httpwire` as well**: the same bodies and the same fallback rule in two places, which is exactly the copying ADR-030 sets out to end. The forwarding relays (mcp-bridge, slack-mcp-extender) never build opening bodies themselves; they pass on what the client sent, so a copy in `httpwire` would have no user |
| 14 | What `AddTool` checks | The name (the Tool Names SHOULD applied as a must), duplicates, the shape of `inputSchema`, and the `x-mcp-header` marks. **Input checks the RFP does not name; needs the operator's approval** | **No checks**: a server of ours that ships a tool HTTP clients would drop (invalid marks) or a colliding name would go unnoticed by its migration tests |
| 15 | Deliberate SHOULD deviations | `CancelNotice` defaults to false, against the Cancellation SHOULD (cancel a timed-out request); the consumer decides (RFP 2(c)). `Open` never cancels `initialize` (legacy: MUST NOT be cancelled) | **Send by default**: gem-agent and lagent decided not to send it; the kill follows at once, leaving even a cooperating server no time to act (knowledge) |

## 5. Mapping to the RFP

| RFP | Component |
|---|---|
| 2(a) versions, `_meta` keys, error codes, `resultType` | `mcp`, `server.ShapeResult` |
| 2(b)-1 and 2(b)-2 framing | `wire` |
| 2(b)-1 era selection, versions, `server/discover`, `ping`, failure answers | `server.Frontend` |
| 2(b)-1 result shape, `tools/list` order, cancellation, what the handler receives, tool failures | `server.ToolServer` |
| 2(b)-2 lower layer | `server.Inspect`, `Frontend`, `ShapeResult` |
| 2(c) opening, matching, `resultType`, cancellation | `client.Client` |
| 2(c) deadlines and releasing a stuck write | `client.LineConn` |
| 2(d) standard headers, `x-mcp-header`, encoding | `httpwire.RequestHeaders`, `ValidateMarks`, `EncodeValue`, `ParamValue` |
| 2(d) classifying answers, legacy version header | `httpwire.Classify`, `Tracker` |
| 2(d) opening bodies | `client` (decision 13; `inspect` runs `client` over an HTTP `Conn`) |
| 2(e) probes | `probe`, `cmd/mcpprobe` |
| Input/Output (caps, logging) | `wire`, each `Options.Logger` |
| External Dependencies (standard library, `go 1.23`) | `go.mod`, the check in `make` (development plan) |

Every component carries an RFP item, and nothing outside the RFP is held (§3).
