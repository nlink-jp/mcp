# Detailed design: mcp

> Date: 2026-11-27
> Status: Approved (2026-11-27, decisions 13 and 14 included)
> Parent documents: [architecture.md](architecture.md), [mcp-rfp.md](mcp-rfp.md)
> Specification: `2026-07-28` and `2025-11-25` at commit 2bbace5. Below, "spec X" is section X of 2026-07-28 and "legacy spec X" is section X of 2025-11-25

The names are the design's names. If the implementation changes one, this document changes first (ADR-029 §3).

## 1. Common conventions

- **JSON**: `encoding/json`. Received values travel as `json.RawMessage` and are decoded into types only where their meaning is read. Everything is compacted (`json.Compact`) before it is written, so one message is always one line.
- **The encoder for output** *(added 2026-11-28)*: messages are written with one encoder that does not escape HTML characters (`<`, `>`, `&`), `internal/jsonw`. `json.Marshal` rewrites them as `\u003c` and the like even inside a `json.RawMessage`, so a received id or an upstream's tool description did not go back as the bytes that arrived (measured: the id `"a<b&c"` came back as `"a\u003cb\u0026c"`). Non-test code of `client`, `server`, `httpwire` and `wire` does not call `json.Marshal`; an architecture test checks it (`probe` is excluded: it is written from the specification text on its own). The bytes written are the bytes received, except for compacted whitespace and the member order of a rebuilt object — and, with a toolchain whose encoding/json is built on jsonv2 (Go 1.27's default), a raw U+2028 or U+2029 inside a `json.RawMessage` is written as `\u2028` / `\u2029` (as `json.Marshal` does; the value is the same; measured with go1.27.4 by the 2026-11-28 independent pass).
- **id**: a received `id` is returned as the raw JSON it arrived as. Ids are compared as their `json.Compact` strings. A `null` id, or one that is neither a string nor an integer (a fraction, a boolean, an object), is invalid (spec Messages: string or integer, MUST NOT be null).
- **Message bounds**: when an error message includes a value received from the peer (a method name, a version, a tool name), the value is cut at 128 bytes and control characters become `?`. Argument values are never included.
- **Logging**: `Options.Logger *slog.Logger`; nil writes nothing. Logs carry method names, ids, sizes and causes only, never argument or result content.
- **Time**: deadlines come from the caller's `context` and from the waits in each `Options`. Apart from the timestamps in `probe`'s records and reports, the module does not handle time as a value (tests give deadlines through `context`).

## 2. `mcp` (root)

```go
const (
    VersionModern2026_07_28 = "2026-07-28"
    VersionLegacy2025_11_25 = "2025-11-25"
    VersionLegacy2025_06_18 = "2025-06-18"
    VersionLegacy2024_11_05 = "2024-11-05"
)
func ModernVersions() []string // {"2026-07-28"}, newest first; a new slice on every call
func LegacyVersions() []string // {"2025-11-25", "2025-06-18", "2024-11-05"}; likewise

type Era int // EraLegacy, EraModern; String() is "legacy" / "modern" (for logs and error messages)

const (
    MetaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
    MetaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
    MetaClientInfo         = "io.modelcontextprotocol/clientInfo"
    MetaLogLevel           = "io.modelcontextprotocol/logLevel"
    MetaServerInfo         = "io.modelcontextprotocol/serverInfo"
)

type Implementation struct{ Name, Version string }

const (
    CodeParseError = -32700; CodeInvalidRequest = -32600; CodeMethodNotFound = -32601
    CodeInvalidParams = -32602; CodeInternalError = -32603
    CodeHeaderMismatch = -32020; CodeMissingRequiredClientCapability = -32021
    CodeUnsupportedProtocolVersion = -32022
)
type Error struct{ Code int; Message string; Data json.RawMessage } // implements error
func IsModernErrorCode(code int) bool // true for -32020, -32021, -32022 only
```

- The lists are functions so that no caller can modify the module's lists.
- Versions are ordered by string comparison (`YYYY-MM-DD` sorts as dates do).

**Tests**: `IsModernErrorCode` at `-32019`, `-32020`, `-32022`, `-32023`, `-32099`, `-32601`. Oracle: the spec's Error Codes table.

## 3. `server` (and `wire`)

### 3.1 `wire` (shared by server, client and relays)

```go
type Reader struct{ /* bufio.Reader, max int */ }
func NewReader(r io.Reader, max int) *Reader       // an over-long line is skipped
func NewEndingReader(r io.Reader, max int) *Reader // an over-long line ends the reading
func (r *Reader) Next() (line []byte, err error) // err: io.EOF, ErrLineTooLong, other
type Writer struct{ /* mu, w */ }
func NewWriter(w io.Writer) *Writer
func (w *Writer) Write(msg []byte) error // Compact → append '\n' → one Write
```

- `Next` loops on `bufio.Reader.ReadSlice('\n')`. Past the cap, it reads through to the newline, discards, and returns `ErrLineTooLong`. A trailing `\r` is removed (for CRLF peers). Empty and all-whitespace lines are skipped.
- A `Reader` from `NewReader` can go on after `ErrLineTooLong` (the next `Next` reads the line after it). Servers and relays use it, so that one over-long line does not end the connection.
- A `Reader` from `NewEndingReader` returns `ErrLineTooLong` as soon as a line passes the cap, without reading the rest of it, and every later `Next` returns `ErrLineTooLong` too. It reads no more than the cap plus 2 bytes and one `bufio` fill, so even a peer that writes without ever writing a newline is seen to end at once. The client's `LineConn` uses it (§4.1). *(Added 2026-11-27: the pre-release review of gem-agent's migration found that with `NewReader`, `Done` stays open until a newline comes.)*
- A last line that reaches EOF without a newline is returned as a line (if broken, it becomes `-32700` later).
- `Write` refuses a value `json.Compact` cannot compact (a caller error) and returns the error.

**Tests**: a line exactly at the cap, at cap+1, far over the cap followed by a valid line, CRLF, empty lines, a last line without a newline. `NewEndingReader`: a line exactly at the cap is returned; an endless line without a newline (a reader that never ends) returns `ErrLineTooLong` having read no more than the cap plus 2 bytes and one `bufio` fill; a later `Next` returns `ErrLineTooLong` too. Fuzz (`FuzzReader`): for either `Reader` and any input, no line over the cap is returned and nothing panics.

### 3.2 `Inspect`

```go
type Kind int // KindRequest, KindNotification, KindResponse, KindInvalid
type Incoming struct {
    Kind    Kind
    ID      json.RawMessage            // requests and responses
    Method  string
    Params  json.RawMessage            // nil when absent
    Meta    map[string]json.RawMessage // params._meta; nil when absent
    Modern  bool                       // the recognition rule below
    Version string                     // for modern, the version in _meta (before the check)
    Problem *mcp.Error                 // for KindInvalid, the error to return
}
func Inspect(line []byte) Incoming
func ErrorReply(id json.RawMessage, e *mcp.Error) []byte
```

Procedure (top to bottom, the first match wins):

| # | Input | Result | Basis |
|---|---|---|---|
| 1 | Not JSON | Invalid, `-32700`, id `null` | JSON-RPC 2.0 |
| 2 | An array (batch) | Invalid, `-32600` "batches are not supported", id `null` | ADR-030 §3 (2025-03-26 not offered) |
| 3 | Not an object, or `jsonrpc` is not `"2.0"` | Invalid, `-32600`, with the id if readable | JSON-RPC 2.0 |
| 3a | `method` present but not a string (request or notification) | Invalid, `-32600`, with the id if readable (nothing returned for a notification) | JSON-RPC 2.0 |
| 4 | `method`, no `id` | Notification | spec Notifications |
| 5 | `method` and `id`, the id `null` or neither string nor integer | Invalid, `-32600`, id `null` | spec Requests |
| 6 | `method` and `id` | Request | |
| 7 | No `method`, with `result` or `error` | Response | |
| 8 | Anything else | Invalid, `-32600` | |

- A request whose `params` is present and not an object is Invalid, `-32602` (a notification is dropped). `initialize` is the exception: an `initialize` with broken `params` is answered with 2025-11-25 under the §3.3-4 rule (knowledge: broken params also go to the latest).
- A `_meta` that is present and not an object is `-32602`.
- **Recognizing modern**: `Modern = true` when `_meta` holds any of `MetaProtocolVersion`, `MetaClientCapabilities`, `MetaClientInfo`, `MetaLogLevel` (architecture §4 decision 2). `Version` is `MetaProtocolVersion`'s value when it is a string, otherwise empty.

**Tests**: at least one case per row (table-driven). Fuzz (`FuzzInspect`): no panic; `KindInvalid` always has a non-nil `Problem`; `ErrorReply` of that `Problem` is one line of JSON.

### 3.3 `Frontend.Route` — the era-selection table

```go
type Info struct {
    Server       mcp.Implementation
    Instructions string
    Capabilities json.RawMessage // nil means {"tools":{}}
    TTLMillis    int64           // 0 means 300000; negative is an error in New
    CacheScope   string          // "" means "private"; anything but "public"/"private" is an error in New
}
type Frontend struct{ /* info, mu, initialized bool, legacyVersion string */ }
func NewFrontend(info Info) (*Frontend, error)
func (f *Frontend) SetInfo(info Info) error // for a relay, after opening its upstream; used from the next answer on; safe for concurrent use
func (f *Frontend) Route(in Incoming) (out Incoming, reply []byte, mine bool)
func (f *Frontend) Initialized() (ok bool, version string)
```

`Route` handles an `Inspect` result in this order. A non-nil `reply` is written. With `mine = true`, the caller handles the message using `out`.

1. **Invalid** → `ErrorReply(in.ID, in.Problem)`.
2. **Response** (an answer from the peer) → dropped (this server sends no requests), and logged.
3. **Notification**:
   - `notifications/initialized` → nothing.
   - `notifications/cancelled` → `mine = true` (`ToolServer` handles cancellation).
   - anything else → dropped.
4. **Request, `method == "initialize"`** → legacy negotiation. A `params.protocolVersion` on `LegacyVersions` is answered with itself. Anything else, including empty, not a string, unknown, or broken `params`, gets `2025-11-25`. The process becomes initialized and the version is remembered. A later `initialize` is answered by the same rule and overwrites the remembered version. An `initialize` carrying modern `_meta` keys is still a legacy `initialize`.
   - Result: `{"protocolVersion", "capabilities", "serverInfo": {"name","version"}, "instructions"?}`; `instructions` omitted when empty.
   - Basis: legacy spec Lifecycle §Version Negotiation; ADR-030 §3; knowledge "a handshake-era `initialize` does not echo the requested version".
5. **Request, modern (`in.Modern`)**:
   1. `MetaProtocolVersion` absent or not a string → `-32602` "missing or invalid io.modelcontextprotocol/protocolVersion".
   2. The version is not in `ModernVersions()` → `-32022` with `data: {"supported": ModernVersions(), "requested": <value cut at 128 bytes>}`. Basis: spec Versioning §Protocol Version Negotiation. The version is checked before any other field: a later revision may require different fields, and a client on it must get `-32022`, a recognized modern error, not `-32602`.
   3. `MetaClientCapabilities` absent or not an object → `-32602`.
   4. `MetaClientInfo` present and not an object → `-32602`.
   5. `server/discover` → DiscoverResult (§3.4).
   6. `ping` → `-32601` (removed in 2026-07-28).
   7. Anything else → `mine = true`.
6. **Request, legacy (no modern key in `_meta`)**:
   1. `ping` → `{}`, before or after initialization. Basis: legacy spec Ping (MUST respond promptly), Lifecycle (pings may be sent before the initialize response).
   2. `server/discover` → `-32602` "server/discover requires io.modelcontextprotocol/protocolVersion in _meta".
   3. Before initialization → `-32602` "no initialize received and no io.modelcontextprotocol/protocolVersion in _meta" (architecture §4 decision 3).
   4. After initialization → `mine = true`.

An `out` returned with `mine = true` is a copy of `in` whose `Version` holds the checked modern version or the remembered legacy version.

**Tests**: one case per branch (table-driven; oracles from the section each row cites). Also:
- Legacy and modern requests interleaved on one process (spec Versioning: a dual-era server MAY serve both eras concurrently).
- The version rule: each legacy version, `2025-03-26`, `2026-07-28`, `1900-01-01`, empty, a number, `params` as `null` and as an array (the knowledge entry's table).
- Once, by hand, during implementation: inverting the fallback condition makes the tests fail (a mutation check).

### 3.4 Result shapes

| Result | Modern | Legacy |
|---|---|---|
| `server/discover` | `{"resultType":"complete","supportedVersions":ModernVersions,"capabilities":Info.Capabilities,"instructions"?,"ttlMs","cacheScope","_meta":{serverInfo}}` | — (refused at §3.3 6-2) |
| `initialize` | — | §3.3 4 |
| `tools/list` | `{"resultType":"complete","tools":[…],"ttlMs","cacheScope","_meta":{serverInfo}}` | `{"tools":[…]}` |
| `tools/call` | `{"resultType":"complete","content":[…],"structuredContent"?,"isError"?,"_meta":{serverInfo}}` | `{"content":[…],"structuredContent"?,"isError"?}` |
| `ping` | — | `{}` |

```go
func ShapeResult(in Incoming, info Info, result json.RawMessage) ([]byte, error)
```

- `result` must be an object; otherwise an error.
- For modern, add `resultType: "complete"` and `_meta.serverInfo`. If `result` already has `_meta`, only `serverInfo` is added to it.
- A `result` that already has `resultType` is an error, not overwritten (a caller error).
- `ttlMs` and `cacheScope` are not added (only `tools/list` needs them, and `ToolServer` adds them itself).
- For legacy, `result` is returned unchanged.

**Tests**: every cell of the table; other `_meta` keys are kept; an existing `resultType` is an error.

### 3.5 `ToolServer`

```go
type Tool struct {
    Name         string
    Title        string          // optional
    Description  string
    InputSchema  json.RawMessage // required
    OutputSchema json.RawMessage // optional
    Annotations  json.RawMessage // optional
}
type Request struct {
    Name      string
    Arguments json.RawMessage            // {} when absent
    Meta      map[string]json.RawMessage // the request's whole _meta (including jp.nlink/work_dir)
    Era       mcp.Era
    Version   string
}
type Result struct {
    Content           []json.RawMessage // JSON of each block; each server builds them
    StructuredContent json.RawMessage   // any JSON; omitted when nil
    IsError           bool
}
type Handler func(ctx context.Context, req *Request) (*Result, error)

type Options struct {
    MaxLine       int           // default 16 MiB
    Workers       int           // default 1, at most 64
    QueueDepth    int           // default 256 (changed 2026-11-28 from 16: all 32 migrated servers overrode it with 256)
    ShutdownGrace time.Duration // default 5s; applies only after ctx cancellation or a failed write (not at EOF)
    Logger        *slog.Logger
}
func New(info Info, opts Options) (*ToolServer, error)
func (s *ToolServer) AddTool(t Tool, h Handler) error
func (s *ToolServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error
```

**What `AddTool` checks** (any failure returns an error and registers nothing; a call after `Serve` is also an error):
- The name is 1–128 characters of `[A-Za-z0-9_.-]` (spec Tool Names' SHOULD, applied as a must to our own servers).
- The name is not already registered.
- `InputSchema` is a JSON object with `"type": "object"`.
- `httpwire.ValidateMarks(InputSchema)` passes (so that none of our servers ships a tool HTTP clients would drop).
- `OutputSchema` and `Annotations`, when present, are JSON objects.
- `h` is not nil.

**`Serve`**:

1. A reader goroutine loops on `wire.Reader.Next`. On `ErrLineTooLong` it writes `-32600` "message exceeds N bytes" (id `null`) and continues.
2. Each line goes through `Inspect` → `Frontend.Route`; a `reply` is written.
3. For `mine = true`:
   - `notifications/cancelled` → look up `params.requestId`. If it is queued, remove it, freeing its place (nothing is written); if it is running, cancel its context. An unknown id is dropped (spec Cancellation: MAY ignore).
   - `tools/list` → `params.cursor` present → `-32602` "invalid cursor" (we never issue cursors). Otherwise the list in registration order, shaped as in §3.4, answered on the reader goroutine.
   - `tools/call` → `params.name` not a string → `-32602`; an unknown name → `-32602` "unknown tool: …" (spec Tools §Error Handling); `arguments` present and not an object → `-32602`. Otherwise queued. When the queue is full, the request gets `-32603` "server busy"; reading never stops, so `ping` and `notifications/cancelled` are still read (architecture §4 decision 1).
   - Anything else → `-32601` "method not found: …".
4. `Workers` workers take requests from the queue and call the handler with a per-request context (a child of `Serve`'s ctx).
   - On return, if the request has not been cancelled, the result is written in the §3.4 shape.
   - An `error` or a panic writes `-32603` "internal error"; the panic value goes to the log only.
   - A nil `Result`, or a nil `Content`, is written as `content: []`.
5. There are two ways to end. *(Amended 2026-11-27. Earlier, EOF was treated like a cancellation and the queue and running results were discarded, so piping requests in and closing gave no answers, in use and in e2e; the 32 in-house servers before the migration answered every request they had received before ending.)*
   - **stdin reaches EOF** (a read error likewise): taken to mean no more requests will come. Queued and running requests run to the end and their results are written before `Serve` returns. There is no bound on the wait (it waits for the handlers to return; a failed write or a cancelled ctx moves to the next case). It returns nil.
     - **A deliberate departure from the specification**: stdio's Shutdown says the server SHOULD exit promptly when its stdin is closed. Here, answering the requests that arrived comes before promptness. The bound on ending belongs to the client, as the same section gives it: after closing stdin the client waits, then sends SIGTERM and then SIGKILL. A server that turns SIGTERM into a cancelled ctx moves to the next case.
     - `Serve` does not return while a handler that ignores its ctx has not returned, nor while a write is blocked because the client waits without reading stdout and the pipe is full. These too are ended by the client's forced termination or by a signal cancelling the ctx (the in-house servers before the migration, being serial, behaved the same).
   - **`ctx` is cancelled, or a write fails**: reading and writing stop. Queued requests are discarded, running handlers have their contexts cancelled, and `Serve` waits up to `ShutdownGrace` for them to return, writing none of their results (spec Cancellation: nothing is sent for a cancelled request). It returns nil for ctx cancellation and the write error for a failed write.
6. A nil `in` or `out` makes `Serve` return an error before starting anything.
7. All writes go through one `wire.Writer`; each message is one `Write`.

**Never written**: requests (sampling, roots, elicitation), `notifications/message`, `notifications/progress`, `list_changed`.

**Bounds and hostile input**: a line up to `MaxLine`; at most `Workers` handlers at once; at most `QueueDepth` waiting; peer values in messages at most 128 bytes (§1).

**Tests** (oracles):
- Each `AddTool` check (spec Tool Names, the x-mcp-header constraints).
- `tools/list` in registration order, and the same on a second call (spec Tools: deterministic order).
- An unknown tool is `-32602` (spec Tools §Error Handling); a handler error and a panic are `-32603`.
- Cancellation: a queued request is removed and nothing is written; a running request's context is cancelled and its result is not written (spec Cancellation). A cancellation racing a just-finished answer never produces two answers.
- With `Workers=4` under `-race`, writes never interleave within a line.
- After EOF, queued and running requests are answered before `Serve` returns (piping requests in and closing). On ctx cancellation no result is written, and `Serve` returns after `ShutdownGrace` even when a handler ignores its ctx. A write failing after EOF discards the rest and returns.
- A nil `in` or `out` is an error.
- A valid request after an over-long line is answered.
- With the queue full, `-32603` is returned and `ping` is still answered.
- The three probe clients against it (§6.4, `Expect`; done in Phase 3).

## 4. `client`

### 4.1 `Conn` and `LineConn`

```go
type Conn interface {
    Send(ctx context.Context, msg []byte) error // may wrap ErrNotSent on failure
    Recv() ([]byte, error)                     // one message; io.EOF, ErrLineTooLong, other
    Close() error
}
var ErrNotSent = errors.New("mcp: request not sent")
type LineOptions struct{ MaxLine int } // default 16 MiB
func NewLineConn(r io.Reader, w io.WriteCloser, abort func(), opts LineOptions) (Conn, error)
var ErrLineTooLong = wire.ErrLineTooLong // returned by Recv; an alias for consumers that import client only
```

- `Send` writes on a goroutine and races it against `ctx.Done()` (knowledge "a synchronous write to a child's stdin is unbounded").
  - If the deadline comes after the write has started, it calls `abort()` and returns a wrapped `ErrNotSent`. `abort` is the consumer's function, meant to kill the child; the kill closes the read end, and the stuck `Write` returns with EPIPE.
  - `abort` is called at most once in the life of the `Conn`. After it, the `Conn` is ended: every later `Send` returns `ErrNotSent` without writing, and `Recv` ends with the EOF of the peer's exit.
  - A write error (EPIPE and the like) is also returned wrapped in `ErrNotSent`: a write cut short has no newline, so the peer never processes it.
- Writes are serialized by one lock, and the wait for the lock is bounded by the same `ctx`. If the deadline comes while waiting for the lock (this write has not started), `ErrNotSent` is returned without calling `abort`; the write holding the lock reaches `abort` by its own deadline.
- `Recv` reads with `wire.NewEndingReader`. An over-long line is a cause for the `Client` to end the whole connection (§4.4), so there is no reason to read the rest of it to its newline. Reading on, `Done` stays open against a server that writes without a newline, and the reader keeps spending CPU discarding. *(Amended 2026-11-27.)*
- A nil `abort` (or a nil stream) makes `NewLineConn` return an error: a `Conn` that cannot keep its deadlines is never made.
- `Close` calls `w.Close()` (the peer ends on EOF).

### 4.2 `Open` — the opening

```go
type Options struct {
    Client        mcp.Implementation
    ProbeTimeout  time.Duration // default 5s
    RefuseTimeout time.Duration // deadline for answering the peer's requests; default 5s
    CancelNotice  bool          // send notifications/cancelled for expired requests; default false
    CancelTimeout time.Duration // deadline for that write; default 1s
    MaxToolPages  int           // default 100
    MaxTools      int           // default 5000
    Logger        *slog.Logger
}
func Open(ctx context.Context, conn Conn, opts Options) (*Client, error)
func (c *Client) Era() mcp.Era
func (c *Client) Version() string
func (c *Client) Server() mcp.Implementation
func (c *Client) Instructions() string
func (c *Client) Capabilities() json.RawMessage
```

Procedure:

1. Start the reader goroutine (§4.4).
2. Send `server/discover` with `_meta`: `protocolVersion = 2026-07-28`, `clientCapabilities = {}`, and `clientInfo` (when a name is set). Wait `min(ProbeTimeout, what is left of ctx)`.
3. Branch on the answer:

| Answer | Era | Next | Basis |
|---|---|---|---|
| A result with `resultType` absent or `complete` and `supportedVersions` an array of strings | modern | Pick the newest version common with `ModernVersions()`. With no common modern version but a legacy version listed, go to legacy (4); with neither, `ErrNoCommonVersion` | spec stdio §Backward Compatibility 1 |
| Error `-32022` | modern | Send `server/discover` once more, with the newest version common to `data.supported` and `ModernVersions()`, and use that result. No common version → `ErrNoCommonVersion`. If the second answer is not a result either, fail with its error (there is no third try). Never fall back | same, 2 |
| Error `-32020` or `-32021` | modern | Fail with that error, without falling back | same, 2; spec Versioning: recognized modern error |
| Any other error (`-32601`, `-32602`, `-32000`, …), a result of any other shape, or no answer within `ProbeTimeout` | legacy | 4 | same, 3 (not keyed to one code) |
| ctx expired first | — | fail with the ctx error | |
| Reading ended (the peer exited) | — | fail with `ErrClosed` (with the cause); no fallback | |
| `Send` returned `ErrNotSent` | — | fail with that error | |

4. Legacy: send `initialize` (`protocolVersion = 2025-11-25`, `capabilities = {}`, `clientInfo`). A result whose `protocolVersion` is not a string fails. Any string is accepted and remembered; one on neither `LegacyVersions()` nor `2025-03-26` is logged once (architecture §4 decision 9). Then send `notifications/initialized`.
5. Remember the era, version, `serverInfo`, `instructions` and `capabilities`; they do not change for the life of this `Client` (spec Versioning: the era is a property of the server; SHOULD cache it for the process lifetime).

- A probe answer that arrives after `ProbeTimeout` is dropped, because its id is no longer awaited (§4.4).
- The probe wait sits inside the consumer's start-up deadline (ctx).
- `Open` never sends `notifications/cancelled` for `initialize`, even with `CancelNotice` set (legacy spec Cancellation: `initialize` MUST NOT be cancelled).

### 4.3 Calls

```go
type Tool struct {
    Name, Title, Description string
    InputSchema              json.RawMessage
    Raw                      json.RawMessage // the tool definition exactly as the server sent it
}
type ToolList struct{ Tools []Tool; TTLMillis int64; HasTTL bool }
type ToolResult struct {
    Content           []json.RawMessage
    StructuredContent json.RawMessage
    IsError           bool
}
func (c *Client) ListTools(ctx context.Context) (*ToolList, error)
func (c *Client) CallTool(ctx context.Context, name string, args any, meta map[string]any) (*ToolResult, error)
func (c *Client) Done() <-chan struct{}
func (c *Client) Err() error
func (c *Client) Close() error
```

- **Building requests**: ids are int64 counting up from 1. In modern, `_meta` carries the version, `clientCapabilities = {}` and `clientInfo`, plus the entries of `meta`. A `meta` key starting with `io.modelcontextprotocol/` is an error and nothing is sent. In legacy, `_meta` carries `meta` only, and is omitted when that is empty.
- **Deadline**: one `ctx` covers the write and the wait for the answer (§4.1). If ctx expires before the answer, the wait for that id is removed. With `CancelNotice`, `notifications/cancelled` (`requestId`, `reason: "timeout"` or `"cancelled"`) is sent under `CancelTimeout`, and the ctx error is returned. Whether to kill is the consumer's decision.
- **Reading the answer**:
  - `error` → `*mcp.Error`.
  - `result` → success when `resultType` is absent or `complete`; anything else, `input_required` included, is `ErrUnknownResultType`. Basis: spec Messages §ResultType; RFP Out of Scope (`input_required` is treated as an unrecognized result type).
- **`ListTools`** follows `nextCursor`. It fails past `MaxToolPages`, on a repeated cursor, or past `MaxTools` (gem-agent's bounds, carried over). `ttlMs` is the first page's value; a negative one reads as 0 (spec Caching).
- **`CallTool`**: a nil `args` sends `{}`; a `json.RawMessage` is sent as is. Result content blocks are returned uninterpreted.

**Errors**: `ErrNotSent`, `ErrClosed` (reading ended; wraps the cause), `ErrNoCommonVersion`, `ErrUnknownResultType`, the peer's JSON-RPC errors as `*mcp.Error`, and ctx errors for deadlines.

**Telling them apart** (so the consumer can decide whether a retry is safe): when `errors.Is(err, ErrNotSent)` is true, the request never reached the peer. Otherwise it may have.

### 4.4 The reader goroutine

It loops on `conn.Recv()` and handles each message:

- Unreadable JSON, or JSON that is not an object (arrays included) → dropped, and only the count is logged (batches are not read; RFP Out of Scope).
- `method` and `id` (a request from the peer):
  - In legacy, or while the era is not yet known (during `Open`) → `ping` is answered with `{}`, anything else with `-32601` "method not supported". One writer goroutine writes them from a queue of at most 16, one at a time under `RefuseTimeout`; when the queue is full the answer is dropped, so a peer flooding requests costs no more resources (pre-release pass F2). Basis: legacy spec Ping (either side may send it; the receiver MUST respond promptly).
  - In modern → nothing is written; it is dropped and logged. Basis: spec stdio (the client MUST NOT write responses; the server MUST NOT write requests).
- `method` only (a notification) → dropped.
- `id` only (a response) → if it is an int64 id we issued, handed to the waiting call; otherwise dropped.
- When `Recv` ends (EOF, `ErrLineTooLong`, other) → the cause goes to `Err()`, `Done()` is closed, and every waiting call fails with `ErrClosed` (with the cause). An over-long line cannot be matched to a call, so it ends the whole connection.

### 4.5 Bounds and hostile input

A line up to `MaxLine`; tool listings up to `MaxToolPages` and `MaxTools`; answers to peer requests bounded by `RefuseTimeout`; peer strings in errors at most 128 bytes (§1).

### 4.6 Tests

- Every row of the opening table. Fallback is checked with `-32601`, `-32602`, `-32000`, a silent peer (`ProbeTimeout`) and a malformed result (spec stdio §Backward Compatibility: not keyed to one code).
- After `-32022`, a second probe with a `supported` version; no fallback on `-32020` or `-32021`.
- Against a server that stops reading its stdin: `CallTool` returns at its deadline, `abort` is called, and a second call waiting for the lock also returns at its deadline (the knowledge entry's own test method).
- When the peer exits before answering, every waiting call returns `ErrClosed`.
- A late probe answer is dropped. A legacy peer's `ping` gets `{}` and its other requests `-32601`; nothing is written for a modern peer's request.
- The three `resultType` cases (absent, `complete`, `input_required`).
- `Open` never cancels `initialize`.
- The three probe servers (§6.4; done in Phase 3).

## 5. `httpwire`

### 5.1 `ValidateMarks`

```go
type Mark struct{ Path []string; Header string } // Path: the chain of properties keys
func ValidateMarks(inputSchema json.RawMessage) ([]Mark, error)
```

Procedure:

1. Read the schema as an object; anything else is an error.
2. Walk, recursively, only the keywords whose values are schemas. From 2020-12: `properties`, `patternProperties`, `additionalProperties`, `items`, `prefixItems`, `contains`, `oneOf`, `anyOf`, `allOf`, `not`, `if`, `then`, `else`, `dependentSchemas`, `propertyNames`, `unevaluatedItems`, `unevaluatedProperties`, `$defs`, `contentSchema`. From draft-07, which spec Tools also allows: `definitions`, `dependencies` (when its value is a schema), `additionalItems`, and `items` in array form. Each keyword's value is read in its own form: one schema (an object), an array of schemas, or a map from names to schemas. Other keys (`default`, `enum`, `const`, `examples`, …) are data and are not walked.
3. Carry along whether the current schema was reached from the root through `properties` keys only. Only schemas directly under `properties` inherit that property; under any other keyword it is lost.
4. Where a schema object has `x-mcp-header`, check:
   - Reach: it was reached through `properties` keys only. A mark on the root itself is invalid.
   - Value: a non-empty string made only of RFC 9110 `tchar` (which also excludes control characters).
   - Type: the schema's `type` is `"string"`, `"integer"` or `"boolean"`, or an array of those with `"null"` (but not `null` alone). No `type`, a type including `number`, or anything else is invalid. Basis: spec streamable-http §Schema Extension; the same section's table says a `null` value omits the header.
   - Uniqueness: not equal, ignoring case, to a value already seen.
5. Nesting deeper than 128 is invalid (hostile input).

**Tests**: the spec's example (`execute_sql`'s `region`) passes. One counter-example per constraint: empty, `a b`, `\r`, duplicates (`Region` and `region`), `number`, no type, under `items` (object and array forms), under `additionalItems` and `dependencies`, under `oneOf`, under `$defs` and `definitions` (behind a `$ref`), a mark on the root, and so on. A `{"x-mcp-header": …}` inside `default` is ignored. Fuzz (`FuzzValidateMarks`): no panic.

### 5.2 Encoding values

```go
func ParamValue(v json.RawMessage) (s string, present bool, err error) // ErrUnmirrorable for a value that cannot be mirrored
func EncodeValue(s string) string
```

- `ParamValue`:
  - A string → as is.
  - A number → if its value is an integer within −(2^53−1) to 2^53−1, its decimal string, however the JSON spelled it (`42.0` is `42`, `1e3` is `1000`; servers compare numerically, spec §Server Validation Note). A fraction or out of range → error. The value is read exactly from its text (`1.0000000000000000001` is not an integer). A literal longer than 64 bytes, or with an exponent beyond ±400, is an error without being read (no value in the safe range needs one).
  - `true` / `false` → as is.
  - `null` → `present = false`.
  - An object or array → error.
- `EncodeValue` returns its input unchanged when all three hold, and otherwise `=?base64?` + `base64.StdEncoding(UTF-8)` + `?=`:
  - every byte is 0x20–0x7E or 0x09;
  - neither the first nor the last character is a space or tab;
  - it does not both start with `=?base64?` and end with `?=`.

**Tests**: the five rows of the spec's §Value Encoding table, verbatim, as the oracle. Fuzz (`FuzzEncodeValue`): the output is always header-safe and decodes back to the input.

### 5.3 `RequestHeaders`

```go
type Schemas interface{ Marks(tool string) ([]Mark, bool) }
func RequestHeaders(body []byte, legacyVersion string, s Schemas) (http.Header, error)
```

- The body must be an object; otherwise an error.
- **Modern** (`params._meta`'s `MetaProtocolVersion` is a string):
  - `MCP-Protocol-Version` gets that value; a value that is not header-safe is an error.
  - `Mcp-Method` gets `method`; not header-safe is an error.
  - `Mcp-Name` gets `EncodeValue` of `params.name` for `tools/call` and `prompts/get`, or of `params.uri` for `resources/read`; absent is an error.
  - For `tools/call`, when `s` knows the tool's marks, each argument value at a `Mark.Path` goes through `ParamValue` → `EncodeValue` into `Mcp-Param-{Header}`. An absent or `null` value sends no header. A `ParamValue` error is returned as is (the relay answers its client with `-32602`).
- **Legacy** (otherwise): when `legacyVersion` is not empty, `MCP-Protocol-Version` gets it, and nothing else is set. `initialize` itself gets none (it precedes negotiation). Basis: the legacy spec Lifecycle Note (all requests after negotiation carry it).

**Tests**: the spec's two examples (`tools/call` and `resources/read`) as the header oracle; modern, legacy and `initialize`; a marked tool with an absent, `null`, integer, boolean and non-ASCII value.

### 5.4 `Tracker`

```go
type Rejection struct{ Tool, Reason string }
// the header-name constants HeaderProtocolVersion, HeaderMethod, HeaderName, HeaderParamPrefix are exported too (relays read them)
type Tracker struct{ /* mu, pending (at most 1024, oldest evicted), legacyVersion, marks map[string][]Mark */ }
func NewTracker() *Tracker
func (t *Tracker) Outgoing(body []byte) (http.Header, error)
func (t *Tracker) Incoming(body []byte) (out []byte, rejected []Rejection, err error)
func (t *Tracker) LegacyVersion() string
func (t *Tracker) IsEraProbe(id json.RawMessage) bool
```

- **`Outgoing`**: for a request, remembers its id, its method, whether it is modern, and whether it had a `cursor`; then returns `RequestHeaders(body, t.legacyVersion, t)`.
- **`Incoming`**: for an answer to a remembered id, forgets the id and handles it as below; anything else is returned unchanged.
  - An `initialize` result → a string `protocolVersion` becomes `legacyVersion`.
  - A modern `tools/list` result →
    - `ValidateMarks` is applied to each tool; invalid ones are removed from `tools` and returned as `Rejection`s.
    - The marks of the remaining tools are remembered. For an answer to a request without `cursor`, the remembered marks are cleared first.
    - Keys other than `tools` are kept as their original raw values when the result is rebuilt.
    - At most 5000 tools are remembered in all. Tools past that are removed from `tools` and returned as `Rejection`s with the reason "limit": passing them unchecked would break the spec's MUSTs (drop invalid definitions; mirror marked values).
  - A legacy `tools/list` result → untouched (today's behaviour; the HTTP client MUST is a 2026-07-28 rule).
- **`IsEraProbe`** *(added 2026-11-28, ADR-031 §4)*: true when the remembered request with this id is `server/discover` (the modern probe); false for any other request and for an id not remembered. It removes nothing, so it is called before `Incoming`. It lets a relay log that a legacy upstream refused the probe without reading the method itself.
- Safe for concurrent use.

**Tests**: `IsEraProbe` is true for the probe's id and false for another request, an unknown id, and after `Incoming` removed it; the version is learned from an `initialize` round trip; tools with invalid marks are removed while other tools and other keys stay; marks accumulate over pages and are replaced on a first page; `pending` evicts the oldest at its cap; `-race`.

### 5.5 `Classify`

```go
type OutcomeKind int // Deliver, Accepted, Stream, Synthesized, Drop
type Outcome struct{ Kind OutcomeKind; Body []byte; Modern bool }
func Classify(id json.RawMessage, status int, contentType string, body []byte) Outcome
```

| Upstream answer | Outcome |
|---|---|
| 202, or 2xx with an empty body | Accepted |
| 2xx with `text/event-stream` | Stream (the relay reads the SSE stream and passes each event's body through `Tracker.Incoming`) |
| 2xx with `application/json` | Deliver (the body) |
| 2xx with any other type | Synthesized: `-32603` "upstream answered HTTP <status> with <type>" (Drop for a notification, which has no `id`) |
| non-2xx whose body is a JSON-RPC error response (`jsonrpc: "2.0"`, integer `error.code`) | Deliver (the body, with the id fixed as below). `Modern = IsModernErrorCode(code)`, or `true` when the status is 404 and the code is `-32601` |
| non-2xx with any other body (empty, HTML, broken JSON) | Synthesized: `-32603` "upstream answered HTTP <status>: <the first 200 bytes of the body, control characters removed>" |
| non-2xx with no `id` (a notification POST) | Drop |

- The content type is parsed with `mime.ParseMediaType` and only the type is compared (parameters such as `; charset=utf-8` are ignored). An unparsable one counts as "any other type".
- When a non-2xx error body's `id` is absent, `null`, or different from the given `id`, it is rewritten to the given `id`. Legacy servers can answer a request without a session with a `400` whose `id` is `null`; delivered as is, the client's request would stay unanswered (knowledge "a relay never leaves a client request unanswered"; spec Messages: an error response carries the same id).
- Rewriting the id changes no other member's value: it is written with an encoder that does not escape HTML characters (`<`, `>`, `&`) *(changed 2026-11-28: `json.Marshal` rewrote them as `\u003c` and the like, changing the bytes of the upstream's message)*. The order of members may change (the values do not). Synthesized errors use the same encoder.
- Synthesized errors use `-32603`: it is not a recognized modern error, so a dual-era client falls back to legacy (spec streamable-http §Backward Compatibility: empty or not a recognized modern error → fall back).
- An upstream `404` with `-32601` is delivered as is. `Modern` is for the relay's logs and does not change the delivered body.

**Running `client` over HTTP** (mcp-bridge's `inspect`; architecture §4 decision 13). The part that fits the relay's HTTP to `client.Conn` belongs to the relay, built like this:
- `Send` → POST with `Tracker.Outgoing`'s headers.
- The answer → `Classify`:
  - Deliver and Synthesized bodies → through `Tracker.Incoming` to `Recv`.
  - Stream → each SSE event's body, the same way, to `Recv`.
  - Accepted and Drop → nothing.

With a legacy upstream, `Open` then falls back by the same rule as on stdio.

- When the given `id` is not valid JSON, the synthesized error carries a `null` id *(added 2026-11-28; the body used to be empty)*.
- **Accepted residual**: a body whose id is rewritten keeps only the last of duplicate keys. JSON (RFC 8259) does not expect duplicate keys, and no harm was found.

**Tests**: every row; `<` and `&` stay as they are in a body whose id was rewritten and in a synthesized error; an unreadable id makes an error with a `null` id; the compatibility matrix's HTTP row ("the modern request returns a 4xx without a recognized modern error body, and the client falls back") checked by joining `Classify` and `client.Open`.

## 6. `probe` and `cmd/mcpprobe`

### 6.1 Probe servers

```go
type ServerKind int // ServerLegacy, ServerDual, ServerModernOnly; String() is "legacy" / "dual" / "modern"
type ServerOptions struct {
    UnknownBeforeInit string // Legacy only: "method-not-found" (default), "invalid-params", "silent"
    Log               io.Writer
}
func Serve(ctx context.Context, kind ServerKind, in io.Reader, out io.Writer, opts ServerOptions) error
```

Each has one tool (`probe_echo`, argument `text: string`). Their behaviour is written straight from the specification text.

- **Legacy**:
  - `initialize` gets the requested version when it is on the legacy list (2025-11-25, 2025-06-18, 2024-11-05), else 2025-11-25.
  - Unknown methods, `server/discover` included, are answered per `UnknownBeforeInit` (`-32601`, `-32602`, or silence).
  - `tools/list` is answered even before initialization (modelling a lenient legacy server; the compatibility matrix's note on Modern × Legacy).
- **Dual**: `initialize` → answered as legacy; requests with `_meta` → answered as modern; `server/discover` is answered.
- **ModernOnly**: `initialize` gets `-32602` with the version it speaks (`2026-07-28`) in the message (spec Versioning: SHOULD name the versions). Requests without `_meta` also get `-32602`.

**Record**: one JSON object per line (`{"t": RFC 3339 with nanoseconds, "dir": "in"|"out", "line": "<the line received or written, verbatim>"}`) written to `Log`. A nil `Log` records nothing (the package default; the command's default is in §6.5).

### 6.2 Probe clients

```go
type ClientKind int // ClientLegacyOnly, ClientDual, ClientModernOnly; String() is "legacy" / "dual" / "modern"
type ClientOptions struct {
    StepTimeout    time.Duration // default 5s
    RequestVersion string        // the version LegacyOnly requests in initialize; default 2025-11-25
}
type Report struct {
    Kind       string
    Outcome    string     // "modern" | "legacy" | "failed"
    Version    string
    Steps      []Step     // lines sent, lines received, time taken
    Violations []string   // MUSTs broken
    Warnings   []string   // SHOULDs broken
    Error      string
}
func Run(ctx context.Context, kind ClientKind, in io.Reader, out io.Writer, opts ClientOptions) Report
```

- **LegacyOnly**: `initialize` (`RequestVersion`) → `notifications/initialized` → `tools/list` (no `_meta`).
  - If the requested version is not a real one (2024-11-05, 2025-03-26, 2025-06-18, 2025-11-25) and comes back unchanged, Violations gets "echo" (knowledge).
- **Dual**: send `server/discover` (with `_meta`, 2026-07-28).
  - A result → modern `tools/list`.
  - `-32022` → continue with a `supported` version.
  - `-32020` or `-32021` → failed.
  - Anything else, or no answer within `StepTimeout` → `initialize` → `notifications/initialized` → `tools/list`.
- **ModernOnly**: `server/discover` → on a result, modern `tools/list`; otherwise failed (spec stdio: probing is RECOMMENDED even for modern-only clients, to fail deterministically).
- What is checked in modern answers:
  - Violations: `resultType` is `complete`; `server/discover` and `tools/list` carry `ttlMs >= 0` and `cacheScope ∈ {public, private}`; `supportedVersions` is an array.
  - Warnings: `_meta.serverInfo` is present.

### 6.3 `Expect` — the expected outcome

```go
func Expect(c ClientKind, s ServerKind) string // "modern" | "legacy" | "failed"
```

| Client \ Server | Legacy | Dual | ModernOnly |
|---|---|---|---|
| LegacyOnly | legacy | legacy | failed |
| Dual | legacy | modern | modern |
| ModernOnly | failed | modern | modern |

Basis: the nine rows of spec Versioning §Compatibility Matrix.

### 6.4 Use in consumers' tests

- To verify a migrated server, join its `ToolServer` and `probe.Run` with `io.Pipe`. For each of the three client kinds, check `Outcome == Expect(kind, ServerDual)` and `len(Violations) == 0`.
- To verify a migrated client, run `client.Open` and `ListTools` against each of the three `probe.Serve` kinds (Legacy in all three `UnknownBeforeInit` modes), and check the era matches `Expect(ClientDual, kind)`.
- The module's own tests carry the same combinations.

### 6.5 `cmd/mcpprobe`

```
mcpprobe server -era legacy|dual|modern [-unknown method-not-found|invalid-params|silent] [-log <file>]
mcpprobe client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect legacy|modern|failed] -- <command> [args…]
```

- `server` runs as a probe server on stdin and stdout, for a real client such as Claude Code to launch (knowledge "measure which era each client and server is in").
  - The record is appended to the `-log` file; without `-log` it goes to stderr (RFP §5: the given place, or stderr).
- `client` launches the command after `--` as a child (in its own process group, killed as a group at the end).
  - Each step's `StepTimeout` covers that step's write and its wait for the answer. On expiry the process group is killed (knowledge "a synchronous write to a child's stdin is unbounded").
  - If the child has exited, its exit status (`exit status N`, `signal: killed`) goes into `Report.Error` (knowledge "surface the child's exit status, not the pipe symptom"). `cmd.Wait` is called once, after the child's stdout has been read to the end.
  - The report is printed as JSON on stdout.
  - With `-expect`, an outcome that differs exits with status 1, and so do Violations.
- No distributed binaries; it is run with `go run github.com/nlink-jp/mcp/cmd/mcpprobe@<version>`.

### 6.6 Tests

- The nine pairings of probe servers and probe clients match `Expect` (the probes' self-consistency).
- Legacy's three `UnknownBeforeInit` modes.
- The record holds every line received and written.
- Echo detection (a fake server, built inside the test, that returns the requested version as is).

## 7. Where test oracles come from (summary)

| Subject | What decides the expected result |
|---|---|
| Each branch of `Inspect` and `Route` | The section each row cites (JSON-RPC 2.0; spec Messages, Versioning; legacy spec Lifecycle, Ping) |
| Version negotiation | ADR-030 §3; legacy spec §Version Negotiation; the knowledge echo entry |
| `ShapeResult`, result shapes | spec Messages §ResultType, Caching §Cacheable Results, `_meta` §Per-response |
| Cancellation | spec Cancellation §Behavior Requirements |
| `client.Open` | spec stdio §Backward Compatibility, Versioning §Backward Compatibility |
| Stuck writes | knowledge "a synchronous write to a child's stdin is unbounded" |
| `ValidateMarks`, encoding, headers | the examples and tables of spec streamable-http §Schema Extension, §Value Encoding, §Standard Request Headers |
| `Classify` | spec streamable-http §Backward Compatibility, Versioning §Compatibility Matrix |
| Probe pairings | spec Versioning §Compatibility Matrix (`Expect`) |

Cross-cutting:
- **Fuzz**: `FuzzReader`, `FuzzInspect`, `FuzzValidateMarks`, `FuzzEncodeValue`, in a short run (bounded `-fuzztime`) inside `make test`.
- **`-race`**: `make test` runs with `-race`.
- **Reference document**: `TestTheReferenceNamesEveryExportedName` (as in toml).
- **Dependencies**: a test checks that `go.mod` has no `require` (standard library only).
