# RFP: mcp — the MCP protocol layer in one place, dual-era

> Generated: 2026-11-27
> Status: Approved (2026-11-27)
> Basis: organization ADR-030 (MCP 2026-07-28 — every server and client serves both eras, through one protocol module)

## 1. Problem Statement

Every nlink-jp MCP implementation — 32 servers, 3 clients (gem-agent, lagent, shell-agent-v2) and 2 Streamable HTTP relays (mcp-bridge, slack-mcp-extender) — speaks only the handshake-based era (the specification's **legacy**). The protocol layer is written on the standard library and copied from two server skeletons (the lookup one in two variants), so the same specification has been misread differently in different copies. On 2026-11-27 twelve lookup servers were found echoing whatever `protocolVersion` the client sent (fixed and released the same day). web-fetch names 2025-03-26, which requires accepting JSON-RPC batches, and answers a batch with a parse error.

MCP 2026-07-28 is the first revision that is not backward compatible on the wire. It removes the handshake and sessions and carries version and capabilities in each request's `_meta` (**modern**). Dual-era implementations interoperate with everything. A legacy-only client cannot use a modern-only server, and a modern-only client cannot use a legacy server. Every connection works today, but the relays rest on the peers' leniency in both directions. They do not send `MCP-Protocol-Version` upstream, which has been required since 2025-06-18. Toward the client, a connection through GitHub works only because Claude Code fell back to legacy after the modern error `-32020`, which the specification says not to do (ADR-030 §Context).

This module implements, once and on the standard library only, the protocol layer ADR-030 §2 defines: the server side and the client side, and the HTTP headers including `x-mcp-header` → `Mcp-Param-*`. It speaks the versions of §3 and carries none of the features of §4. It ships the probes used for the verification of §7. Its users are the developers of the organization's MCP servers, clients and relays. Its beneficiaries are the operators who connect to them from Claude Code, Codex, gem-agent and others. A misreading of the specification is then fixed by one release of this module and reaches the fleet through each consumer's next release, as with pathguard and toml (ADR-022, ADR-026).

## 2. Functional Specification

### Commands / API Surface

Go module `github.com/nlink-jp/mcp`. Package layout, type names and function names are decided in the design (architecture, detailed design). What follows lists **what the module holds**; the names are provisional.

#### (a) Common (root package)

- The version lists (§3): legacy 2025-11-25, 2025-06-18, 2024-11-05; modern 2026-07-28.
- Constants for the reserved `_meta` keys (`io.modelcontextprotocol/protocolVersion`, `…/clientCapabilities`, `…/clientInfo`, `…/serverInfo`).
- The JSON-RPC error type and the codes the specification allocates: the JSON-RPC standard codes (`-32700`, `-32600` to `-32603`) and the specification's own codes (`-32020` HeaderMismatch, `-32021` MissingRequiredClientCapability, `-32022` UnsupportedProtocolVersion), the latter with their defined meanings only. No new code goes in the legacy sub-range (`-32000` to `-32019`). Any code of the organization's own goes outside `-32768` to `-32000`.
- Building results that carry `resultType` (`complete`).

#### (b) Server side (stdio)

Two layers.

1. **Tool server**, used by the 32 servers. A server registers its name, version, `instructions` and tools (definition and handler), hands over its streams and runs. The module does the following.
   - stdio framing: one message per line, no embedded newlines, nothing on stdout that is not an MCP message.
   - Era selection: a client that opens with `initialize` puts the process in legacy. A request carrying `_meta` is served as modern, per request. The detailed design gives a table of what is answered to which request after which opening. It covers a first request with neither `_meta` nor `initialize`, modern `_meta` after `initialize`, a second `initialize`, `notifications/initialized`, and so on.
   - Versions: legacy is negotiated by the §3 rule (a requested version on the list is answered with itself, anything else with 2025-11-25). Modern validates each request's `_meta`. A version the server does not serve gets `UnsupportedProtocolVersionError` (with `data.supported` and `data.requested`). A request missing a required `_meta` field gets `-32602`.
   - `server/discover`: returns `supportedVersions`, `capabilities`, `instructions`, `_meta.serverInfo`, `ttlMs` and `cacheScope`.
   - Result shape: `resultType` on every result, and `serverInfo` in every result's `_meta`. `ttlMs` and `cacheScope` go on the results of `server/discover` and `tools/list`.
   - `tools/list` in a deterministic order.
   - `notifications/cancelled` intake. A cancelled call is signalled through its handler's context, and no further message is sent for that request.
   - `ping` is answered in legacy. The legacy specification requires a receiver to respond to `ping` (MUST), and none of the 13 servers of the server-skeleton family (data-toolbox-mcp and the rest) has a `ping` branch (read in the code on 2026-11-27). In modern, where `ping` was removed, it gets `-32601`.
   - Failure answers: a line that does not parse gets `-32700`. An array (batch) or a request with a `null` id gets `-32600`, and an unknown method gets `-32601`. An unknown notification is dropped.
   - A tool failure is a tool result (`isError`, structured content), not a JSON-RPC error. Each server keeps how it builds that content (`{code, message, details}`; knowledge "tool errors are structured JSON").
   - The handler receives the arguments, the request's `_meta` (pathguard/workdir reads `jp.nlink/work_dir` from it), and the era and version.
2. **Lower layer**, used by the relays (mcp-bridge, slack-mcp-extender, and mcp-bridge's `inspect`). It registers no tools and hands each request to the relay's handler. The module does the framing, era selection, `_meta` validation, and the answers to `initialize` and `server/discover`. The relay supplies the `capabilities`, `serverInfo` and `instructions` those answers carry, taken from the upstream. The condition is that a relay never writes `initialize` or `server/discover` itself (ADR-030 §6).

#### (c) Client side (stdio)

Used by the three clients and the relays' upstream face. The module holds the send and receive core.

- Opening: probe with `server/discover`, with the preferred modern version in `_meta`.
  - A `DiscoverResult` means modern: select a mutually supported version.
  - A recognized modern error (a code defined in `-32020` to `-32099`, notably `UnsupportedProtocolVersionError`) means modern: continue with a version from `supported`, and do not fall back.
  - Any other error, or no answer within the timeout, means legacy: fall back to `initialize` and `notifications/initialized`.
  - The fallback is not keyed to one code. The era found is kept for the life of the process (the specification's SHOULD).
- Request ids and matching answers to requests. In modern, `_meta` (version, `clientCapabilities`, `clientInfo`) is built for each request.
- `tools/list` and `tools/call`. An absent `resultType` reads as `complete`, and an unrecognized `resultType` is invalid.
- Deadlines are set **before** the write and cover both the write and the wait for the answer (knowledge "a synchronous write to a child's stdin is unbounded"). On expiry the consumer is given the means to release a stuck write. Killing and restarting the child stays the consumer's job.
- Cancellation: a way to send `notifications/cancelled`. Whether to send it is the consumer's decision (gem-agent and lagent currently decide not to; knowledge "the receiver may ignore a cancellation notice").
- Process launch, sandboxing, kill-and-respawn and how errors are shown stay in each client. The module takes a stream it can read and write lines on, nothing more.

#### (d) HTTP (the relays' upstream face)

Functions only. POST, reading SSE, the legacy `Mcp-Session-Id`, OAuth and TLS stay in each relay.

- Standard headers from the body: `MCP-Protocol-Version` (equal to the version in `_meta`), `Mcp-Method`, and `Mcp-Name` (`params.name` or `params.uri` of `tools/call`, `resources/read`, `prompts/get`).
- `x-mcp-header`: the tool schemas are remembered from the `tools/list` result, and each marked argument value of a `tools/call` is mirrored into `Mcp-Param-{Name}`.
  - The marks are checked: non-empty, an RFC 9110 token, no control characters, case-insensitively unique, integer/string/boolean only and never `number`, integers within the JavaScript safe range, reachable through `properties` keys only. A tool that fails is removed from the `tools/list` result, with the reason (a MUST for HTTP clients).
  - An absent or `null` value sends no header.
- Value encoding: per-type string forms (a string as-is, an integer in decimal, a boolean as `true`/`false`). A value not safely representable as a plain ASCII header value (non-ASCII, control characters, leading or trailing whitespace) is sent as `=?base64?{Base64}?=`, and so is a plain value that matches the sentinel pattern. The same rule applies to `Mcp-Name`.
- Classifying an answer: the body of a `400` holding a recognized modern error (a code defined in `-32020` to `-32099`) means modern. An empty or any other body means legacy. A `404` with `-32601` reads as the modern "no such method".
- Opening bodies: the probe, `initialize` and `notifications/initialized` bodies are built here, and their answers are read here, so a relay does not write `initialize` on HTTP either.
- Toward a legacy upstream, `MCP-Protocol-Version` with the negotiated version (required since 2025-06-18).

How a relay translates between eras — a client that opened in legacy through to a modern-only upstream, or the reverse — belongs to the relay's design and is outside this module. The condition is that a relay can write it from (b)-2, (c) and (d).

#### (e) Probes (ADR-030 §7)

- Three probe clients: legacy only, dual-era, modern only. Each launches a server executable, goes through the opening and `tools/list`, and reports what happened. No tool is called.
- Three probe servers: legacy, dual-era, modern only. Each records every line it receives and answers in its era.
- Expected outcomes come from the specification's compatibility matrix (`basic/versioning` §Compatibility Matrix, nine combinations).
- Two forms: a Go package used from each repository's tests, and commands run as `go run github.com/nlink-jp/mcp/cmd/<name>@<version>` (to measure real peers such as Claude Code). No distributed binaries, no Homebrew.

### Input / Output

- stdio: newline-delimited JSON-RPC 2.0. A line has a length cap, and the answer to an over-long line is defined (the value is set in the detailed design).
- HTTP: input is a JSON-RPC body and the remembered tool schemas. Output is a set of headers that fits `http.Header`, and a classification.
- Exchange with the consumer is in Go values. The module writes no logs of its own; when needed it logs to a logger the consumer passes, bound for stderr.

### Configuration

None. No config file, no environment variables. Server name, version, `instructions`, deadlines and probe waits are passed by the consumer in code.

### External Dependencies

None. Standard library only. The `go` directive is 1.23, matching the oldest consumer (mcp-bridge, `go 1.23.4`).

## 3. Design Decisions

- **Own code, standard library only.** ADR-030 §Alternatives: the official Go SDK brings third-party dependencies into the protocol layer, against the supply-chain rule. Every tool's protocol layer is standard-library-only today.
- **Only ADR-030 §2.** Tool definitions, schemas and handlers, response budgets, and the content of structured errors stay in each server. The work-dir judgement stays in pathguard (ADR-022). The module only hands the request's `_meta` to the handler.
- **The client holds the send/receive core (the operator's decision, 2026-11-27).** Opening, matching and deadlines are the module's. With helper functions only, the send-deadline defect would stay in three copies. Because no client writes `initialize` itself, ADR-030 §6's check holds as written.
- **HTTP: headers and classification functions only (the operator's decision, 2026-11-27).** This follows ADR-030 §2's wording. Taking POST, SSE, sessions and OAuth would go beyond §2 and need an ADR amendment first. The duplicate SSE reading in the two relays is not addressed by this RFP.
- **Two server layers.** A relay has no tools, yet ADR-030 §6 forbids it to write `initialize` and `server/discover`. A layer below tool registration that hands requests to the relay is therefore needed.
- **Versions.** ADR-030 §3. 2025-03-26 is not offered, because accepting batches is a MUST there. A later revision is added by a release of this module, after reading that revision's server-side requirements.
- **Probes ship with the module (the operator's decision, 2026-11-27)**, as a package and as `go run` commands. Every consumer's migration is checked against the same six probes, and real peers are re-measured with the same tools (ADR-030 §7).
- **Name `nlink-jp/mcp` (the operator's decision, 2026-11-27).** Imported from a lookup server's `internal/mcp` (package name `mcp`) under an alias. The package layout is decided in the design.
- **Complements** pathguard (which reads `work_dir` from `_meta`). toml is not used (the module has no configuration).

### Out of Scope

- ADR-030 §4: Roots, Sampling, Logging (`notifications/message`, `logLevel`; a server emits no `notifications/message`), `subscriptions/listen`, the Tasks extension, multi round-trip requests (`input_required`). The client treats `input_required` as an unrecognized result type.
- Serving resources and prompts. No organization server implements them (read in the code). `ttlMs` and `cacheScope` go only on `server/discover` and `tools/list`. If one is needed, it comes as a design change (ADR-030 §4, last sentence).
- The HTTP server side (header–body validation). No organization MCP server listens on Streamable HTTP.
- HTTP transfer itself (POST, SSE, `Mcp-Session-Id`, OAuth, TLS). The policy for translating eras inside a relay. The old HTTP+SSE transport (2024-11-05).
- JSON-RPC batches. Progress notifications (`notifications/progress`): no server emits them and no client asks for them.
- Process launch, sandboxing, kill-and-respawn.
- Migrating each repository. Each does that as its own work (ADR-025; see "Dependencies" below).

## 4. Development Plan

### Phase 1: Design

Once this RFP is approved, three documents are written in `_wip/mcp/docs/{ja,en}/` (ADR-029).

- **Architecture**: the package layout and data flow; which component carries each RFP item (2(a)–(e)); each component's contract (the facts it returns and what it does not); what is out of scope; the non-obvious decisions with alternatives (server concurrency, `tools/list` order, defaults for `ttlMs` and `cacheScope`, how a stuck write is released on expiry).
- **Detailed design**: per component, inputs, outputs, procedure, bounds (line length, waits), error and hostile-input handling; the era-selection table (opening × following request); the test design and what decides each test's expected result (a section of the specification, the compatibility matrix, a knowledge entry).
- **Development plan**: the order of work and each step's completion criteria.

One independent pass checks, with fixed questions, that the design covers every item of this RFP and nothing beyond it, and that each component's bounds, failures and test oracles are decided (ADR-029 §2, §4). No code before the operator approves the design.

### Phase 2: Core

- Common (2(a)), the tool server (2(b)-1), the client side (2(c)), with tests.
- Draft completion criteria (fixed in the design): unit tests, without the probes, check every row of the era-selection table and the version rule (each version, unknown, empty, malformed params) table-driven. The client does not stall on a server that stops reading its stdin.

### Phase 3: Features

- The server lower layer (2(b)-2), the HTTP functions (2(d)), the probes (2(e)).
- The module's own server and client are checked against the six probes, in every applicable combination of the nine.
- `x-mcp-header` validation and encoding are checked against the specification's example table (`streamable-http` §Value Encoding) and each constraint.

### Phase 4: Release

- README, README.ja, CHANGELOG, AGENTS.md. A reference document naming every exported name (`docs/{en,ja}/reference`; as in toml, a test fails on an exported name without a section).
- One independent pass before release and one over the fix diff (ADR-029 §4).
- v0.1.0 in lib-series. While at v0.x the API may change until it settles across consumers (as ADR-026 §4).

### Dependencies (not phases of this RFP — ADR-025)

Each of these is done by its own repository as its own work, on top of this module's v0.1.0, in ADR-030 §5's order, carried by an issue on each repository:

- Migrating mcp-bridge and slack-mcp-extender (each decides its era-translation policy in its own design).
- Migrating gem-agent, lagent, shell-agent-v2. *(Note 2026-11-27: shell-agent-v2 was archived instead of migrated; organization ADR-030 §5 is amended accordingly.)*
- Migrating the 32 servers (the two lookup families first). web-fetch's claim of 2025-03-26 goes away in its migration.
- Adding ADR-030 §6's check to `check-org.sh` in `.github`.
- Re-measuring real peers (ADR-030 §7: before the relays migrate, and before the first server migration).

## 5. Required API Scopes / Permissions

None. The module touches no network, credentials or files (the HTTP part only builds headers and classifies bodies; the consumer does the transfer). The probe commands launch the server executable they are given and write their record to the place they are given (or stderr).

## 6. Series Placement

Series: lib-series
Reason: a shared library imported by the organization's Go tools, placed with pathguard and toml (ADR-030 §2).

## 7. External Platform Constraints

- **The specification moves.** The targets are MCP 2026-07-28 and the legacy 2025-11-25, 2025-06-18, 2024-11-05. The primary source is `docs/specification/<version>/` in `modelcontextprotocol/modelcontextprotocol`; this RFP read it as of 2026-11-24 (commit 2bbace5). The design pins the revision it reads.
- **Peers are more lenient or stricter than the specification.** Being dual-era is a MAY for clients, and the specification does not say how long the fallback lasts. A peer's era is decided by measurement (ADR-030 §Context's table; Codex and the Claude desktop chat are unmeasured).
- **HTTP upstreams.** GitHub already marks `owner` and `repo` with `x-mcp-header` and answers a modern request without headers with `-32020` (measured 2026-11-27).

---

## Discussion Log

- 2026-11-27, starting point: organization ADR-030 put the protocol layer in a new lib-series module. This RFP's scope is limited to ADR-030 §2 (server side, client side, HTTP headers and `x-mcp-header`), §3 (versions), §4 (what is not adopted) and §7 (probe-based verification).
- Name: `nlink-jp/mcp` (recommended) against `nlink-jp/mcpwire`. The operator chose `nlink-jp/mcp`. The overlap with the lookup servers' `internal/mcp` is handled by an import alias.
- Client scope: "the send/receive core" (recommended) against "helper functions only". The operator chose the former. With the latter, the send-deadline defect (a defect shape already in knowledge) would remain in three copies, and ADR-030 §6's "does not handle `initialize` itself" would blur.
- HTTP scope: "headers and classification functions only" (recommended) against "the whole HTTP transfer". The operator chose the former. The latter goes beyond ADR-030 §2 and needs an ADR amendment first.
- Probe form: "package + `go run` commands" (recommended) against "package only". The operator chose the former. Measuring real peers (Claude Code and others) needs an executable they can launch.
- Found while reading. A relay has no tools, so the server side needs a layer below tool registration (2(b)-2). HTTP clients have a MUST to drop tools whose `x-mcp-header` marks are invalid from `tools/list` (2(d)). None of the 13 server-skeleton servers answers legacy `ping` (2(b)-1). No organization server implements resources or prompts (out of scope).
