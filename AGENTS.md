# AGENTS.md — mcp

## Summary

Go library holding the MCP protocol layer for nlink-jp's MCP servers (32),
clients (gem-agent, lagent, shell-agent-v2) and relays (mcp-bridge,
slack-mcp-extender), standard library only. Everything built on it is
dual-era: legacy (`initialize`, 2025-11-25 / 2025-06-18 / 2024-11-05) and
modern (per-request `_meta`, 2026-07-28). Module path: `github.com/nlink-jp/mcp`.
Decided by organization ADR-030; the approved design is `docs/{ja,en}/`
(RFP, architecture, design, development-plan — Japanese is the source).

Status: Phase 2 (Core) done — `mcp`, `wire`, `server`, `client`, with an
in-module round trip in both eras. Unreleased, in `_wip/`. Phase 3 adds
`httpwire` (and the x-mcp-header check in `AddTool`), `probe` and
`cmd/mcpprobe`. Each consumer migrates in its own
work after v0.1.0 (ADR-025); nothing here changes another repository.

## Build & Test

```bash
make test    # go test -race ./... then a short run of each fuzz target
make vet     # go vet ./...
make build   # compiles every package
go test -run '^$' -fuzz FuzzInspect -fuzztime 60s ./server   # a longer fuzz run
```

## Structure

```
mcp/
├── doc.go, mcp.go         # versions, Era, _meta keys, Implementation
├── errors.go              # Error, the JSON-RPC and MCP codes, IsModernErrorCode
├── module_test.go         # TestTheModuleRequiresNothing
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
└── docs/{en,ja}/          # RFP, architecture, design, development plan
```

## Gotchas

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
