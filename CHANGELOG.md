# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project adheres
to [Semantic Versioning](https://semver.org/).

## [Unreleased]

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
