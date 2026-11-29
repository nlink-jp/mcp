# mcp リファレンスマニュアル

> Version: 0.1.0

## 概要

`github.com/nlink-jp/mcp` は、nlink-jp の MCP サーバー・クライアント・中継のプロトコル層です。標準ライブラリだけで書いています（`go 1.23`）。これを使う実装は、すべて**両時代対応**になります。旧方式の相手は `initialize` で開き（2025-11-25・2025-06-18・2024-11-05）、新方式の相手は要求ごとの `_meta` に版を載せます（2026-07-28）。以下の各名前の規則は[詳細設計](design.ja.md)にあります。このマニュアルは、公開する名前がそれぞれ何で、何をするかを書きます。

```
go get github.com/nlink-jp/mcp
```

ツールサーバー:

```go
s, err := server.New(server.Info{Server: mcp.Implementation{Name: "my-server", Version: version}}, server.Options{})
err = s.AddTool(server.Tool{Name: "lookup", Description: "…", InputSchema: schema},
	func(ctx context.Context, r *server.Request) (*server.Result, error) {
		// r.Arguments, r.Meta (jp.nlink/work_dir), r.Era, r.Version
		return &server.Result{Content: []json.RawMessage{block}}, nil
	})
err = s.Serve(ctx, os.Stdin, os.Stdout)
```

nlink-jp のサーバーは、これを自分で書きません。`ToolServer` を組み立て、引数を読み、誤りの形を整える
[nlink-jp/mcptool](https://github.com/nlink-jp/mcptool) に載せます。ほかで組み立てた `ToolServer` は
`check-org.sh` が断ります（組織 ADR-031）。

利用側が起動したサーバーのプロセスへのクライアント:

```go
conn, err := client.NewLineConn(stdout, stdin, kill, client.LineOptions{})
c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "my-agent", Version: version}})
tools, err := c.ListTools(ctx)
res, err := c.CallTool(ctx, "lookup", args, map[string]any{"jp.nlink/work_dir": dir})
```

## Package `github.com/nlink-jp/mcp`

すべてのパッケージが共有するもの。

### 版

`VersionModern2026_07_28`、`VersionLegacy2025_11_25`、`VersionLegacy2025_06_18`、`VersionLegacy2024_11_05` — この層が話す版の文字列。2025-03-26 は含みません（JSON-RPC バッチの受信が必須のため）。

### `ModernVersions() []string`

新方式の版。新しい順（`["2026-07-28"]`）。呼ぶたびに新しいスライスを返します。

### `LegacyVersions() []string`

旧方式の版。新しい順（`["2025-11-25", "2025-06-18", "2024-11-05"]`）。呼ぶたびに新しいスライスを返します。

### `type Era`

相手の話し方。`EraLegacy`（`initialize` で開く）か `EraModern`（要求ごとの `_meta`）。

### `(Era) String() string`

`"legacy"` か `"modern"`。

### `_meta` のキー

`MetaProtocolVersion`、`MetaClientCapabilities`、`MetaClientInfo`、`MetaLogLevel`、`MetaServerInfo` — 予約された `io.modelcontextprotocol/*` のキー。

### `type Implementation`

クライアントまたはサーバーの `{Name, Version}`（`clientInfo`・`serverInfo`）。

### `type Error`

JSON-RPC のエラーオブジェクト。`Code`、`Message`、`Data`（生の JSON。nil なら省く）。

### `(*Error) Error() string`

`"mcp error <code>: <message>"`。

### エラーコード

JSON-RPC: `CodeParseError`（-32700）、`CodeInvalidRequest`（-32600）、`CodeMethodNotFound`（-32601）、`CodeInvalidParams`（-32602）、`CodeInternalError`（-32603）。MCP 2026-07-28: `CodeHeaderMismatch`（-32020）、`CodeMissingRequiredClientCapability`（-32021）、`CodeUnsupportedProtocolVersion`（-32022）。

### `IsModernErrorCode(code int) bool`

-32020・-32021・-32022 のときだけ真。相手を新方式と見なすコードです。-32020〜-32099 の他のコードは定義されておらず、何の印にもなりません。

## Package `github.com/nlink-jp/mcp/wire`

上限つきの 1 行 1 メッセージ。サーバー・クライアント・中継が共有します。

### `DefaultMaxLine`

16 MiB。上限を渡さなかったときの値。

### `ErrLineTooLong`

上限を超えた行。`NewReader` の Reader では改行まで読んで捨ててあり、次の `Next` はその次の行を読みます。`NewEndingReader` の Reader では行の残りを読んでおらず、以後の `Next` もすべて `ErrLineTooLong` を返します。

### `type Reader`

上限まで、1 行ずつ読みます。

### `NewReader(r io.Reader, max int) *Reader`

r の上の Reader。`max <= 0` は `DefaultMaxLine`。長すぎる行は読み捨てて読み続けます（サーバーと中継）。

### `NewEndingReader(r io.Reader, max int) *Reader`

長すぎる行で読むのを終える、r の上の Reader。行が上限を超えた時点で、その行の残りを読まずに `ErrLineTooLong` を返し、以後もずっと返します。読む量は上限＋2 バイトとバッファ 1 回分までなので、改行を書かずに出し続ける相手でも、すぐに終わりが分かります。クライアントの `LineConn` が使います。`max <= 0` は `DefaultMaxLine`。

### `(*Reader) Next() ([]byte, error)`

次の空でない行を、改行と末尾の `\r` を除いて返します。空行は飛ばし、改行の無い最後の行も返します。返すスライスは呼ぶ側のものです。エラーは `io.EOF`、`ErrLineTooLong`（`NewReader` の Reader なら読み続けられる。`NewEndingReader` の Reader では読めない）、元のリーダーのエラー。

### `type Writer`

1 行 1 メッセージで書きます。複数のゴルーチンから呼べます。

### `NewWriter(w io.Writer) *Writer`

w の上の Writer。

### `(*Writer) Write(msg []byte) error`

msg を詰め、改行を足し、1 回の `Write` で書きます。不正な JSON は書きません。書き切れなければ `io.ErrShortWrite`。

## Package `github.com/nlink-jp/mcp/server`

サーバー側。中継が使う下位層（`Inspect`・`Frontend`・`ShapeResult`）と、ツールサーバーが使う `ToolServer`。

### `type Kind`

行の中身の種類。`KindInvalid`、`KindRequest`、`KindNotification`、`KindResponse`。

### `type Incoming`

読んだ 1 行。`Kind`、`ID`（生のまま詰めたもの）、`Method`、`Params`、`Meta`（`params._meta`）、`Modern`（新方式の要求キーがある）、`Version`、`Problem`（`KindInvalid` のとき返すエラー）。

### `Inspect(line []byte) Incoming`

1 行を読みます（詳細設計 §3.2）。panic しません。JSON でなければ -32700。バッチ・オブジェクトでないもの・`jsonrpc` の誤り・文字列でない `method`・null や文字列でも整数でもない id は -32600。要求の `params` や `_meta` がオブジェクトでなければ -32602（`initialize` を除く）。method の壊れた通知は、通知として捨てます。

### `ErrorReply(id json.RawMessage, e *mcp.Error) []byte`

1 行のエラー応答。空の id は `null`。

### `type Info`

プロトコル自身の応答に載せるもの。`Server`（serverInfo）、`Instructions`、`Capabilities`（生。既定 `{"tools":{}}`）、`TTLMillis`（既定 300000）、`CacheScope`（既定 `"private"`。`"public"` か `"private"`）。

### `type Frontend`

詳細設計 §3.3 の時代の選択の状態機械。複数のゴルーチンから呼べます。

### `NewFrontend(info Info) (*Frontend, error)`

Frontend を作ります。負の TTL、他のキャッシュの範囲、オブジェクトでない capabilities はエラー。

### `(*Frontend) SetInfo(info Info) error`

次の応答から使う info を差し替えます（上流から知る中継のため）。`NewFrontend` と同じ検査をします。

### `(*Frontend) Initialized() (bool, string)`

`initialize` を受けたか、最後の `initialize` で決まった版。

### `(*Frontend) Route(in Incoming) (out Incoming, reply []byte, mine bool)`

読んだ 1 行を扱います。`reply` が nil でなければ書きます。`mine` は呼ぶ側に渡すもので、`initialize`・`server/discover`・`ping` 以外の要求（時代と版の検査の後）と `notifications/cancelled` です。旧方式の `initialize` には、求められた版が `LegacyVersions()` にあればその版を、なければ 2025-11-25 を返します。新方式の要求は版を先に検査し（-32022。`supported` と `requested` 付き）、続けて `clientCapabilities` と `clientInfo` を検査します（-32602）。`initialize` の前の旧方式の要求は -32602。`ping` は旧方式で `{}`、新方式で -32601。

### `ShapeResult(in Incoming, info Info, result json.RawMessage) ([]byte, error)`

新方式の要求なら、結果のオブジェクトに `resultType: "complete"` と `_meta.serverInfo` を足します。旧方式ならそのまま返します。オブジェクトでない結果、オブジェクトでない `_meta`、すでにある `resultType` はエラー。

### `type Tool`

ツールの定義。`Name`、`Title`、`Description`、`InputSchema`（必須）、`OutputSchema`、`Annotations`。

### `type Request`

ハンドラが受けるもの。`Name`、`Arguments`（無ければ `{}`）、`Meta`（`_meta` 全体）、`Era`、`Version`。

### `type Result`

ハンドラが返すもの。`Content`（各ブロックの JSON）、`StructuredContent`、`IsError`。ツールの失敗は `IsError` の Result で返します。

### `type Handler`

`func(ctx, *Request) (*Result, error)`。ctx は `notifications/cancelled` と終了で取り消されます。error と panic には -32603「internal error」で答えます。その文面はログにだけ出し、相手には送りません。

### `type Options`

`MaxLine`（16 MiB）、`Workers`（1、最大 64）、`QueueDepth`（256）、`ShutdownGrace`（5s）、`Logger`。後片づけに上限を持つサーバー（ハンドラが取り消しの後にコンテナを消すなど）は、`ShutdownGrace` をその上限より長くしてかまいません。短いままだと、`Serve` が戻ってプロセスが終わり、後片づけが途中で切れます。

### `type ToolServer`

両時代対応の stdio のツールサーバー。

### `New(info Info, opts Options) (*ToolServer, error)`

ToolServer を作ります。info と opts を検査します。

### `(*ToolServer) AddTool(t Tool, h Handler) error`

ツールを登録します。拒むもの: `A-Z a-z 0-9 _ - .` の 1〜128 文字でない名前、重複、`"type": "object"` のオブジェクトでない `inputSchema`、不正な x-mcp-header の印、オブジェクトでない出力スキーマや annotations、nil のハンドラ、`Serve` の後の呼び出し。

### `(*ToolServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error`

in が終わる、ctx が取り消される、書き込みが失敗する、のどれかまで答えます（前の 2 つは nil、最後は書き込みのエラー）。`tools/list` は登録順。`tools/call` は作業者の列に積み、列が一杯なら -32603「server busy」。知らないツールは -32602。取り消した呼び出しには何も書きません。in が EOF になったら、列の呼び出しと実行中の呼び出しに答えてから戻ります。ctx の取り消しか書き込みの失敗では、それらを取り消して答えず、`ShutdownGrace` まで待ちます。in か out が nil ならエラーです。呼ぶのは 1 回だけです。

## Package `github.com/nlink-jp/mcp/client`

クライアント側。サーバーの起動・サンドボックス・kill は利用側に残ります。

### `type Conn`

メッセージを 1 つずつ送り受けする口。`Send(ctx, msg)`、`Recv()`、`Close()`。stdio 用は `NewLineConn`。中継は自分の HTTP をこれに合わせられます（詳細設計 §5.5）。

### `ErrNotSent`

要求は相手に届いていません。再試行してかまいません。`errors.Is` で確かめます。

### `ErrLineTooLong`

`wire.ErrLineTooLong` の別名。`LineConn` の `Recv` が返します。

### `type LineOptions`

`MaxLine`（16 MiB）。

### `NewLineConn(r io.Reader, w io.WriteCloser, abort func(), opts LineOptions) (Conn, error)`

子の stdout（r）と stdin（w）の上の stdio の Conn。`Send` の期限はロック待ちと書き込みの両方を覆います。始まった書き込みが期限を過ぎると、`abort`（kill）を呼び（Conn ごとに 1 回）、`ErrNotSent` を返します。以後の `Send` はすべて `ErrNotSent`。nil の abort やストリームはエラー。

### `ErrClosed`、`ErrNoCommonVersion`、`ErrUnknownResultType`

サーバーからの読み取りが終わった（原因を包む）。共通の版が無い。`resultType` が無いか `complete` 以外（`input_required` を含む）。

### `type Options`

`Client`（clientInfo）、`ProbeTimeout`（5s）、`RefuseTimeout`（5s）、`CancelNotice`（false）、`CancelTimeout`（1s）、`MaxToolPages`（100）、`MaxTools`（5000）、`Logger`。

### `type Client`

1 つのサーバープロセスへの開いたつなぎ。

### `Open(ctx context.Context, conn Conn, opts Options) (*Client, error)`

`server/discover` で探ります。共通の新方式の版を持つ DiscoverResult なら新方式。-32022 なら `supported` の版で 1 回だけ探り直します。-32020・-32021 なら失敗。それ以外、または `ProbeTimeout` の内に応答が無ければ、`initialize`（答えられた版の文字列はどれでも受け入れる）と `notifications/initialized` で旧方式に戻ります。相手の終了や ctx の期限切れでは、戻らずに失敗します。`initialize` は取り消しません。

### `(*Client) Era() mcp.Era`、`(*Client) Version() string`

使っている時代と版。

### `(*Client) Server() mcp.Implementation`、`(*Client) Instructions() string`、`(*Client) Capabilities() json.RawMessage`

サーバーが自分について言ったこと。

### `type Tool`

一覧のツール。`Name`、`Title`、`Description`、`InputSchema`、`Raw`（送られたままの定義）。

### `type ToolList`

`Tools`、`TTLMillis`（最初のページの値。負なら 0）、`HasTTL`。

### `(*Client) ListTools(ctx context.Context) (*ToolList, error)`

`nextCursor` をたどります。`MaxToolPages` を超える、同じカーソルが繰り返される、`MaxTools` を超える、のどれかで失敗します。

### `type ToolResult`

`Content`（解釈しないブロック）、`StructuredContent`、`IsError`。

### `(*Client) CallTool(ctx context.Context, name string, args any, meta map[string]any) (*ToolResult, error)`

ツールを呼びます。nil の args は `{}` を送り、`json.RawMessage` はそのまま送ります。meta は `_meta` のキーを足します。`io.modelcontextprotocol/` のキーは拒みます（`ErrNotSent`）。1 つの ctx が書き込みと応答待ちを覆います。`CancelNotice` なら、期限切れの呼び出しに `notifications/cancelled` を送ります。

### `(*Client) Done() <-chan struct{}`、`(*Client) Err() error`

読み取りが終わると閉じます。その理由（終わる前は nil）。

### `(*Client) Close() error`

サーバーの stdin を閉じます。

## Package `github.com/nlink-jp/mcp/httpwire`

中継の Streamable HTTP の上流側。通信そのものは中継に残ります。

### ヘッダ名

`HeaderProtocolVersion`（`MCP-Protocol-Version`）、`HeaderMethod`（`Mcp-Method`）、`HeaderName`（`Mcp-Name`）、`HeaderParamPrefix`（`Mcp-Param-`）。

### `EncodeValue(s string) string`

ヘッダとして安全な素の値ならそのまま。そうでないか、哨兵に見える値なら `=?base64?{Base64}?=`。

### `ErrUnmirrorable`

ヘッダに写せない引数。オブジェクト、配列、端数のある数、±(2^53−1) の外の整数。

### `ParamValue(v json.RawMessage) (s string, present bool, err error)`

引数のヘッダの文字列。文字列はそのまま、整数は 10 進（`42.0` や `1e3` も）、`true`・`false`。`null` は `present == false`。

### `type Mark`

x-mcp-header の印。`Path`（properties のキーの並び）と `Header`。

### `ValidateMarks(inputSchema json.RawMessage) ([]Mark, error)`

すべての印を検査します。`properties` だけで届く（根でなく、`items`・合成・条件・`$defs`/`definitions`・`dependencies` などの下でない）、空でない token、string・integer・boolean の型（null との組も可）、大文字小文字を無視して一意、入れ子は 128 まで。エラーは、HTTP のクライアントがそのツールを除かなければならないことを意味します。

### `type Schemas`

`Marks(tool) ([]Mark, bool)`。分かっていれば、そのツールの印。

### `RequestHeaders(body []byte, legacyVersion string, s Schemas) (http.Header, error)`

新方式のメッセージには `MCP-Protocol-Version`、`Mcp-Method`、`Mcp-Name`（`tools/call`・`prompts/get`・`resources/read`）、ツールの印の `Mcp-Param-*`（値が無い・null なら付けない）。旧方式のメッセージには `MCP-Protocol-Version: legacyVersion` だけ。`initialize` には付けません。

### `type Rejection`

`tools/list` の結果から除いたツール。`Tool`、`Reason`。

### `type Tracker`

上流側の状態。複数のゴルーチンから呼べます。

### `NewTracker() *Tracker`

空の Tracker。

### `(*Tracker) Outgoing(body []byte) (http.Header, error)`

出ていく要求を覚え（1024 まで。古いものから捨てる）、そのヘッダを返します。

### `(*Tracker) Incoming(body []byte) ([]byte, []Rejection, error)`

`initialize` への応答から旧方式の版を覚えます。新方式の `tools/list` への応答からは、印が不正なツールと 5000 を超えたツールを除き、残りの印を覚えます（cursor の無いページで入れ替え）。それ以外は本文をそのまま返します。

### `(*Tracker) LegacyVersion() string`、`(*Tracker) Marks(tool string) ([]Mark, bool)`

覚えた版。覚えた印。

### `(*Tracker) IsEraProbe(id json.RawMessage) bool`

覚えている id の要求が新方式の探り（`server/discover`）なら true。覚えていない id とほかの要求には false。何も外さないので、`Incoming` より前に呼びます。旧方式の上流が探りを断ったことを、method を自分で読まずにログに書けます（組織 ADR-031 §4）。

### `type OutcomeKind`

`Deliver`、`Accepted`、`Stream`、`Synthesized`、`Drop`。

### `type Outcome`

`Kind`、`Body`、`Modern`（認められる新方式のエラー、または 404 と -32601 の組。ログ用）。

### `Classify(id json.RawMessage, status int, contentType string, body []byte) Outcome`

202 や空の 2xx は Accepted、SSE は Stream、JSON は Deliver。2xx 以外の JSON-RPC のエラー本文は、id を `id` に直して Deliver（ほかの値は変えません。空白とメンバーの順は変わることがあります。HTML の文字は逃がしません）。それ以外は作った -32603（両対応のクライアントが旧方式に戻れるように）。渡された `id` が JSON として読めないときは、作るエラーの id を `null` にし、届けるエラーの本文は上流のもの（上流の id のまま）を返します。通知の POST の失敗は Drop。

## Package `github.com/nlink-jp/mcp/probe`

仕様の文から書いた探りのサーバーとクライアント。このモジュールのものを何も取り込みません。

### `type ServerKind`

`ServerLegacy`、`ServerDual`、`ServerModernOnly`。

### `(ServerKind) String() string`

`"legacy"`、`"dual"`、`"modern"`。

### `type ServerOptions`

`UnknownBeforeInit`（Legacy のみ。`"method-not-found"`・`"invalid-params"`・`"silent"`）、`Log`（受けた行・書いた行ごとに 1 行の JSON）。

### `Serve(ctx context.Context, kind ServerKind, in io.Reader, out io.Writer, opts ServerOptions) error`

ツール `probe_echo` を 1 つ持つ探りのサーバーを、in が終わるか ctx が取り消されるまで動かします。

### `type ClientKind`

`ClientLegacyOnly`、`ClientDual`、`ClientModernOnly`。

### `(ClientKind) String() string`

`"legacy"`、`"dual"`、`"modern"`。

### `type ClientOptions`

`StepTimeout`（5s。各段の書き込みと応答待ちを覆う）、`RequestVersion`（Legacy のみ。既定 2025-11-25）。

### `type Step`

1 つのやり取り。`Sent`、`Received`、`Millis`、`Note`。

### `type Report`

`Kind`、`Outcome`（`"modern"`・`"legacy"`・`"failed"`）、`Version`、`Steps`、`Violations`（MUST に反したもの。版の echo を含む）、`Warnings`（SHOULD）、`Error`。

### `Run(ctx context.Context, kind ClientKind, in io.Reader, out io.Writer, opts ClientOptions) Report`

stdout が in、stdin が out のサーバーに対して探りのクライアントを動かします。開き方と `tools/list`。

### `Expect(c ClientKind, s ServerKind) string`

仕様の互換性表が与える結果。

## Command `mcpprobe`

`go run github.com/nlink-jp/mcp/cmd/mcpprobe@<版>`:

- `server -era legacy|dual|modern [-unknown …] [-log FILE]` — stdin・stdout の探りのサーバー。記録は FILE（追記）か stderr へ。
- `client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect …] -- COMMAND [ARGS…]` — COMMAND を自分のプロセスグループで起動し、報告を JSON で出します。`-expect` と違うか違反があれば終了コード 1、使い方の誤りは 2。
