# CLAUDE.md — mcp

Organization rules: https://github.com/nlink-jp/.github/blob/main/CONVENTIONS.md
Read AGENTS.md first, then the approved design: `docs/ja/mcp-rfp.ja.md`,
`docs/ja/architecture.ja.md`, `docs/ja/design.ja.md`,
`docs/ja/development-plan.ja.md` (Japanese is the source; `docs/en/` mirrors it).

## Non-negotiable rules

- **The design comes first.** Implementation follows `docs/ja/design.ja.md`.
  A change of behaviour, name or bound is made in the design documents (both
  languages) and approved before the code changes (ADR-029 §3). A review
  finding that asks for behaviour the design does not define is a design
  change request, not a defect.
- **Standard library only, `go 1.23`.** `go.mod` gains no `require` line, not
  even for tests (`TestTheModuleRequiresNothing`). Use no standard-library API
  newer than Go 1.23: consumers build with toolchains from 1.23 on.
- **Only ADR-030 §2.** No Roots, Sampling, Logging, subscriptions, tasks or
  multi round-trip (§4); no resources or prompts; no HTTP transfer.
- **The probes never import `server`, `client` or `httpwire`.** They are
  written from the specification text so the module is not checked against
  itself (architecture §4 decision 7).
- **Never panic on input**; never echo unbounded peer input into a message
  (128 bytes, design §1); never log argument or result content.
- **Tests with every change**, in the same commit; `make test` (race + short
  fuzz) before every commit. Docs in sync: README.md and README.ja.md together.
- **Small, typed commits.**
