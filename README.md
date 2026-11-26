# mcp

The MCP protocol layer for nlink-jp's MCP servers, clients and relays, in one
standard-library-only Go module. Every implementation built on it is
**dual-era**: it serves clients that open with the handshake-based
`initialize` (legacy, up to MCP 2025-11-25) and clients that carry the
protocol version in each request's `_meta` (modern, MCP 2026-07-28), and as a
client it probes and falls back as the specification prescribes.

The decision behind it is organization ADR-030; the approved requirements and
design are in [`docs/en/`](docs/en/) ([RFP](docs/en/mcp-rfp.md),
[architecture](docs/en/architecture.md), [detailed design](docs/en/design.md),
[development plan](docs/en/development-plan.md)).

> **Status: in development (Phase 2 done, Phase 3 next; unreleased).** The API below is the
> design's and may still change before v0.1.0.

## Packages

| Package | What it holds |
|---|---|
| `github.com/nlink-jp/mcp` | Versions, `_meta` keys, error codes and the JSON-RPC error type |
| `github.com/nlink-jp/mcp/wire` | One-message-per-line framing with a line-length cap |
| `github.com/nlink-jp/mcp/server` | A dual-era stdio tool server, and the lower layer relays use |
| `github.com/nlink-jp/mcp/client` | A dual-era stdio client: probe, fallback, deadlines, calls |
| `github.com/nlink-jp/mcp/httpwire` | (Phase 3) Streamable HTTP headers, `x-mcp-header`, answer classification |
| `github.com/nlink-jp/mcp/probe` | (Phase 3) Probe servers and clients for verification |

## Versions

- Legacy: 2025-11-25, 2025-06-18, 2024-11-05. A requested version on the list
  is answered with itself; anything else with 2025-11-25. 2025-03-26 is not
  offered (it requires accepting JSON-RPC batches).
- Modern: 2026-07-28.

## Not supported

Roots, Sampling, Logging, `subscriptions/listen`, the Tasks extension, multi
round-trip requests, resources and prompts, JSON-RPC batches, and the HTTP
transfer itself (POST, SSE, sessions, OAuth stay in each relay).

## Build and test

```bash
make test   # unit tests under -race, then a short run of every fuzz target
make vet
make build
```

Standard library only; `go 1.23`.

## License

MIT
