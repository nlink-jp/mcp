# Moving the in-house MCP servers onto nlink-jp/mcp — the common policy

| Field | Value |
|---|---|
| Status | Draft (2026-11-27) |
| Covers | The 32 in-house stdio MCP servers (organization ADR-030 §5, step 4) |
| Requires | nlink-jp/mcp v0.3.0 (the amended meaning of EOF; detailed design §3.5) |
| Oracles | Organization ADR-030, this document, each repository's ADR |

Each repository moves as its own work, following this document (ADR-025). Its ADR cites this document and writes
down only what is particular to it. A decision this document does not cover is made by amending this document
first, not inside one repository.

## 1. Families

The 32 servers are three families, each copied from one hand-written protocol layer (survey of 2026-11-27).

| Family | Repositories | Public shape today | Reference |
|---|---|---|---|
| A: lookup, first line | abuse, asn, cert, doh, icloud-relay, mac, malware, rdns, tor-exit, urlscan, vpn, whois | `internal/mcp.Serve(…)` (four argument shapes), `toolsList()` and `toolsCall(ctx, params)` | asn-lookup |
| B: lookup, second line | cve, gti, opencti, otx, shodan, brave-search, web-fetch | `internal/mcp.Server{…}.Serve`, `toolDefinitions()` and `dispatch`; brave and web-fetch `mcp.New(version, tools…)` | shodan-lookup |
| C: mcpserver | pcap-analyzer-mcp, ask-gemini-mcp, ask-llm-mcp, bigquery-mcp, chrome-pilot-mcp, data-toolbox-mcp, report-studio-mcp, splunk-mcp, video-studio-mcp, voice-studio-mcp, gem-scribe, image-forge, voice-scribe | `mcpserver.New/RegisterTool/Tools/Call/SetInstructions/RequestMeta/RawResult` | data-toolbox-mcp |

## 2. The shape seen from outside does not change

The callers (`internal/app`, `cmd`) and the tool implementations do not change. Only the inside of the protocol
layer becomes a `server.ToolServer`.

- **Families A and B**: `Serve` / `Server` / `New` keep their names and arguments. Inside, they do three things:
  1. build a `ToolServer` with `server.New`;
  2. pass today's list of tool definitions to `AddTool` in order, each tool's handler calling today's dispatch
     (`toolsCall` / `dispatch`);
  3. hand the streams to `Serve`.

  The hand-written `request`, `response`, `rpcError`, `handle`, `initializeResult` and `negotiateProtocolVersion`
  go.
- **Family C**: the `mcpserver` package is rewritten as a thin layer over the module. Its public names stay.
  - `RegisterTool` appends to a registration table. `Serve` calls `AddTool` in registration order and then
    `ToolServer.Serve`.
  - `Tools()` and `Call()` read the registration table (for the tests and in-process calls).
  - `RequestMeta(ctx)` stays: the handler's entry puts `req.Meta` into the ctx (`WithRequestMeta` stays too).
  - `RawResult` and `ContentBlock` are rebuilt as `[]json.RawMessage`. Any other value is `json.Marshal`led into
    one text block, as today.
  - `SetInstructions` goes to `Info.Instructions`.
  - What only the protocol layer used in `internal/transport` and `internal/jsonrpc` goes.
- **What the module is given** (the same in all 32):
  - `Info.Server`: today's name and version.
  - `Info.Instructions`: today's instructions.
  - `Capabilities`, `TTLMillis`, `CacheScope`: the defaults.
  - `Options.Workers`: 1. State inside the servers (database caches, billing guards, job managers) assumes serial
    calls, as today.
  - `QueueDepth`, `ShutdownGrace`, `MaxLine`: the defaults.
  - `Logger`: a `slog` to stderr (Warn and above). Stdout carries JSON-RPC only.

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
| A request with `"id":null` | silent, as a notification | -32600 |
| `ping` | families A and B `{}`, family C -32601 | `{}` (legacy) |
| A parse error | stop, or go on with a detailed message | "parse error", going on |
| A line over the cap | stop (pcap spins) | -32600, going on (16 MiB) |
| A batch | -32700 | -32600 |
| A panic | crash (pcap, report-studio and web-fetch an isError) | -32603, going on |
| Version | fixed 2024-11-05, or legacy negotiation | legacy negotiation and modern `server/discover` |
| `notifications/cancelled` | ignored | removed from the queue, or the ctx cancelled |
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
- Each repository confirms that a write such as `update_db` / `update_list` cancelled midway leaves no partial file
  (write a temporary file, then rename). Where one is left, it is fixed.
- Documents and comments saying "cancelled is ignored" are brought in line (brave's usage.md, CLAUDE.md and
  server.go; web-fetch's server.go).

## 6. Tests

- **Tests of the module's job go.** Parse errors, batches, unknown methods, ping, version negotiation and id
  handling are tested by the module itself.
- **Tool tests run through the module's `client`.**
  - Serve the `ToolServer` over `io.Pipe` and open it with `client.NewLineConn` and `client.Open`.
  - Use `ListTools` and `CallTool`.
  - The helper lives in each repository's `internal/…/clienttest_test.go`.
  - No handshake is written by hand, so organization ADR-030 §6 is not touched.
- **Add a test against the three probe clients** (ADR-030 §7).
  - Run `probe.Run` with the legacy-only, dual-era and modern-only kinds.
  - Each outcome equals `probe.Expect(kind, probe.ServerDual)`, with no violations and no warnings.
  - The template is `lib-series/mcp/probe_matrix_test.go`.
- **Tests reading the tool definitions directly** (schemas closed, usage.md coverage) read them from the same source
  `AddTool` is given.
- **e2e** stays as a stand-in for the peer driving the binary over stdio.
  - Some of it sends broken lines, so it does not move to the module's `client`.
  - It sends initialize first (most of family C already does) and waits for answers by id.
  - Its expectations follow the table above.
  - These paths are named in ADR-030 §6's exemptions (§9).

## 7. Documents and versions

- README (en/ja), AGENTS.md, CLAUDE.md and doc.go saying "zero dependencies" or "standard library only" change to
  "the standard library and nlink-jp modules written on the same rule (organization ADR-030)".
- CHANGELOG records the modern era and the rows of §4's table that change for that repository.
- The minor version goes up (the modern era is a feature).
- Each repository gets an ADR (en/ja, INDEX). A repository without an ADR directory gets `docs/{en,ja}/adr/`. The
  number is the repository's next.
  - **What it says**: it cites this document, names its family, the differences particular to it (the items of
    §3–§5 that apply), the test changes and the defects found.

## 8. Defects found, fixed along the way

Each is its own `fix:` commit. Anything new found during the move is treated the same way.

| Repository | Defect |
|---|---|
| pcap-analyzer-mcp | A line over the cap makes the reading spin (after `bufio.Scanner`'s ErrTooLong; inferred, not observed). The move fixes it; a test confirms |
| rdns-lookup | `scripts/e2e.sh` sends the retired `workspace_root` |
| urlscan-lookup | `toolsCall` passes a fixed `context.Background()`; a comment at `tools.go:248` is cut off |
| chrome-pilot-mcp | The cleanup defer (`m.Shutdown`) does not run on SIGINT |
| shodan-lookup | A cancelled ctx fails the credit read and stops the searches (§5) |

## 9. To add to organization ADR-030 §6's exemptions (an amendment of the organization ADR)

e2e that write the handshake by hand as a stand-in for the peer, named by path:

- `cybersecurity-series/{cert,cve,shodan,vpn}-lookup/e2e/live_test.go`
- `cybersecurity-series/opencti-lookup/e2e/binary_live_test.go`
- `cybersecurity-series/{doh,malware,otx,rdns}-lookup/scripts/e2e.sh`
- `util-series/{brave-search,web-fetch}/scripts/e2e.sh`
- `util-series/{ask-gemini-mcp,ask-llm-mcp,data-toolbox-mcp}/e2e/`
- `util-series/report-studio-mcp/e2e/e2e_test.go`

pcap-analyzer-mcp's and voice-studio-mcp's e2e are already named.

## 10. Order of work

1. One reference per family, each through its release: asn-lookup (A) → shodan-lookup (B) → data-toolbox-mcp (C).
   A gap found is fixed in this document first.
2. The rest one at a time, family by family.
   - Twins and siblings keep one shape (ask-gemini and ask-llm; gem-scribe, voice-scribe and image-forge;
     brave-search and web-fetch).
   - image-forge is bundled in a GUI, so the GUI is released again after it.
3. Before releasing, one independent pass per family (read only, against this document and that family's ADRs).
4. When all are done, the two relays and the two clients move to the latest tag.
5. On real peers, confirm that migrated servers open in the modern era: reopen the 30 servers registered for
   gem-agent with a throwaway test.
