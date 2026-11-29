# Moving the in-house MCP servers onto nlink-jp/mcp — the common policy

| Field | Value |
|---|---|
| Status | Approved (2026-11-27); carried out — all 32 servers moved (2026-11-28). The layers it kept in each server (the adapting layer, the decoder, the error type, the job managers) then moved into nlink-jp/mcptool (organization ADR-031; mcptool's `docs/en/migration.md`, carried out 2026-11-29). A new server is built on mcptool, not by this document |
| Covers | The 32 in-house stdio MCP servers (organization ADR-030 §5, step 4) |
| Requires | nlink-jp/mcp v0.3.0 (the amended meaning of EOF; detailed design §3.5) |
| Oracles | Organization ADR-030, this document, each repository's ADR |

This is a document of nlink-jp/mcp: guidance for the module's consumers. Each server moves as its own work,
following it (organization ADR-025 §6: an organization decision is carried out inside each project, one at a time).

- Each repository's ADR cites this document and writes down only what is particular to it.
- When a server's work needs a decision this document does not cover, the server does not make it. It opens an
  issue on nlink-jp/mcp (ADR-025 §2); the document is amended as nlink-jp/mcp's own work; then the server's work
  resumes.
- What another repository has to provide (the organization ADR amendment of §9 and the like) is written as an issue
  on that repository, never as a phase of any server's plan.

## 1. Families

The 32 servers are three families, each copied from one hand-written protocol layer (survey of 2026-11-27).

| Family | Repositories | Public shape today | Reference |
|---|---|---|---|
| A: lookup, first line | abuse, asn, cert, doh, icloud-relay, mac, malware, rdns, tor-exit, urlscan, vpn, whois | `internal/mcp.Serve(…)` (four argument shapes); `toolsList()` and `toolsCall(…)` (five take a ctx; cert, doh, malware, rdns, urlscan, vpn and whois do not) | asn-lookup |
| B: lookup, second line | cve, gti, opencti, otx, shodan, brave-search, web-fetch | `internal/mcp.Server{…}.Serve`, `toolDefinitions()` and `callTool` (otx, brave and web-fetch answer `get_usage` inside `callTool`); brave and web-fetch `mcp.New(version, tools…)` | shodan-lookup |
| C: mcpserver | pcap-analyzer-mcp, ask-gemini-mcp, ask-llm-mcp, bigquery-mcp, chrome-pilot-mcp, data-toolbox-mcp, report-studio-mcp, splunk-mcp, video-studio-mcp, voice-studio-mcp, gem-scribe, image-forge, voice-scribe | `mcpserver.New(name, version, *transport.StdioTransport, logger)`, `RegisterTool`, `Serve`; some add `Tools`, `Call`, `SetInstructions`, `RequestMeta`, `RawResult`. gem-scribe, image-forge and voice-scribe keep them under `internal/mcp/{mcpserver,transport,jsonrpc}` | data-toolbox-mcp |

## 2. The shape seen from outside does not change

The callers (`internal/app`, `cmd`) and the tool implementations do not change. Only the inside of the protocol
layer becomes a `server.ToolServer`. No public name is removed; adding one for tests is fine (§6).

- **Families A and B**: `Serve` / `Server` / `New` keep their names and arguments. Inside `Serve`:
  1. build a `ToolServer` with `server.New` (one per call of `Serve`, so a test may call it twice);
  2. pass today's list of tool definitions to `AddTool` in order;
  3. hand the streams to `ToolServer.Serve`.

  Each tool's handler calls the part of today's `tools/call` handling **from dispatching by name to wrapping the
  result**: `toolsCall` in family A, `callTool` in family B. That part includes the handling of `get_usage` and the
  wrapping by `toolText`, `capStrings` and `rawText`.

  - The params it is given are `{name, arguments, _meta}`, built from `req.Name`, `req.Arguments` and `req.Meta`.
  - A repository that reads `_meta` from the ctx, as opencti does, gets it by the same path as today.
  - The result it returns is copied into a `server.Result`. The paths that return a JSON-RPC error (params that do
    not parse, an unknown tool) are never reached: the module refuses those first.

  The hand-written `request`, `response`, `rpcError`, `handle`, `initializeResult`, `negotiateProtocolVersion` and
  the read/write loop go.
- **Family C**: the `mcpserver` package is rewritten as a thin layer over the module.
  - `transport.NewStdioTransport(in, out)` stays, as the holder of the two streams; the callers keep passing today's
    in and their dup'ed out. Its `bufio.Scanner` and its read and write code go.
  - `RegisterTool` appends to a registration table. `Serve` calls `AddTool` in registration order and then
    `ToolServer.Serve(ctx, t.In, t.Out)`.
  - An existing `Tools()` or `Call()` reads the registration table. A repository without them adds them if its tests
    need them.
  - `RequestMeta(ctx)` stays: the handler's entry puts `req.Meta` into the ctx (`WithRequestMeta` stays too).
  - `RawResult` and `ContentBlock` are rebuilt as `[]json.RawMessage`. Any other value is `json.Marshal`led into one
    text block, as today.
  - `SetInstructions` goes to `Info.Instructions`.
  - What only the protocol layer used in `internal/jsonrpc` goes.
- **What the module is given** (the same in all 32):
  - `Info.Server`: today's name and version.
  - `Info.Instructions`: today's instructions.
  - `Capabilities`, `TTLMillis`, `CacheScope`: the defaults.
  - `Options.Workers`: 1. State inside the servers (database caches, billing guards, job managers) assumes serial
    calls, as today.
  - `Options.QueueDepth`: 256. Before the move, calls sent side by side waited rather than being refused. With the
    default of 16, the 17th during a long call would get -32603 "server busy".
  - `ShutdownGrace`, `MaxLine`: the defaults.
  - `Logger`: the repository's existing `slog` (the file logger, where there is one); otherwise a `slog` to stderr
    (Warn and above). Stdout carries JSON-RPC only.
- **Signals**: the caller passes `Serve` a ctx cancelled by SIGINT and SIGTERM (`signal.NotifyContext`). The module
  returns at once on a cancelled ctx, so cleanup defers run (removing a temporary file, stopping containers). Passed
  `context.Background()`, a SIGTERM ends the process and no defer runs. *(Added 2026-11-28; issue nlink-jp/mcp#1,
  found in asn-lookup's move.)*

## 3. A tool's failure stays a tool result

- Strict argument decoding stays in each repository (`decodeArgs`, `DisallowUnknownFields`, cert's and vpn's
  case-sensitive name match), and so does the isError result carrying `{code,message,details}` in its text.
- A handler returns a Go error only for a real internal failure (the module makes it -32603). Family C's
  `(any, error)` is mapped to isError as today:
  - a `*toolerr.Error` becomes its JSON;
  - any other error becomes the text of `err.Error()`.
- Response size bounds stay in each repository (the 128 KB of cert, vpn, shodan, cve and opencti, `capStrings`,
  `trimTail`, `capDescription` and the like).
- The per-call logs of family C's ask-gemini and ask-llm stay in the thin layer.

## 4. What the module decides is left to the module

These behaviours change with the move. No repository reproduces the old one; tests and documents follow the new.

| Event | Before | After (the module) |
|---|---|---|
| `tools/*` or an unknown method before initialize | answered | -32602 |
| An unknown tool | family A -32602 (cert and vpn an isError `unknown_tool`), family B an isError (`unknown_tool` / `invalid_argument(s)`), family C -32601 | -32602 "unknown tool" |
| `arguments` that is not an object | the handler's isError | -32602 |
| A request with `"id":null` | families A and C: silent, as a notification; family B answers `initialize`, `ping` and `tools/list` and is silent for the rest | -32600 |
| `ping` | families A and B `{}`, family C -32601 | `{}` (legacy) |
| A parse error | stop, or go on with a detailed message | "parse error", going on |
| Framing | family A reads with `json.Decoder` (no line cap; JSON over several lines, or two on one line, passes); families B and C read one message per line and stop past the cap (pcap spins) | one message per line; a line over 16 MiB gets -32600 and reading goes on |
| A batch | -32700 | -32600 |
| A panic | crash (pcap, report-studio and web-fetch an isError; report-studio logs the stack) | -32603, going on; only the panic value is logged |
| A failed write to stdout | family C logs it and goes on reading | stops and returns the error |
| Version | fixed 2024-11-05, or legacy negotiation | legacy negotiation and modern `server/discover` |
| `notifications/cancelled` | ignored | removed from the queue, or the ctx cancelled |
| ctx cancellation (SIGTERM and the like) | seen only between reads (a SIGTERM while waiting had no effect, and cleanup defers did not run) | returns at once with nil (cleanup runs); caller code telling the error apart with `errors.Is(err, context.Canceled)` is no longer used and goes |
| EOF of stdin | every received request answered, then the end | the same (v0.3.0) |

- An unknown tool no longer reaches the model as an isError over MCP. So `unknown_tool` leaves the usage.md tables,
  and its constant goes unless a CLI path still uses it. The tests that check usage.md's coverage change with it.
- The panic recovery of pcap, report-studio and web-fetch goes (the module makes a panic -32603 and goes on).

## 5. Cancellation now takes effect

After the move a handler's ctx is a per-call child, cancelled on `notifications/cancelled` and when the handler
returns.

- What outlives a call runs on the server's lifetime ctx.
  - chrome-pilot's Chrome launch (`exec.CommandContext`) is one. As written, Chrome would be killed when the first
    call ends.
  - Repositories running jobs on a `ServerCtx` / `JobCtx` / manager ctx need nothing.
- A read or a record after a billed call uses `context.WithoutCancel`. shodan's credit read after a search is one:
  cancelled, it enters `halt` and stops every later search.
- An engine that takes a ctx gets the handler's (urlscan passes a fixed `context.Background()`). An engine that
  takes none stays as it is: it does not stop when cancelled, but its result is not written.
- Each repository confirms **with a test** that a write such as `update_db` / `update_list` cancelled midway leaves
  no partial file (write a temporary file, then rename). Where one is left, it is fixed.
  - The test: a fetcher stand-in that waits on its ctx, cancelled midway through the client's `CancelNotice`; the old
    file is byte-identical afterwards and no temporary file is left. *(Added 2026-11-28; issue nlink-jp/mcp#1.)*
- **A cancellation is not a failure.** It is never routed down the path of a failed fetch (filling in from the
  previous copy, warning and carrying on, treating it as a soft failure).
  - Every stage checks `ctx.Err()` and stops, and checks once more before writing.
  - The test cancels at every stage, not only the first (a later fetch, part-way through a body).
  - *(Added 2026-11-28; issue nlink-jp/mcp#2. The family-A pass found mac stopping only at its first registry and
    rewriting the store without the rest.)*
- **External commands that create or remove state are not killed half-way by a cancellation.**
  - `podman run` / `podman rm` and the like run to their end under `context.WithoutCancel` with a bound, and what
    they made is recorded. Killed half-way, a container is left that nothing recorded and no cleanup stops.
  - What `exec.CommandContext` kills on a timeout or a cancellation is the local client only: the command inside
    `podman exec` keeps running (measured). It is ended inside the container too.
  - *(Added 2026-11-28; issue nlink-jp/mcp#2. Found by data-toolbox-mcp's pass.)*
- **A SIGTERM past the shutdown grace can end the process mid-write.** A temp file can be left, so cleanups such
  as `cache clear` remove those as well. *(Added 2026-11-28; issue nlink-jp/mcp#2.)*
- Documents and comments saying "cancelled is ignored" are brought in line (brave's usage.md, CLAUDE.md, AGENTS.md
  and server.go; web-fetch's server.go).

## 6. Tests

- **Tests of the module's job go.** Parse errors, batches, unknown methods, ping, version negotiation and id
  handling are tested by the module itself.
- **Every test that drives a server over JSON-RPC runs through the module's `client`**, wherever it is: the tests
  of `internal/mcp`, `mcpserver` and `tools`, and the wiring tests of `internal/app` and `cmd` alike.
  - Run the server (or the subcommand's entry) over `io.Pipe` and open it with `client.NewLineConn` and
    `client.Open`.
  - Use `ListTools` and `CallTool`.
  - The helper lives in a `_test.go` file of the package that uses it (not shared across packages).
  - No handshake is written by hand, so organization ADR-030 §6 is not touched.
  - A relay helper that replays JSON-RPC lines through the client does not answer notifications or ping in the
    server's stead (it fails the test on one): a test of those would then prove nothing. An initialize line is
    answered only with what the client received on opening (version, serverInfo, instructions), never with values
    the helper makes up. The instructions are compared as the client received them on opening. *(Added
    2026-11-28, revised the same day; issue nlink-jp/mcp#2.)*
  - Examples of such wiring tests: `internal/app/app_test.go` of abuse, cert, vpn and opencti; malware's
    `integration_test.go`; brave's and web-fetch's `app_test.go`; pcap's and data-toolbox's `cmd/serve_test.go`;
    chrome-pilot's and report-studio's `cmd/root_test.go`.
- **A signal test checks the signals registered.** The stand-in for `signal.NotifyContext` checks that SIGINT and
  SIGTERM are among those it was given. *(Added 2026-11-28; issue nlink-jp/mcp#2.)*
- **Add a test against the three probe clients** (ADR-030 §7).
  - Run `probe.Run` with the legacy-only, dual-era and modern-only kinds.
  - Each outcome equals `probe.Expect(kind, probe.ServerDual)`, with no violations and no warnings.
  - The template is `lib-series/mcp/probe_matrix_test.go`.
- **Tests reading the tool definitions directly** (schemas closed, usage.md coverage) read them from the same source
  `AddTool` is given. A public name for that (`Tools()` and the like) is added where there is none.
- **e2e** stays as a stand-in for the peer driving the binary over stdio.
  - Some of it sends broken lines, so it does not move to the module's `client`.
  - It sends initialize first (most of family C already does) and waits for answers by id.
  - Its expectations follow the table of §4.
  - e2e not yet named in ADR-030 §6's exemptions are handled by the issue of §9.

## 7. Documents and versions

- README (en/ja), AGENTS.md, CLAUDE.md and doc.go saying "zero dependencies" or "standard library only" change to
  "the standard library and nlink-jp modules written on the same rule (organization ADR-030)".
- CHANGELOG records the modern era and the rows of §4's table that change for that repository.
- The minor version goes up (the modern era is a feature).
- Each repository gets an ADR (en/ja). *(Revised 2026-11-28; issue nlink-jp/mcp#2: no repository has an ADR index,
  so none is asked for.)* A repository without an ADR directory gets `docs/{en,ja}/adr/`. The
  number is the repository's next.
  - **What it says**: it cites this document, names its family, the differences particular to it (the items of
    §2–§5 that apply), the test changes and the defects found.

## 8. Defects found, fixed along the way

Each is its own `fix:` commit. Anything new found during the move is treated the same way.

| Repository | Defect |
|---|---|
| pcap-analyzer-mcp | After a line over the cap it never reads stdin again and keeps writing -32700 (after `bufio.Scanner`'s ErrTooLong; inferred, not observed). The move fixes it; a test confirms |
| rdns-lookup | `scripts/e2e.sh` sends the retired `workspace_root` |
| urlscan-lookup | `toolsCall` passes a fixed `context.Background()`; a comment at `tools.go:248` is cut off |
| chrome-pilot-mcp | The cleanup defer (`m.Shutdown`) does not run on SIGINT |
| shodan-lookup | A cancelled ctx fails the credit read and stops the searches (§5) |

## 9. Dependencies on other repositories (raised as issues)

- **Organization ADR-030 §6's exemptions (an issue on nlink-jp/.github)**: an amendment naming, by path, the e2e
  that write the handshake by hand as a stand-in for the peer. ADR-030 §6's check is not yet in check-org, so the
  migrations do not wait for the amendment.
  - `cybersecurity-series/{cert,cve,shodan,vpn}-lookup/e2e/live_test.go`
  - `cybersecurity-series/opencti-lookup/e2e/binary_live_test.go`
  - `cybersecurity-series/{doh,malware,otx,rdns}-lookup/scripts/e2e.sh`
  - `util-series/{brave-search,web-fetch}/scripts/e2e.sh`
  - `util-series/{ask-gemini-mcp,ask-llm-mcp,data-toolbox-mcp}/e2e/`
  - `util-series/report-studio-mcp/e2e/e2e_test.go`

  pcap-analyzer-mcp's and voice-studio-mcp's e2e are already named.
- **An issue on each server's repository** (ADR-030 §5: "an issue on each repository carries it"): before its
  migration starts, an issue carrying the requirement (ADR-030 and this document) is opened there, and the migration's
  commits and release close it.
- **The consumers held to the latest tag** (the two relays and the two clients) moving to v0.3.0 is each one's own
  work (ADR-030 §6); each is told by an issue.

## 10. Order of work

1. Before the first server migration, measure the real peers (the clients) again, with dates and versions (ADR-030
   §7): Claude Code, gem-agent and lagent. A peer whose era changed is reported by an issue on nlink-jp/.github
   asking for ADR-030's table to be amended.
2. One reference per family, each through its release: asn-lookup (A) → shodan-lookup (B) → data-toolbox-mcp (C).
   A gap found follows the steps at the top (an issue on nlink-jp/mcp, then the amendment of this document).
3. The rest one at a time, family by family.
   - Twins and siblings keep one shape (ask-gemini and ask-llm; gem-scribe, voice-scribe and image-forge;
     brave-search and web-fetch).
   - image-forge is bundled in a GUI, so its release includes releasing the GUI again (check-org check 16).
4. Before releasing, one independent pass per family (read only, against this document and that family's ADRs).
5. On real peers, confirm that migrated servers open in the modern era: reopen the 30 servers registered for
   gem-agent with a throwaway test.
