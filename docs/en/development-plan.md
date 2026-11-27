# Development plan: mcp

> Date: 2026-11-27
> Status: Approved (2026-11-27, decisions 13 and 14 included)
> Parent documents: [mcp-rfp.md](mcp-rfp.md), [architecture.md](architecture.md), [design.md](design.md)

## Phases

| Phase | Content | Done when |
|---|---|---|
| 1 | Design (these three documents) | the operator approves after one independent pass |
| 2 | Core: `mcp`, `wire`, `server`, `client` | the completion criteria below |
| 3 | Features: `httpwire`, `probe`, `cmd/mcpprobe` | the completion criteria below |
| 4 | Release: documents, the pre-release pass, v0.1.0 | v0.1.0 in lib-series |

Each phase can be reviewed on its own when it ends. Phase 2 is closed over the server and the client; Phase 3 builds on it.

## Phase 1: Design (done 2026-11-27)

### Tasks

1. Write the architecture, detailed design and development plan in `docs/{ja,en}/`.
2. Run one independent pass with fixed questions (ADR-029 §2):
   - Does every RFP item map to a component and every component to an RFP item (nothing missing, nothing beyond)?
   - Are each component's inputs, outputs, bounds, failure and hostile-input handling, and test oracles decided?
   - Does anything contradict the specification (commit 2bbace5), or the knowledge entries on MCP (cancellation, relays leaving requests unanswered, stuck writes, the version echo, measuring eras)?
3. The author triages the findings (fix, design change request, out of scope).
4. The operator approves.

### Completion criteria

- The three documents exist in Japanese and English.
- The findings and how each was handled are recorded (end of this document).
- The operator has approved.

## Phase 2: Core

### Preconditions

- Phase 1 approved.
- The repository is created (`git init` in `_wip/mcp`, the CONVENTIONS.md Phase 2 templates, a `Makefile`, `go.mod` at `go 1.23`) — only after the operator decides to.

### Tasks and completion criteria

| # | Task | Completion criteria |
|---|---|---|
| 2.1 | `mcp` (root) | the tests of design §2 pass |
| 2.2 | `wire` | the §3.1 tests and `FuzzReader` (short run) pass |
| 2.3 | `server.Inspect`, `ErrorReply` | every row of the §3.2 table and `FuzzInspect` pass |
| 2.4 | `server.Frontend`, `ShapeResult` | every branch of §3.3 and every cell of §3.4 pass; checked once by hand that inverting the fallback condition fails the tests |
| 2.5 | `server.ToolServer` | the §3.5 tests (except the probe pairings and the `x-mcp-header` mark check) pass under `-race`, with both `Workers=1` and `4` |
| 2.6 | `client.LineConn` | the tests for a peer that stops reading stdin, a second call waiting for the lock, and the `abort` call pass |
| 2.7 | `client.Open`, calls, reader | the §4.6 tests (except the probe pairings) pass under `-race` |
| 2.8 | In-module integration | `ToolServer` and `client`, joined with `io.Pipe`, round-trip `tools/list` and `tools/call` in both modern and legacy |

Each task is one or more small typed commits, with its tests in the same commit as the code.

## Phase 3: Features

### Tasks and completion criteria

| # | Task | Completion criteria |
|---|---|---|
| 3.1 | `httpwire.EncodeValue`, `ParamValue` | the five rows of the spec's §Value Encoding table and `FuzzEncodeValue` pass |
| 3.2 | `httpwire.ValidateMarks` and its use in `AddTool` | a counter-example per §5.1 constraint and `FuzzValidateMarks` pass; the mark check is added to `ToolServer.AddTool` and the corresponding §3.5 tests pass |
| 3.3 | `httpwire.RequestHeaders`, `Tracker` | the §5.3 and §5.4 tests pass under `-race` |
| 3.4 | `httpwire.Classify` | every row of the §5.5 table passes; joining `Classify` and `client.Open` shows the fallback against a legacy HTTP upstream |
| 3.5 | `probe` | the nine pairings of §6.6 match `Expect` |
| 3.6 | `probe` against the module | the three probe clients against `ToolServer`, and the three probe servers (Legacy in its three modes) against `client`, match `Expect` with zero Violations |
| 3.7 | `cmd/mcpprobe` | `make build` puts it in `dist/`; `go run ./cmd/mcpprobe client -era dual -- go run ./cmd/mcpprobe server -era legacy` reports `legacy` |

## Phase 4: Release

### Tasks

1. Write README.md, README.ja.md, CHANGELOG.md, AGENTS.md, CLAUDE.md.
2. Write the reference document `docs/{en,ja}/reference` and pass `TestTheReferenceNamesEveryExportedName`.
3. Pass the dependency test (`go.mod` has no `require`).
4. Before release, run one independent pass of the implementation against the detailed design, then one over the fix diff. A third pass needs the operator's go-ahead. A high finding in the fix-diff pass sends the work back to the design (ADR-029 §4).
5. Release v0.1.0 following CONVENTIONS.md §Release Checklist.
   - As a library it has no archives, notarization or Homebrew; `make vuln` still passes.
   - Add it as a submodule of the lib-series umbrella, list it in the org profile README, and pass `check-org.sh`.
6. Feed what was learned back to `nlink-jp/knowledge`.

### Completion criteria

- The v0.1.0 tag and GitHub release exist.
- The lib-series umbrella pointer is updated.
- `check-org.sh` passes.

## Dependencies (not phases of this plan — ADR-025)

After v0.1.0, each repository does its part as its own work, in ADR-030 §5's order, carried by an issue on each repository:

- Migrating mcp-bridge and slack-mcp-extender (`httpwire.Tracker` and `Classify`; slack-mcp-extender also `server.Inspect` and `ShapeResult` for its added tools; each decides in its own design whether to translate eras).
- Migrating gem-agent, lagent, shell-agent-v2 (`client.Open` and `LineConn`; `abort` is their current kill function). *(Note 2026-11-27: shell-agent-v2 was archived instead of migrated; organization ADR-030 §5 is amended accordingly.)*
- Migrating the 32 servers (`server.ToolServer`; the two lookup families first).
- Adding ADR-030 §6's check to `check-org.sh` (`.github`).
- Re-measuring real peers (with `cmd/mcpprobe server`; ADR-030 §7).

## Risks

| Risk | Mitigation |
|---|---|
| The same misreading of the specification enters both the module and the probes | The probes are written straight from the specification text without the module's code (architecture §4 decision 7); the pre-release pass checks the probes' `Expect` and each rule against the specification's sections |
| Data races in handlers made concurrent | One worker by default; going concurrent is decided in each server's migration |
| Real clients become stricter or more lenient than the specification | After the release, before the first server migration, real peers are re-measured with `cmd/mcpprobe` (Dependencies) |
| The specification moves on in a later revision | The revision read is pinned at commit 2bbace5; a later revision is handled by a new release of this module (ADR-030 §3) |

---

## Record of the design pass

**2026-11-27, pass 1 (and, as planned, the only one).** An independent reviewer, with fixed questions, checked the three Japanese documents against the RFP, the specification (2bbace5), ADR-030/029 and the knowledge entries. It returned 20 findings (2 high, 9 medium, 9 low) and 2 out-of-scope records. The author triaged them:

| # | Severity | Finding | Handling |
|---|---|---|---|
| F1 | high | The client refuses a legacy `ping` (legacy Ping: either side may send it; MUST respond) | Fixed: answered with `{}` in legacy and while the era is unknown (design §4.4) |
| F2 | high | `Classify` delivers error bodies with no or a different `id`, leaving the client's request unanswered | Fixed: the id is rewritten to the given one (§5.5) |
| F3 | medium | Relays cannot get the lower layer's framing | Fixed: `wire` is exported (architecture §2.2) |
| F4 | medium | Not decided when a relay supplies values learned from its upstream | Fixed: `Frontend.SetInfo` (§3.3) |
| F5 | medium | The handling of `initialize` with broken `params` disagrees between two places | Fixed: `initialize` is exempt from `Inspect`'s `params` check (§3.2) |
| F6 | medium | Fields checked before the version, wrongly sending a later revision's client to legacy | Fixed: the version is checked first (§3.3-5) |
| F7 | medium | The client writes responses to a modern peer (stdio: MUST NOT) | Fixed: dropped in modern (§4.4) |
| F8 | medium | A `404` with `-32601` is not counted as modern (RFP 2(d)) | Fixed: `Modern = true` (§5.5) |
| F9 | medium | The mark check misses draft-07 keywords | Fixed: `dependencies`, `additionalItems`, array-form `items` added (§5.1) |
| F10 | medium | Tools past 5000 pass unchecked | Fixed: removed as `Rejection` "limit" (§5.4) |
| F11 | medium | Phase 2 criteria depend on Phase 3's probes and `ValidateMarks` | Fixed: the probes and the mark check moved to Phase 3's criteria |
| F12 | low | A full queue stops reading, so `ping` and cancellations go unread | Fixed: `-32603` "server busy" (decision 1, §3.5) |
| F13 | low | `LineConn`'s `abort` count, expiry during the lock wait, and `Send` after `abort` undecided | Fixed (§4.1) |
| F14 | low | SHOULD deviations not labelled; not stated that `initialize` is never cancelled | Fixed (decisions 9 and 15, §4.2) |
| F15 | low | The probe record's default differs from RFP §5 (else stderr) | Fixed: defaults to stderr (§6.5) |
| F16 | low | `mcpprobe client` neither reports the child's exit status nor states its write deadlines | Fixed (§6.5) |
| F17 | low | `mine` has opposite meanings in the architecture and the design | Fixed |
| F18 | low | Smaller undecided points (version list form, id type, non-string `method`, `1e3`, content-type parameters, a failing second `-32022` probe, probe timestamps) | Fixed (§1, §2, §3.2, §4.2, §5.2, §5.5) |
| F19 | low | Items the RFP does not ask for (`AddTool` checks, client batch reading, content helpers, `Tools()`, `ErrInputRequired`) | Batch reading, content helpers, `Tools()` and `ErrInputRequired` removed. The `AddTool` checks are kept as decision 14, **for the operator's approval** |
| F20 | low | RFP 2(d) puts the opening bodies in `httpwire`, the design in `client`, and the HTTP `Conn` was not described | Described in §5.5. The change of placement is decision 13, **for the operator's approval**. The English documents were the remaining Phase 1 work |

Recorded as out of scope (architecture §3): a deadline on the server's stdout writes; the retry after `HeaderMismatch` (the relay's).

No second pass (ADR-029 §4: one design pass; checking the fixes is left to the operator's approval).

**2026-11-27: the operator approved the design**, decision 13 (opening bodies built by `client`) and decision 14 (the `AddTool` checks) included. Phase 1 ends here. Creating the repository, Phase 2's precondition, waits for the operator's decision.

## Record of the pre-release pass

**2026-11-27, pass 1 (the implementation against the detailed design).** An independent reviewer, with fixed questions, found 2 high, 5 medium and 3 low findings, test gaps and design gaps. No API newer than Go 1.23 is used (checked with `go vet`'s `stdversion` analyzer). The author triaged them:

| # | Severity | Finding | Handling |
|---|---|---|---|
| F1 | high | The probe command hangs on a server that keeps talking, and prints no report | Fixed: `probe.Run`'s reader keeps draining after it returns |
| F2 | high | One goroutine per server request; a flood grows resources without bound | Fixed: one writer and a queue of 16, dropping when full (design §4.4 amended) |
| F3 | medium | An answer that arrived is reported as `ErrClosed` when it races the peer's exit | Fixed |
| F4 | medium | `ErrClosed` does not wrap its cause | Fixed (`%w: %w`) |
| F5 | medium | A cancelled queued request keeps its place in the queue | Fixed: the queue lets an entry be removed |
| F6 | medium | Peer values enter httpwire error messages uncut | Fixed: cut at 128 bytes, control characters replaced |
| F7 | medium | The probe client does not record a non-array `supportedVersions` as a violation | Fixed |
| F8 | low | `"supportedVersions": null` does not fall back | Fixed |
| F9 | low | A fraction that rounds to an integer is accepted | Fixed: read exactly from the text; over-long literals are not read (design §5.2 amended) |
| F10 | low | A write that finished as the deadline came can be reported as `ErrNotSent` | Fixed |
| Tests | — | queued removal, the lock wait, `ping` during `Open`, a non-array version list, a chatty server, httpwire message bounds | Tests added |

Recorded as design gaps (not changed): two in-flight requests with one id (a client must not reuse ids; spec Messages); a server writing to a client that stopped reading stdout (architecture §3, out of scope); `mcpprobe client` kills only after `Run` returns. Small ones fixed: the probe kinds' `String` no longer panics out of range; an expired write's error also wraps `context.DeadlineExceeded`; another 2xx content type for a notification without `id` is Drop (design §5.5 amended).

One pass over the fix diff follows (ADR-029 §4).

**2026-11-27, the pass over the fix diff (one; the last).** All ten fixes fixed their findings (the reviewer ran the new tests on the pre-fix code and saw them fail). No high or medium. Three low findings and two observations were fixed: F10 had no test (added); the F6 test used invalid JSON and never reached `clip` (fixed); a job removed from the queue stayed in the backing array, holding its arguments (references cleared); `ParamValue` read non-JSON numbers such as `4/2` or `0x10` (it checks the literal is valid JSON first); on a line over 16 MiB the probe client waited for the step timeout (it now reports at once, then drains). No third pass (ADR-029 §4).
