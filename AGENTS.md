# AGENTS.md — mcp

## Summary

Go library holding the MCP protocol layer for nlink-jp's MCP servers (32),
clients (gem-agent, lagent, shell-agent-v2) and relays (mcp-bridge,
slack-mcp-extender), standard library only. Everything built on it is
dual-era: legacy (`initialize`, 2025-11-25 / 2025-06-18 / 2024-11-05) and
modern (per-request `_meta`, 2026-07-28). Module path: `github.com/nlink-jp/mcp`.
Decided by organization ADR-030; the approved design is `docs/{ja,en}/`
(RFP, architecture, design, development-plan — Japanese is the source).

Status: Phase 2 (Core) in progress, unreleased, in `_wip/`. Phase 3 adds
`httpwire`, `probe` and `cmd/mcpprobe`. Each consumer migrates in its own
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
├── mcp.go / errors.go     # versions, Era, _meta keys, Implementation, Error and codes
├── module_test.go         # TestTheModuleRequiresNothing
├── wire/                  # capped line Reader, one-Write-per-line Writer
├── server/                # Inspect, Frontend (era table), ShapeResult, ToolServer
├── client/                # Conn, LineConn (deadline before write, abort), Open, calls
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
