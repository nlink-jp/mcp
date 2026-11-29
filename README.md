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

> **Status: v0.1.0.** The API may still change while the version is v0.x,
> until it settles across its consumers.

## Packages

| Package | What it holds |
|---|---|
| `github.com/nlink-jp/mcp` | Versions, `_meta` keys, error codes and the JSON-RPC error type |
| `github.com/nlink-jp/mcp/wire` | One-message-per-line framing with a line-length cap |
| `github.com/nlink-jp/mcp/server` | A dual-era stdio tool server, and the lower layer relays use. nlink-jp's own servers are built on [nlink-jp/mcptool](https://github.com/nlink-jp/mcptool), which builds this server; `check-org.sh` refuses one built elsewhere (organization ADR-031) |
| `github.com/nlink-jp/mcp/client` | A dual-era stdio client: probe, fallback, deadlines, calls |
| `github.com/nlink-jp/mcp/httpwire` | Streamable HTTP headers, `x-mcp-header`, the upstream Tracker, answer classification |
| `github.com/nlink-jp/mcp/probe` | Probe servers and clients for verification, written from the specification text |
| `github.com/nlink-jp/mcp/cmd/mcpprobe` | The probes as a command, for measuring real peers |

## Probing a server or a client

```bash
# Is this server dual-era? Run a probe client of each kind against it.
go run github.com/nlink-jp/mcp/cmd/mcpprobe@latest client -era dual   -expect modern -- my-mcp-server --flag
go run github.com/nlink-jp/mcp/cmd/mcpprobe@latest client -era legacy -expect legacy -- my-mcp-server --flag

# Which era does a client speak? Register a probe server in its MCP config:
#   command: go   args: run github.com/nlink-jp/mcp/cmd/mcpprobe@latest server -era legacy -log /path/to/record.jsonl
```

`client` prints a JSON report (outcome, steps, violations of MUSTs, warnings
for SHOULDs) and exits 1 when the outcome differs from `-expect` or a MUST
is broken. `server` records every line it receives and writes, to `-log` or
else stderr.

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
