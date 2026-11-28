# AGENTS.md — mcp

## Summary

Go library holding the MCP protocol layer for nlink-jp's MCP servers (32),
clients (gem-agent, lagent) and relays (mcp-bridge,
slack-mcp-extender), standard library only. Everything built on it is
dual-era: legacy (`initialize`, 2025-11-25 / 2025-06-18 / 2024-11-05) and
modern (per-request `_meta`, 2026-07-28). Module path: `github.com/nlink-jp/mcp`.
Decided by organization ADR-030; the approved design is `docs/{ja,en}/`
(RFP, architecture, design, development-plan — Japanese is the source).

Status: v0.1.0 — `mcp`, `wire`, `server`, `client`, `httpwire`, `probe`,
`cmd/mcpprobe`, with the reference manual (`docs/{en,ja}/reference*`;
`TestTheReferenceNamesEveryExportedName` holds it complete). v1.0.0 follows
once the API has settled across consumers. Each consumer migrates in its own
work after v0.1.0 (ADR-025); nothing here changes another repository.

## Build & Test

```bash
make test    # go test -race ./... then a short run of each fuzz target
make vet     # go vet ./...
make build   # compiles every package; dist/mcpprobe
go test -run '^$' -fuzz FuzzInspect -fuzztime 60s ./server   # a longer fuzz run
```

## Structure

```
mcp/
├── doc.go, mcp.go         # versions, Era, _meta keys, Implementation
├── errors.go              # Error, the JSON-RPC and MCP codes, IsModernErrorCode
├── module_test.go         # TestTheModuleRequiresNothing, TestOnlyTheEncoderWritesJSON (syntax tree)
├── internal/jsonw/        # the one encoder for output: json.Marshal without HTML escaping (design §1)
├── integration_test.go    # ToolServer ⇄ Client over io.Pipe, modern and legacy
├── wire/                  # capped line Reader, one-Write-per-line Writer
├── server/
│   ├── inspect.go         # Inspect (design §3.2 table), ErrorReply, clip
│   ├── frontend.go        # Info, Frontend.Route (era table §3.3), ShapeResult (§3.4)
│   └── toolserver.go      # ToolServer: AddTool, Serve, queue/workers, cancellation, shutdown
├── client/
│   ├── conn.go            # Conn, LineConn (deadline before the write, abort once)
│   ├── client.go          # Open (probe, -32022 retry, fallback), call, reader loop
│   └── calls.go           # ListTools, CallTool, _meta per era, resultType
├── httpwire/
│   ├── encode.go          # EncodeValue (Base64 sentinel), ParamValue
│   ├── marks.go           # ValidateMarks: walk schema keywords, check each x-mcp-header
│   ├── headers.go         # RequestHeaders: standard headers, Mcp-Param-*
│   ├── tracker.go         # Tracker: pending ids, legacy version, marks, tools/list filter, IsEraProbe
│   └── classify.go        # Classify: deliver / accepted / stream / synthesized / drop
├── probe/                 # probe servers and clients; imports nothing of the module
├── cmd/mcpprobe/          # the probes as a command (go run; dist/ via make build)
├── http_test.go           # Tracker + Classify + client.Open over an HTTP-shaped Conn
├── probe_matrix_test.go   # ToolServer vs probe clients, Client vs probe servers
└── docs/{en,ja}/          # RFP, architecture, design, development plan
```

## Gotchas

- **Write JSON with `internal/jsonw.Marshal`, never `json.Marshal`.** The
  latter escapes `<` `>` `&` even inside a `json.RawMessage`, so a received id
  would not go back as it came (design §1). `TestOnlyTheEncoderWritesJSON`
  refuses it in client, server, httpwire and wire.
- **The design is the contract.** Each rule in the code names its section of
  `docs/ja/design.ja.md`; change the design first (ADR-029 §3).
- **`go 1.23`, no `require`, no API newer than 1.23** (e.g. no
  `testing.T.Context`, `strings.Lines`, `sync.WaitGroup.Go`, `omitzero`).
- **Legacy results keep today's shape**; only modern results get
  `resultType`, `serverInfo`, `ttlMs`/`cacheScope` (architecture decision 4).
- **The server answers `ping` in legacy; the client answers a legacy peer's
  `ping` too**, and writes nothing to a modern peer's request.
- **Fallback is not keyed to one code**: only `-32020`, `-32021`, `-32022`
  mark a server as modern.
- **The probes import nothing of the module** (`TestProbesImportNothingOfTheModule`):
  write them from the specification text, version strings included.
- **The Tracker returns a body unchanged** unless it removed a tool; legacy
  `tools/list` results are never touched.
