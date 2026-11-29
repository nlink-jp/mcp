# mcp Reference Manual

> Version: 0.1.0

## Overview

`github.com/nlink-jp/mcp` is the MCP protocol layer of nlink-jp's MCP servers,
clients and relays, standard library only (`go 1.23`). Everything built on it
is **dual-era**: legacy peers open with `initialize` (2025-11-25, 2025-06-18,
2024-11-05); modern peers carry the version in each request's `_meta`
(2026-07-28). The rules behind every name below are in the
[detailed design](design.md); this manual says what each exported name is
and does.

```
go get github.com/nlink-jp/mcp
```

A tool server:

```go
s, err := server.New(server.Info{Server: mcp.Implementation{Name: "my-server", Version: version}}, server.Options{})
err = s.AddTool(server.Tool{Name: "lookup", Description: "…", InputSchema: schema},
	func(ctx context.Context, r *server.Request) (*server.Result, error) {
		// r.Arguments, r.Meta (jp.nlink/work_dir), r.Era, r.Version
		return &server.Result{Content: []json.RawMessage{block}}, nil
	})
err = s.Serve(ctx, os.Stdin, os.Stdout)
```

nlink-jp's own servers do not write this: they are built on
[nlink-jp/mcptool](https://github.com/nlink-jp/mcptool), which builds the
`ToolServer`, decodes the arguments and shapes the errors, and `check-org.sh`
refuses a `ToolServer` built elsewhere (organization ADR-031).

A client of a server process the consumer launched:

```go
conn, err := client.NewLineConn(stdout, stdin, kill, client.LineOptions{})
c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "my-agent", Version: version}})
tools, err := c.ListTools(ctx)
res, err := c.CallTool(ctx, "lookup", args, map[string]any{"jp.nlink/work_dir": dir})
```

## Package `github.com/nlink-jp/mcp`

What every package shares.

### Versions

`VersionModern2026_07_28`, `VersionLegacy2025_11_25`, `VersionLegacy2025_06_18`,
`VersionLegacy2024_11_05` — the protocol versions this layer speaks, as
strings. 2025-03-26 is not among them: it requires accepting JSON-RPC
batches.

### `ModernVersions() []string`

The modern versions, newest first (`["2026-07-28"]`). A new slice on every
call.

### `LegacyVersions() []string`

The legacy versions, newest first (`["2025-11-25", "2025-06-18", "2024-11-05"]`).
A new slice on every call.

### `type Era`

How a peer speaks: `EraLegacy` (opens with `initialize`) or `EraModern`
(per-request `_meta`).

### `(Era) String() string`

`"legacy"` or `"modern"`.

### `_meta` keys

`MetaProtocolVersion`, `MetaClientCapabilities`, `MetaClientInfo`,
`MetaLogLevel`, `MetaServerInfo` — the reserved `io.modelcontextprotocol/*`
keys.

### `type Implementation`

`{Name, Version}` of a client or a server (`clientInfo`, `serverInfo`).

### `type Error`

A JSON-RPC error object: `Code`, `Message`, `Data` (raw JSON, omitted when
nil).

### `(*Error) Error() string`

`"mcp error <code>: <message>"`.

### Error codes

JSON-RPC: `CodeParseError` (-32700), `CodeInvalidRequest` (-32600),
`CodeMethodNotFound` (-32601), `CodeInvalidParams` (-32602),
`CodeInternalError` (-32603). MCP 2026-07-28: `CodeHeaderMismatch` (-32020),
`CodeMissingRequiredClientCapability` (-32021),
`CodeUnsupportedProtocolVersion` (-32022).

### `IsModernErrorCode(code int) bool`

True for -32020, -32021 and -32022 only: the codes that mark a peer as
modern. Other codes in -32020..-32099 are undefined and mark nothing.

## Package `github.com/nlink-jp/mcp/wire`

One message per line, with a cap. Shared by server, client and relays.

### `DefaultMaxLine`

16 MiB, the cap used when none is given.

### `ErrLineTooLong`

A line over the cap. From a `NewReader` Reader it has been read through to its
newline and discarded, and the next `Next` reads the line after it; from a
`NewEndingReader` Reader the rest of the line was not read, and every later
`Next` returns `ErrLineTooLong` again.

### `type Reader`

Reads one line at a time, up to a cap.

### `NewReader(r io.Reader, max int) *Reader`

A Reader over r. `max <= 0` means `DefaultMaxLine`. An over-long line is
skipped and reading goes on (servers and relays).

### `NewEndingReader(r io.Reader, max int) *Reader`

A Reader over r whose reading ends at an over-long line: `Next` returns
`ErrLineTooLong` as soon as a line passes the cap, without reading the rest of
it, and for good after that. It reads no more than the cap plus 2 bytes and one
buffer fill, so a peer writing without a newline is seen to end at once. The
client's `LineConn` uses it. `max <= 0` means `DefaultMaxLine`.

### `(*Reader) Next() ([]byte, error)`

The next non-empty line, without its newline and trailing `\r`; blank lines
are skipped, a last line without a newline is returned. The slice is the
caller's. Errors: `io.EOF`, `ErrLineTooLong` (reading can continue from a
`NewReader` Reader, not from a `NewEndingReader` one), or the reader's own
error.

### `type Writer`

Writes one message per line; safe for concurrent use.

### `NewWriter(w io.Writer) *Writer`

A Writer over w.

### `(*Writer) Write(msg []byte) error`

Compacts msg, adds a newline and writes it in one `Write`. Invalid JSON is not
written; a short write is `io.ErrShortWrite`.

## Package `github.com/nlink-jp/mcp/server`

The server side: the lower layer (`Inspect`, `Frontend`, `ShapeResult`) that
relays use, and `ToolServer`, which tool servers use.

### `type Kind`

What a line holds: `KindInvalid`, `KindRequest`, `KindNotification`,
`KindResponse`.

### `type Incoming`

One inspected line: `Kind`, `ID` (raw, compacted), `Method`, `Params`, `Meta`
(`params._meta`), `Modern` (a modern request key is present), `Version`, and
`Problem` (the error to return, for `KindInvalid`).

### `Inspect(line []byte) Incoming`

Reads one line (design §3.2). Never panics. Not JSON is -32700; a batch,
a non-object, a wrong `jsonrpc`, a non-string `method`, a null or
non-string/non-integer id are -32600; non-object `params` or `_meta` on a
request is -32602, except on `initialize`. A notification with a bad method is
dropped as a notification.

### `ErrorReply(id json.RawMessage, e *mcp.Error) []byte`

The one-line error response; an empty id becomes `null`.

### `type Info`

What the protocol's own answers carry: `Server` (serverInfo), `Instructions`,
`Capabilities` (raw; default `{"tools":{}}`), `TTLMillis` (default 300000),
`CacheScope` (default `"private"`; `"public"` or `"private"`).

### `type Frontend`

The era-selection state machine of design §3.3; safe for concurrent use.

### `NewFrontend(info Info) (*Frontend, error)`

A Frontend. A negative TTL, another cache scope, or non-object capabilities
is an error.

### `(*Frontend) SetInfo(info Info) error`

Replaces the info from the next answer on (a relay learning it from its
upstream). Checked as in `NewFrontend`.

### `(*Frontend) Initialized() (bool, string)`

Whether `initialize` was received, and the version the latest one negotiated.

### `(*Frontend) Route(in Incoming) (out Incoming, reply []byte, mine bool)`

Handles one inspected line. A non-nil `reply` is to be written. `mine` hands
the message to the caller: requests other than `initialize`,
`server/discover` and `ping` once their era and version are checked, and
`notifications/cancelled`. Legacy `initialize` gets the requested version if
it is on `LegacyVersions()`, otherwise 2025-11-25; a modern request is
checked version first (-32022 with `supported` and `requested`), then
`clientCapabilities` and `clientInfo` (-32602); a legacy request before
`initialize` is -32602; `ping` is `{}` in legacy and -32601 in modern.

### `ShapeResult(in Incoming, info Info, result json.RawMessage) ([]byte, error)`

For a modern request, adds `resultType: "complete"` and `_meta.serverInfo` to
a result object; for legacy, returns it unchanged. A non-object result, a
non-object `_meta` or an existing `resultType` is an error.

### `type Tool`

A tool definition: `Name`, `Title`, `Description`, `InputSchema` (required),
`OutputSchema`, `Annotations`.

### `type Request`

What a handler receives: `Name`, `Arguments` (`{}` when absent), `Meta` (the
whole `_meta`), `Era`, `Version`.

### `type Result`

What a handler returns: `Content` (each block's JSON), `StructuredContent`,
`IsError`. A tool failure is a Result with `IsError`.

### `type Handler`

`func(ctx, *Request) (*Result, error)`. ctx ends on `notifications/cancelled`
and at shutdown. An error, or a panic, is answered with -32603 "internal
error"; its text is logged, never sent.

### `type Options`

`MaxLine` (16 MiB), `Workers` (1; at most 64), `QueueDepth` (256),
`ShutdownGrace` (5s), `Logger`. A server whose cleanup has a bound of its own
(a handler that removes a container after a cancellation, say) may set
`ShutdownGrace` above that bound; left shorter, `Serve` returns, the process
ends, and the cleanup is cut short.

### `type ToolServer`

The dual-era stdio tool server.

### `New(info Info, opts Options) (*ToolServer, error)`

A ToolServer; checks info and opts.

### `(*ToolServer) AddTool(t Tool, h Handler) error`

Registers a tool. Refused: a name that is not 1–128 of `A-Z a-z 0-9 _ - .`,
a duplicate, an `inputSchema` that is not an object with `"type": "object"`,
invalid x-mcp-header marks, a non-object output schema or annotations, a nil
handler, any call after `Serve`.

### `(*ToolServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error`

Serves until in ends, ctx is cancelled or a write fails (nil for the first
two, the write error otherwise). `tools/list` in registration order;
`tools/call` queued for the workers, -32603 "server busy" when the queue is
full; an unknown tool -32602; a cancelled call writes nothing. At EOF of in,
the queued and running calls are answered before it returns; on ctx
cancellation or a failed write they are cancelled and not answered, waiting up
to `ShutdownGrace`. A nil in or out is an error. Call once.

## Package `github.com/nlink-jp/mcp/client`

The client side. Launching, sandboxing and killing the server stay with the
consumer.

### `type Conn`

Sends and receives one message at a time: `Send(ctx, msg)`, `Recv()`,
`Close()`. `NewLineConn` is the stdio one; a relay may fit its HTTP to it
(design §5.5).

### `ErrNotSent`

The request never reached the peer; a retry is safe. Test with `errors.Is`.

### `ErrLineTooLong`

An alias of `wire.ErrLineTooLong`, returned by a `LineConn`'s `Recv`.

### `type LineOptions`

`MaxLine` (16 MiB).

### `NewLineConn(r io.Reader, w io.WriteCloser, abort func(), opts LineOptions) (Conn, error)`

The stdio Conn over the child's stdout (r) and stdin (w). `Send`'s deadline
covers the lock wait and the write; when a started write runs past it,
`abort` (the kill) is called — once per Conn — and `ErrNotSent` returned;
after that every `Send` is `ErrNotSent`. A nil abort or stream is an error.

### `ErrClosed`, `ErrNoCommonVersion`, `ErrUnknownResultType`

Reading from the server ended (wraps the cause); no version in common; a
`resultType` other than absent or `complete` (`input_required` included).

### `type Options`

`Client` (clientInfo), `ProbeTimeout` (5s), `RefuseTimeout` (5s),
`CancelNotice` (false), `CancelTimeout` (1s), `MaxToolPages` (100),
`MaxTools` (5000), `Logger`.

### `type Client`

An open connection to one server process.

### `Open(ctx context.Context, conn Conn, opts Options) (*Client, error)`

Probes with `server/discover`. A DiscoverResult with a common modern version
is modern; -32022 is retried once with a `supported` version; -32020 or
-32021 fails; anything else, or no answer within `ProbeTimeout`, falls back
to `initialize` (any answered version string is accepted) and
`notifications/initialized`. The peer exiting or ctx expiring fails without
fallback. `initialize` is never cancelled.

### `(*Client) Era() mcp.Era`, `(*Client) Version() string`

The era and version in use.

### `(*Client) Server() mcp.Implementation`, `(*Client) Instructions() string`, `(*Client) Capabilities() json.RawMessage`

What the server said about itself.

### `type Tool`

A listed tool: `Name`, `Title`, `Description`, `InputSchema`, `Raw` (the
definition as sent).

### `type ToolList`

`Tools`, `TTLMillis` (the first page's; negative reads as 0), `HasTTL`.

### `(*Client) ListTools(ctx context.Context) (*ToolList, error)`

Follows `nextCursor`; fails past `MaxToolPages`, on a repeated cursor, or
past `MaxTools`.

### `type ToolResult`

`Content` (blocks, uninterpreted), `StructuredContent`, `IsError`.

### `(*Client) CallTool(ctx context.Context, name string, args any, meta map[string]any) (*ToolResult, error)`

Calls a tool. nil args send `{}`; a `json.RawMessage` is sent as is. meta adds
`_meta` keys; an `io.modelcontextprotocol/` key is refused (`ErrNotSent`).
One ctx covers the write and the wait; with `CancelNotice`, an expired call
sends `notifications/cancelled`.

### `(*Client) Done() <-chan struct{}`, `(*Client) Err() error`

Closed when reading ended; why (nil before).

### `(*Client) Close() error`

Closes the server's stdin.

## Package `github.com/nlink-jp/mcp/httpwire`

A relay's Streamable HTTP upstream face. The transfer itself stays in the
relay.

### Header names

`HeaderProtocolVersion` (`MCP-Protocol-Version`), `HeaderMethod`
(`Mcp-Method`), `HeaderName` (`Mcp-Name`), `HeaderParamPrefix`
(`Mcp-Param-`).

### `EncodeValue(s string) string`

s unchanged when it is a plain header-safe value; otherwise, or when it looks
like the sentinel, `=?base64?{Base64}?=`.

### `ErrUnmirrorable`

An argument that cannot go into a header: an object, an array, a fraction,
or an integer outside ±(2^53−1).

### `ParamValue(v json.RawMessage) (s string, present bool, err error)`

An argument's header string: a string as is, an integer in decimal (`42.0`
and `1e3` included), `true`/`false`. `null` is `present == false`.

### `type Mark`

An x-mcp-header mark: `Path` (the chain of properties keys) and `Header`.

### `ValidateMarks(inputSchema json.RawMessage) ([]Mark, error)`

Checks every mark: reached through `properties` alone (not the root, not
under `items`, composition, conditionals, `$defs`/`definitions`,
`dependencies`, …), a non-empty token, a string/integer/boolean type
(optionally with null), unique ignoring case; nesting at most 128. An error
means an HTTP client must drop the tool.

### `type Schemas`

`Marks(tool) ([]Mark, bool)`: the marks of a tool, when known.

### `RequestHeaders(body []byte, legacyVersion string, s Schemas) (http.Header, error)`

A modern message gets `MCP-Protocol-Version`, `Mcp-Method`, `Mcp-Name` (for
`tools/call`, `prompts/get`, `resources/read`) and `Mcp-Param-*` for the
tool's marks (absent or null values send none). A legacy message gets only
`MCP-Protocol-Version: legacyVersion`, never on `initialize`.

### `type Rejection`

A tool removed from a `tools/list` result: `Tool`, `Reason`.

### `type Tracker`

The upstream face's state; safe for concurrent use.

### `NewTracker() *Tracker`

An empty Tracker.

### `(*Tracker) Outgoing(body []byte) (http.Header, error)`

Remembers an outgoing request (at most 1024, the oldest evicted) and returns
its headers.

### `(*Tracker) Incoming(body []byte) ([]byte, []Rejection, error)`

An answer to `initialize` teaches the legacy version. An answer to a modern
`tools/list` loses tools with invalid marks, or past 5000, and the rest's
marks are remembered (a page without cursor replaces them). Otherwise the
body comes back byte for byte.

### `(*Tracker) LegacyVersion() string`, `(*Tracker) Marks(tool string) ([]Mark, bool)`

The learned version; the learned marks.

### `(*Tracker) IsEraProbe(id json.RawMessage) bool`

True when the remembered request with this id is the modern probe
(`server/discover`); false for an id not remembered and for any other request.
It removes nothing, so call it before `Incoming`. A relay can log that a legacy
upstream refused the probe without reading the method itself (organization
ADR-031 §4).

### `type OutcomeKind`

`Deliver`, `Accepted`, `Stream`, `Synthesized`, `Drop`.

### `type Outcome`

`Kind`, `Body`, `Modern` (a recognized modern error, or a 404 with -32601;
for logs only).

### `Classify(id json.RawMessage, status int, contentType string, body []byte) Outcome`

202 or an empty 2xx is Accepted; SSE is Stream; JSON is Deliver. A non-2xx
JSON-RPC error body is Deliver with its id set to `id` (no other value changes;
whitespace and member order may; HTML characters are not escaped); anything else is a
synthesized -32603 (so a dual-era client falls back). When `id` is not valid
JSON, a synthesized error carries a `null` id, and a delivered error body is
the upstream's as it came (with the upstream's id). A failed notification
POST is Drop.

## Package `github.com/nlink-jp/mcp/probe`

Probe servers and clients written from the specification text; they import
nothing of this module.

### `type ServerKind`

`ServerLegacy`, `ServerDual`, `ServerModernOnly`.

### `(ServerKind) String() string`

`"legacy"`, `"dual"`, `"modern"`.

### `type ServerOptions`

`UnknownBeforeInit` (legacy only: `"method-not-found"`, `"invalid-params"`,
`"silent"`), `Log` (one JSON line per line received or written).

### `Serve(ctx context.Context, kind ServerKind, in io.Reader, out io.Writer, opts ServerOptions) error`

Runs a probe server with one tool, `probe_echo`, until in ends or ctx is
cancelled.

### `type ClientKind`

`ClientLegacyOnly`, `ClientDual`, `ClientModernOnly`.

### `(ClientKind) String() string`

`"legacy"`, `"dual"`, `"modern"`.

### `type ClientOptions`

`StepTimeout` (5s, covering each write and wait), `RequestVersion` (legacy
only; default 2025-11-25).

### `type Step`

One exchange: `Sent`, `Received`, `Millis`, `Note`.

### `type Report`

`Kind`, `Outcome` (`"modern"`, `"legacy"`, `"failed"`), `Version`, `Steps`,
`Violations` (MUSTs broken, the version echo included), `Warnings` (SHOULDs),
`Error`.

### `Run(ctx context.Context, kind ClientKind, in io.Reader, out io.Writer, opts ClientOptions) Report`

Drives a probe client against a server whose stdout is in and stdin is out:
the opening and `tools/list`.

### `Expect(c ClientKind, s ServerKind) string`

The outcome the specification's compatibility matrix gives.

## Command `mcpprobe`

`go run github.com/nlink-jp/mcp/cmd/mcpprobe@<version>`:

- `server -era legacy|dual|modern [-unknown …] [-log FILE]` — a probe server
  on stdin/stdout; the record goes to FILE (appended) or stderr.
- `client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect …] -- COMMAND [ARGS…]`
  — launches COMMAND in its own process group, prints the report as JSON,
  exits 1 on a different `-expect` or a violation, 2 on a usage error.
