# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project adheres
to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.4.0] - 2026-11-28

### Added

- `httpwire.Tracker.IsEraProbe(id)`: whether the remembered request with this
  id is the era probe (`server/discover`). A relay logs a legacy upstream's
  refusal of the probe without spelling the method itself (organization
  ADR-031 §4).

### Changed

- `server.Options.QueueDepth` defaults to 256 (it was 16). All 32 in-house
  servers that moved onto the module set 256 themselves: with 16, the 17th
  call waiting behind a long one was refused as "server busy".

### Fixed

- Everything the module writes keeps HTML characters (design §1). It used
  `json.Marshal`, which writes `<`, `>` and `&` as `\u003c` and the like even
  inside a `json.RawMessage`, so:
  - a server answered a request whose id was `"a<b&c"` with the id
    `"a\u003cb\u0026c"` (measured), and a client answered a server's request
    the same way — not the id as it came;
  - a tool's text, a relay's rebuilt `tools/list` and the body `Classify`
    delivers or synthesizes had their `<`, `>` and `&` rewritten.
  The values were equal, but a peer that compares ids as bytes did not match.
  One encoder (`internal/jsonw`) now writes everything, and an architecture
  test keeps `json.Marshal` out of `client`, `server`, `httpwire` and `wire`.
  A rebuilt object may still compact whitespace and reorder members.
- `httpwire.Classify` given an id that is not JSON synthesizes an error with
  a `null` id instead of an empty body.

### Documentation

- The reference manual says a server whose cleanup has a bound of its own may
  set `ShutdownGrace` above it.

## [0.3.0] - 2026-11-27

### Changed

- `server.ToolServer`: EOF of stdin now means no more requests will come.
  The queued and running calls are answered before `Serve` returns, so piping
  requests in and closing gets every answer, as the in-house servers did before
  moving onto this module. Only a cancelled ctx or a failed write discards
  them, waiting up to `ShutdownGrace` (design §3.5 step 5, which records the
  departure from stdio's "SHOULD exit promptly": the client bounds the end).
- `Serve` returns an error for a nil `in` or `out` instead of panicking in its
  reader goroutine.

### Documentation

- `docs/{ja,en}/server-migration`: the common policy for moving the in-house
  servers onto `server.ToolServer` (organization ADR-030 §5, step 4).

## [0.2.0] - 2026-11-27

### Added

- `wire.NewEndingReader`: a capped line reader whose reading ends at an
  over-long line — `Next` returns `ErrLineTooLong` as soon as a line passes
  the cap, without reading the rest, and for good after that (design §3.1).

### Fixed

- The client's `LineConn` reads with `NewEndingReader`. With the reader that
  skips an over-long line, a server writing without ever writing a newline
  kept `Done` open and the reader discarding until a newline came; the
  `Client` ends the connection on an over-long line anyway (design §4.1).
  Found by the pre-release review of gem-agent's migration (its ADR-0126).
  Servers and relays keep `NewReader`.

### Documentation

- shell-agent-v2 was archived instead of migrated; the consumer lists name
  gem-agent and lagent only.

## [0.1.0] - 2026-11-27

### Added

- RFP, architecture, detailed design and development plan (`docs/{en,ja}/`),
  approved 2026-11-27 (organization ADR-030, ADR-029).
- `mcp`: the legacy and modern version lists (2025-03-26 not offered),
  `Era`, the reserved `_meta` keys, `Implementation`, `Error` and the codes,
  `IsModernErrorCode`.
- `wire`: a capped line reader that reads past an over-long line, and a
  writer that writes each message in one call.
- `server`: `Inspect`, the era-selection `Frontend` (legacy `initialize`
  without echo, `server/discover`, legacy-only `ping`, the modern version
  checked first), `ShapeResult`, and `ToolServer` (registration-order
  `tools/list`, a bounded queue answering "server busy", cancellation,
  shutdown within a grace period).
- `client`: `LineConn` (deadline before the write, `abort` once), `Open`
  (probe, one retry on `-32022`, fallback on anything else or silence),
  `ListTools`, `CallTool`; a legacy server's `ping` is answered, nothing is
  written to a modern server's request.
- `httpwire`: `EncodeValue` and `ParamValue` (the Base64 sentinel rule),
  `ValidateMarks` (x-mcp-header marks, 2020-12 and draft-07 keywords),
  `RequestHeaders`, the `Tracker` (negotiated version, tool marks, tools with
  invalid marks removed from a modern `tools/list`), `Classify` (a JSON-RPC
  error body delivered with its id fixed; anything else a `-32603` that lets
  a dual-era client fall back).
- `server.AddTool` refuses a tool whose x-mcp-header marks are invalid.
- `probe`: three probe servers and three probe clients written from the
  specification text, importing nothing of the module, and `Expect`, the
  compatibility matrix.
- `cmd/mcpprobe`: the probes as a command (`go run`), for verifying servers
  and clients and measuring real peers.

### Verified

- One independent pass of the implementation against the detailed design,
  and one over the fix diff (`docs/en/development-plan.md`, the records).
- `go vet` and `go test -race ./...` with the Go 1.23.12 toolchain as well
  as the current one.
