# 詳細設計: mcp

> Date: 2026-11-27
> Status: 承認済み（2026-11-27。判断 13・14 を含む）
> 上位文書: [architecture.ja.md](architecture.ja.md)、[mcp-rfp.ja.md](mcp-rfp.ja.md)
> 仕様の版: コミット 2bbace5 の `2026-07-28` と `2025-11-25`。以下で「仕様 X」は 2026-07-28 の X 章、「旧仕様 X」は 2025-11-25 の X 章を指す

名前は設計上の名前である。実装で変えるなら、この文書を先に直す（ADR-029 §3）。

## 1. 共通の取り決め

- **JSON**: `encoding/json` を使う。受け取った値は `json.RawMessage` のまま運び、意味を読む箇所でだけ型に読む。書き出す前に詰める（`json.Compact`）。1 メッセージは必ず 1 行になる。
- **書き出しのエンコーダ** *（2026-11-28 足す）*: メッセージは、HTML の文字（`<`・`>`・`&`）を逃がさないエンコーダ 1 つ（`internal/jsonw`）で書く。`json.Marshal` は `json.RawMessage` の中身まで `\u003c` などに書き換える。そのため、受け取った id や上流のツールの説明が、届いたバイトのまま返らなかった（実測: id `"a<b&c"` が `"a\u003cb\u0026c"` で返った）。`client`・`server`・`httpwire`・`wire` の試験でないコードは `json.Marshal` を呼ばない。これはアーキテクチャの試験で確かめる（`probe` は仕様の文から独立に書くので外す）。書き出すバイトは、空白を詰めることと、組み直したオブジェクトのメンバーの順を除き、受け取ったときのままである。ただし、Go の encoding/json が jsonv2 で組まれたツールチェーン（Go 1.27 の既定）では、`json.RawMessage` の中の生の U+2028・U+2029 が `\u2028`・`\u2029` に書き換わる（`json.Marshal` も同じ。値は同じ。2026-11-28 の独立検証が go1.27.4 で実測）。
- **id**: 受け取った `id` は生の JSON のまま、そのまま返す。比べるときは、`json.Compact` した文字列で比べる。`null` の id、文字列でも整数でもない id（小数・真偽・オブジェクトなど）は不正とする（仕様 Messages: string or integer、MUST NOT be null）。
- **文言の上限**: エラーの文言に、相手から受けた値（メソッド名、版、ツール名）を入れるときは、128 バイトで切り、制御文字を `?` に置き換える。引数の値は入れない。
- **ログ**: `Options.Logger *slog.Logger`。nil なら何も書かない。ログに出すのは、メソッド名・id・大きさ・原因だけである。引数・結果の中身は出さない。
- **時刻**: 期限は呼ぶ側の `context` と、各 `Options` の待ち時間で決める。`probe` の記録と報告の時刻を除き、モジュールは時刻を値として扱わない（テストでは `context` で期限を与える）。

## 2. `mcp`（ルート）

```go
const (
    VersionModern2026_07_28 = "2026-07-28"
    VersionLegacy2025_11_25 = "2025-11-25"
    VersionLegacy2025_06_18 = "2025-06-18"
    VersionLegacy2024_11_05 = "2024-11-05"
)
func ModernVersions() []string // {"2026-07-28"}。新しい順。呼ぶたびに新しいスライスを返す
func LegacyVersions() []string // {"2025-11-25", "2025-06-18", "2024-11-05"}。同上

type Era int // EraLegacy, EraModern。String() は "legacy" / "modern"（ログとエラーの文言用）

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
type Error struct{ Code int; Message string; Data json.RawMessage } // error を満たす
func IsModernErrorCode(code int) bool // -32020, -32021, -32022 のときだけ真
```

- 一覧を関数にするのは、呼ぶ側がモジュールの一覧を書き換えられないようにするためである。
- 版の新旧は、文字列の大小で比べる（`YYYY-MM-DD` の辞書順は日付順に等しい）。

**テスト**: `IsModernErrorCode` を `-32019`・`-32020`・`-32022`・`-32023`・`-32099`・`-32601` で確かめる。期待値の根拠は仕様 Error Codes の表。

## 3. `server`（と `wire`）

### 3.1 `wire`（サーバー・クライアント・中継で共通）

```go
type Reader struct{ /* bufio.Reader, max int */ }
func NewReader(r io.Reader, max int) *Reader       // 長すぎる行は読み捨てて続ける
func NewEndingReader(r io.Reader, max int) *Reader // 長すぎる行で読むのを終える
func (r *Reader) Next() (line []byte, err error) // err: io.EOF, ErrLineTooLong, その他
type Writer struct{ /* mu, w */ }
func NewWriter(w io.Writer) *Writer
func (w *Writer) Write(msg []byte) error // Compact → '\n' を足す → 1 回の Write
```

- `Next` は `bufio.Reader.ReadSlice('\n')` を繰り返す。上限を超えたら、改行まで読み捨てて `ErrLineTooLong` を返す。末尾の `\r` は取る（CRLF の相手に備える）。空行・空白だけの行は飛ばす。
- `NewReader` の `Reader` は、`ErrLineTooLong` の後も読み続けられる（次の `Next` はその次の行を読む）。サーバーと中継が使う。1 つの長すぎる行で接続を終えないためである。
- `NewEndingReader` の `Reader` は、行が上限を超えた時点で、その行の残りを読まずに `ErrLineTooLong` を返す。以後の `Next` もすべて `ErrLineTooLong` を返す。読む量は、上限＋2 バイトと `bufio` の 1 回分を超えない。改行を書かずに出し続ける相手でも、読み手はすぐに終わりを知る。クライアントの `LineConn` が使う（§4.1）。*（2026-11-27 追加。gem-agent の移行のリリース前の検証で、`NewReader` では改行が来るまで `Done` が閉じないと分かった。）*
- 改行の無いまま EOF に達した最後の行は、1 行として返す（壊れていれば後で -32700 になる）。
- `Write` は `json.Compact` に失敗した値を書かない（呼ぶ側の誤りなのでエラーを返す）。

**テスト**: 上限ちょうど／上限+1／上限を大きく超える行の後に正しい行が続く場合／CRLF／空行／改行の無い最後の行。`NewEndingReader`: 上限ちょうどの行は返す。改行の無い終わらない行（読んでも終わらないリーダー）で、上限＋2 バイトと `bufio` の 1 回分までしか読まずに `ErrLineTooLong` を返す。その後の `Next` も `ErrLineTooLong`。fuzz（`FuzzReader`）: どちらの `Reader` でも、どんな入力でも、上限を超える行を返さず、panic しない。

### 3.2 `Inspect`

```go
type Kind int // KindRequest, KindNotification, KindResponse, KindInvalid
type Incoming struct {
    Kind    Kind
    ID      json.RawMessage            // 要求と応答のとき
    Method  string
    Params  json.RawMessage            // 無ければ nil
    Meta    map[string]json.RawMessage // params._meta。無ければ nil
    Modern  bool                       // §3.3 の判定 1
    Version string                     // 新方式なら _meta の版（検査前の値）
    Problem *mcp.Error                 // KindInvalid のとき、返すべきエラー
}
func Inspect(line []byte) Incoming
func ErrorReply(id json.RawMessage, e *mcp.Error) []byte
```

手順（上から順に、最初に当たったものになる）:

| # | 入力 | 結果 | 根拠 |
|---|---|---|---|
| 1 | JSON として読めない | Invalid、`-32700`、id は `null` | JSON-RPC 2.0 |
| 2 | 配列（バッチ） | Invalid、`-32600`「batches are not supported」、id は `null` | ADR-030 §3（2025-03-26 を名乗らない） |
| 3 | オブジェクトでない、または `jsonrpc` が `"2.0"` でない | Invalid、`-32600`。id が読めればその id | JSON-RPC 2.0 |
| 3a | `method` があって文字列でない（要求でも通知でも） | Invalid、`-32600`。id が読めればその id（通知なら返さない） | JSON-RPC 2.0 |
| 4 | `method` があり `id` が無い | Notification | 仕様 Notifications |
| 5 | `method` と `id` があり、id が `null` か、文字列・整数のどちらでもない | Invalid、`-32600`、id は `null` | 仕様 Requests |
| 6 | `method` と `id` がある | Request | |
| 7 | `method` が無く、`result` か `error` がある | Response | |
| 8 | それ以外 | Invalid、`-32600` | |

- `params` が存在してオブジェクトでなければ、Request は Invalid、`-32602` になる（通知なら捨てる）。ただし `initialize` は除く。壊れた `params` の `initialize` には、§3.3-4 の規則で 2025-11-25 を返す（knowledge: 壊れた params も最新に寄せる）。
- `_meta` が存在してオブジェクトでなければ、`-32602` になる。
- **新方式の判定**: `_meta` に `MetaProtocolVersion`・`MetaClientCapabilities`・`MetaClientInfo`・`MetaLogLevel` のどれか 1 つでもあれば、`Modern = true` とする（アーキテクチャ §4 判断 2）。`Version` は `MetaProtocolVersion` が文字列ならその値、そうでなければ空。

**テスト**: 表の各行を 1 件以上（表駆動）。fuzz（`FuzzInspect`）: panic しない。`KindInvalid` なら `Problem` が nil でない。`Problem` を `ErrorReply` にした結果は 1 行の JSON である。

### 3.3 `Frontend.Route` — 時代の選択の表

```go
type Info struct {
    Server       mcp.Implementation
    Instructions string
    Capabilities json.RawMessage // nil なら {"tools":{}}
    TTLMillis    int64           // 0 なら 300000。負の値は New でエラー
    CacheScope   string          // "" なら "private"。"public" / "private" 以外は New でエラー
}
type Frontend struct{ /* info, mu, initialized bool, legacyVersion string */ }
func NewFrontend(info Info) (*Frontend, error)
func (f *Frontend) SetInfo(info Info) error // 中継が上流を開いた後に差し替える。以後の応答から使う。複数のゴルーチンから呼べる
func (f *Frontend) Route(in Incoming) (out Incoming, reply []byte, mine bool)
func (f *Frontend) Initialized() (ok bool, version string)
```

`Route` は、`Inspect` の結果を次の順で扱う。`reply` が nil でなければ書く。`mine = true` のものは、呼ぶ側が `out` を使って扱う。

1. **Invalid** → `ErrorReply(in.ID, in.Problem)`。
2. **Response**（相手からの応答） → 捨てる（このサーバーは要求を送らない）。ログに残す。
3. **Notification**:
   - `notifications/initialized` → 何もしない。
   - `notifications/cancelled` → `mine = true`（取り消しは `ToolServer` が扱う）。
   - それ以外 → 捨てる。
4. **Request、`method == "initialize"`** → 旧方式の交渉。`params.protocolVersion` が `LegacyVersions` にあればその版を、なければ（空・文字列でない・未知・`params` が壊れている場合も）`2025-11-25` を返す。プロセスを初期化済みにし、版を覚える。2 回目以降の `initialize` にも同じ規則で答え、覚える版を上書きする。`_meta` に新方式のキーがあっても旧方式の `initialize` として扱う。
   - 結果: `{"protocolVersion", "capabilities", "serverInfo": {"name","version"}, "instructions"?}`。`instructions` は空なら省く。
   - 根拠: 旧仕様 Lifecycle §Version Negotiation。ADR-030 §3。knowledge「旧方式の initialize で求められた版をそのまま返さない」。
5. **Request、新方式（`in.Modern`）**:
   1. `MetaProtocolVersion` が無い、または文字列でない → `-32602`「missing or invalid io.modelcontextprotocol/protocolVersion」。
   2. 版が `ModernVersions()` に無い → `-32022`、`data: {"supported": ModernVersions(), "requested": <128 バイトで切った値>}`。根拠: 仕様 Versioning §Protocol Version Negotiation。他の項目より先に版を見る。後の版では必須の項目が違いうるので、その版のクライアントに `-32602` ではなく、新方式のエラーとして認められる `-32022` を返すためである。
   3. `MetaClientCapabilities` が無い、またはオブジェクトでない → `-32602`。
   4. `MetaClientInfo` があってオブジェクトでない → `-32602`。
   5. `server/discover` → DiscoverResult（§3.4）。
   6. `ping` → `-32601`（2026-07-28 で削除された）。
   7. それ以外 → `mine = true`。
6. **Request、旧方式（`_meta` に新方式のキーが無い）**:
   1. `ping` → `{}`。初期化の前でも後でも答える。根拠: 旧仕様 Ping（MUST respond promptly）、Lifecycle（初期化の応答の前でも ping は送ってよい）。
   2. `server/discover` → `-32602`「server/discover requires io.modelcontextprotocol/protocolVersion in _meta」。
   3. 初期化の前 → `-32602`「no initialize received and no io.modelcontextprotocol/protocolVersion in _meta」（アーキテクチャ §4 判断 3）。
   4. 初期化の後 → `mine = true`。

`mine = true` で返る `out` は `in` の写しで、`Version` には、版の検査を通った新方式の版、または覚えている旧方式の版が入っている。

**テスト**: 上の各枝を 1 件ずつ（表駆動、期待値は各行の根拠の節から）。加えて次を確かめる。
- 同じプロセスで旧方式と新方式が交互に来る（仕様 Versioning: dual-era server MAY serve both eras concurrently）。
- 版の規則: 旧方式の各版、`2025-03-26`、`2026-07-28`、`1900-01-01`、空、数値、`params` が `null`・配列のとき（knowledge の表駆動の項目）。
- 規則を逆にしたら（戻りの条件を反転させたら）テストが落ちることを、実装時に 1 回だけ手で確かめる（変異の確認）。

### 3.4 結果の形

| 結果 | 新方式 | 旧方式 |
|---|---|---|
| `server/discover` | `{"resultType":"complete","supportedVersions":ModernVersions,"capabilities":Info.Capabilities,"instructions"?,"ttlMs","cacheScope","_meta":{serverInfo}}` | —（§3.3 6-2 で拒む） |
| `initialize` | — | §3.3 4 |
| `tools/list` | `{"resultType":"complete","tools":[…],"ttlMs","cacheScope","_meta":{serverInfo}}` | `{"tools":[…]}` |
| `tools/call` | `{"resultType":"complete","content":[…],"structuredContent"?,"isError"?,"_meta":{serverInfo}}` | `{"content":[…],"structuredContent"?,"isError"?}` |
| `ping` | — | `{}` |

```go
func ShapeResult(in Incoming, info Info, result json.RawMessage) ([]byte, error)
```

- `result` はオブジェクトでなければならない（でなければエラー）。
- 新方式なら `resultType: "complete"` と `_meta.serverInfo` を足す。`result` にすでに `_meta` があれば、`serverInfo` だけを足す。
- `resultType` がすでにあれば、上書きせずにエラーとする（呼ぶ側の誤り）。
- `ttlMs`・`cacheScope` は足さない（`tools/list` だけが要るので、`ToolServer` が自分で入れる）。
- 旧方式ならそのまま返す。

**テスト**: 表の各セル。`_meta` があるときに他のキーを残すこと。`resultType` があるときにエラーになること。

### 3.5 `ToolServer`

```go
type Tool struct {
    Name         string
    Title        string          // 省略可
    Description  string
    InputSchema  json.RawMessage // 必須
    OutputSchema json.RawMessage // 省略可
    Annotations  json.RawMessage // 省略可
}
type Request struct {
    Name      string
    Arguments json.RawMessage            // 無ければ {}
    Meta      map[string]json.RawMessage // その要求の _meta 全体（jp.nlink/work_dir を含む）
    Era       mcp.Era
    Version   string
}
type Result struct {
    Content           []json.RawMessage // 各ブロックの JSON。組み立ては各サーバーが行う
    StructuredContent json.RawMessage   // 任意の JSON。nil なら省く
    IsError           bool
}
type Handler func(ctx context.Context, req *Request) (*Result, error)

type Options struct {
    MaxLine       int           // 既定 16 MiB
    Workers       int           // 既定 1、上限 64
    QueueDepth    int           // 既定 256（2026-11-28 改め。以前は 16。移行したサーバ 32 本がすべて 256 に上書きしていた）
    ShutdownGrace time.Duration // 既定 5s。ctx の取り消しと書き込みの失敗の後だけに効く（EOF には効かない）
    Logger        *slog.Logger
}
func New(info Info, opts Options) (*ToolServer, error)
func (s *ToolServer) AddTool(t Tool, h Handler) error
func (s *ToolServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error
```

**`AddTool` の検査**（どれかに当たれば error を返し、登録しない。`Serve` の後に呼んでも error）:
- 名前が 1〜128 文字で、`[A-Za-z0-9_.-]` だけからなる（仕様 Tool Names の SHOULD を、自分のサーバーには必須として当てる）。
- 名前が登録済みのものと重ならない。
- `InputSchema` が JSON オブジェクトで、`"type": "object"` を持つ。
- `httpwire.ValidateMarks(InputSchema)` が通る（自分のサーバーが、HTTP のクライアントに捨てられるツールを出さないように）。
- `OutputSchema`・`Annotations` があれば JSON オブジェクトである。
- `h` が nil でない。

**`Serve` の手順**:

1. 読み取りのゴルーチンが `wire.Reader.Next` を回す。`ErrLineTooLong` なら、`-32600`「message exceeds N bytes」（id は `null`）を書いて続ける。
2. 各行を `Inspect` → `Frontend.Route` に通す。`reply` があれば書く。
3. `mine = true` のもの:
   - `notifications/cancelled` → `params.requestId` で探す。列の中なら外し、その場所を空ける（何も書かない）、実行中ならその context を取り消す。知らない id なら捨てる（仕様 Cancellation: MAY ignore）。
   - `tools/list` → `params.cursor` があれば `-32602`「invalid cursor」（カーソルを出していないので）。無ければ登録順の一覧を §3.4 の形で返す。読み取りのゴルーチンで答える。
   - `tools/call` → `params.name` が文字列でなければ `-32602`。知らない名前なら `-32602`「unknown tool: …」（仕様 Tools §Error Handling）。`arguments` があってオブジェクトでなければ `-32602`。通れば列に積む。列が一杯なら、その要求に `-32603`「server busy」を返す。読み取りは止めないので、`ping` と `notifications/cancelled` は読み続けられる（アーキテクチャ §4 判断 1）。
   - それ以外 → `-32601`「method not found: …」。
4. 作業者（`Workers` 本）が列から取り出し、要求ごとの context（`Serve` の ctx の子）でハンドラを呼ぶ。
   - 戻ったら、その要求がまだ取り消されていなければ、結果を §3.4 の形にして書く。
   - `error` が返れば、または panic したら、`-32603`「internal error」を書く。panic の値はログにだけ出す。
   - `Result` が nil、または `Content` が nil なら、`content: []` として書く。
5. 終わり方は 2 通りある。*（2026-11-27 改め。以前は EOF も取り消しと同じに扱い、列と実行中の結果を捨てていた。それではパイプで要求を流し込む使い方と e2e に答えが返らない。移行前の自前のサーバ 32 本は、届いた要求にはすべて答えてから終わっていた。）*
   - **stdin が EOF になる**（読み取りのエラーも同じ）: もう要求は来ない、という意味に取る。列に残った要求も実行中の要求も最後まで動かし、その結果を書いてから戻る。待つ長さに上限は置かない（ハンドラの戻りを待つ。書き込みに失敗するか ctx が取り消されたら、次の項に移る）。nil を返す。
     - **仕様からの意図した逸脱**: stdio の Shutdown は「サーバは stdin が閉じたら速やかに終わるべき（SHOULD）」と書く。ここでは、届いた要求に答えることを速やかさより先にする。終わらせる上限は、同じ節がクライアントに持たせている。stdin を閉じた後で待ち、待ちきれなければ SIGTERM、続いて SIGKILL を送る。SIGTERM を受けたサーバが ctx を取り消せば、次の項に移る。
     - ctx を見ないハンドラが戻らないとき、また、クライアントが stdout を読まずに待っていて書き込みがパイプで詰まったときは、`Serve` は戻らない。これを解くのも、クライアントの強制終了か、signal による ctx の取り消しである（移行前の自前のサーバも、直列に処理していたので同じだった）。
   - **`ctx` が取り消される、または書き込みが失敗する**: 読み取りと書き込みを止める。列に残ったものは捨て、実行中のハンドラの context を取り消し、`ShutdownGrace` まで戻りを待つ。その間に戻った結果も書かない（仕様 Cancellation: 取り消した要求には送らない）。ctx の取り消しでは nil を、書き込みの失敗ではそのエラーを返す。
6. `in` または `out` が nil なら、何も始めずにエラーを返す。
7. 書き込みは `wire.Writer` 1 つで直列にする。1 メッセージは 1 回の `Write` で書く。

**書かないもの**: 要求（sampling・roots・elicitation）、`notifications/message`、`notifications/progress`、`list_changed`。

**上限と敵対的な入力**: 1 行は `MaxLine` まで。同時に実行するハンドラは `Workers` 本まで。待ちの列は `QueueDepth` まで。文言に入る値は 128 バイトまで（§1）。

**テスト**（期待値の根拠）:
- `AddTool` の各検査（仕様 Tool Names、x-mcp-header の制約）。
- `tools/list` が登録順であること。2 回呼んでも同じであること（仕様 Tools: deterministic order）。
- 未知のツールは `-32602`（仕様 Tools §Error Handling）。ハンドラの error と panic は `-32603`。
- 取り消し: 列の中の要求が外れて何も書かれない。実行中の要求の context が取り消され、結果が書かれない（仕様 Cancellation）。取り消しの後に届いた、終わったばかりの応答とぶつかる競合も、二重には書かれない。
- `Workers=4` で `-race` をかけ、書き込みが行の途中で混ざらないこと。
- EOF の後も、列の要求と実行中の要求に答えてから戻ること（パイプで流し込んで閉じる使い方）。ctx の取り消しでは結果を書かず、ctx を無視するハンドラがあっても `ShutdownGrace` の後に戻ること。EOF の後で書き込みが失敗したら、残りを捨てて戻ること。
- `in` と `out` が nil ならエラーを返すこと。
- 長すぎる行の後の正しい要求に答えること。
- 列が一杯のとき `-32603` が返り、その間も `ping` に答えること。
- 探り役 3 種のクライアントとの組み合わせ（§6.4 の `Expect`。Phase 3 で行う）。

## 4. `client`

### 4.1 `Conn` と `LineConn`

```go
type Conn interface {
    Send(ctx context.Context, msg []byte) error // 失敗なら ErrNotSent を包んで返してよい
    Recv() ([]byte, error)                     // 1 メッセージ。io.EOF、ErrLineTooLong、その他
    Close() error
}
var ErrNotSent = errors.New("mcp: request not sent")
type LineOptions struct{ MaxLine int } // 既定 16 MiB
func NewLineConn(r io.Reader, w io.WriteCloser, abort func(), opts LineOptions) (Conn, error)
var ErrLineTooLong = wire.ErrLineTooLong // Recv が返す。client だけを取り込む利用側のための別名
```

- `Send` は、書き込みをゴルーチンで行い、`ctx.Done()` と競わせる（knowledge「同期書き込みは無界」）。
  - 書き込みが始まった後に期限が来たら、`abort()` を呼び、`ErrNotSent` を包んで返す。`abort` は利用側が渡す関数で、子プロセスの kill を想定している。kill によって読み口が閉じ、詰まった `Write` は EPIPE で戻る。
  - `abort` を呼ぶのは、その `Conn` の生涯で 1 回だけである。`abort` の後、`Conn` は終わった状態になる。以後の `Send` は書かずに `ErrNotSent` を返す。`Recv` は相手の終了による EOF で終わる。
  - 書き込みのエラー（EPIPE など）も `ErrNotSent` を包んで返す。行の途中で切れた書き込みには改行が無いので、相手は処理しない。
- 書き込みは 1 本のロックで直列にする。ロック待ちも同じ `ctx` で区切る。ロック待ちの間に期限が来たら（自分の書き込みはまだ始まっていない）、`abort` は呼ばずに `ErrNotSent` を返す。ロックを持っている書き込みは、自分の期限で `abort` に至る。
- `Recv` は `wire.NewEndingReader` で読む。長すぎる行は `Client` がつなぎ全体を終える原因なので（§4.4）、その行の残りを改行まで読む理由がない。読み続けると、改行を書かずに出し続けるサーバーに対して `Done` が閉じず、読み捨てに CPU を使い続ける。*（2026-11-27 改め。）*
- `abort` が nil なら（ストリームが nil でも）、`NewLineConn` がエラーを返す（期限を守れない `Conn` を作らせない）。
- `Close` は `w.Close()` を呼ぶ（相手は EOF で終わる）。

### 4.2 `Open` — 開き方

```go
type Options struct {
    Client        mcp.Implementation
    ProbeTimeout  time.Duration // 既定 5s
    RefuseTimeout time.Duration // 相手の要求を断る書き込みの期限。既定 5s
    CancelNotice  bool          // 期限切れの要求に notifications/cancelled を送るか。既定 false
    CancelTimeout time.Duration // その書き込みの期限。既定 1s
    MaxToolPages  int           // 既定 100
    MaxTools      int           // 既定 5000
    Logger        *slog.Logger
}
func Open(ctx context.Context, conn Conn, opts Options) (*Client, error)
func (c *Client) Era() mcp.Era
func (c *Client) Version() string
func (c *Client) Server() mcp.Implementation
func (c *Client) Instructions() string
func (c *Client) Capabilities() json.RawMessage
```

手順:

1. 読み取りのゴルーチン（§4.4）を始める。
2. `server/discover` を送る。`_meta` には `protocolVersion = 2026-07-28`、`clientCapabilities = {}`、`clientInfo`（名前があれば）を入れる。待つのは `min(ProbeTimeout, ctx の残り)`。
3. 応答による分かれ道:

| 応答 | 判定 | 次 | 根拠 |
|---|---|---|---|
| 結果で、`resultType` が無いか `complete`、`supportedVersions` が文字列の配列 | 新方式 | `ModernVersions` との共通の最新版を選ぶ。共通の新方式の版が無く、旧方式の版を含むなら旧方式へ（4）。どちらも無ければ `ErrNoCommonVersion` | 仕様 stdio §Backward Compatibility 1 |
| エラー `-32022` | 新方式 | `data.supported` と `ModernVersions()` の共通の最新版で `server/discover` をもう 1 回だけ送り、その結果を使う。共通の版が無ければ `ErrNoCommonVersion`。2 回目も結果でなければ、その応答のエラーで失敗する（3 回目は無い）。旧方式には戻らない | 同 2 |
| エラー `-32020`・`-32021` | 新方式 | 戻らずに、そのエラーで失敗する | 同 2、仕様 Versioning: recognized modern error |
| その他のエラー（`-32601`、`-32602`、`-32000` など）、上の形を満たさない結果、`ProbeTimeout` の内に応答が無い | 旧方式 | 4 | 同 3（特定のコードに結び付けない） |
| ctx が先に切れた | — | ctx のエラーで失敗する | |
| 読み取りが終わった（相手が終了した） | — | `ErrClosed`（原因つき）で失敗する。戻らない | |
| `Send` が `ErrNotSent` | — | そのエラーで失敗する | |

4. 旧方式: `initialize` を送る（`protocolVersion = 2025-11-25`、`capabilities = {}`、`clientInfo`）。結果の `protocolVersion` が文字列でなければ失敗する。文字列ならどの値でも受け入れて覚える。`LegacyVersions` にも `2025-03-26` にも無い値なら、ロガーに 1 回だけ出す（アーキテクチャ §4 判断 9）。続けて `notifications/initialized` を送る。
5. 時代・版・`serverInfo`・`instructions`・`capabilities` を覚える。この `Client` の間は変えない（仕様 Versioning: era はサーバーの性質。プロセスの間キャッシュする SHOULD）。

- 探りの応答が `ProbeTimeout` の後に届いたら、その id はもう待っていないので捨てる（§4.4）。
- 探りの待ちは、利用側の起動の期限（ctx）の内側にある。
- `Open` は `initialize` に `notifications/cancelled` を送らない。`CancelNotice` が真でも送らない（旧仕様 Cancellation: initialize は MUST NOT be cancelled）。

### 4.3 呼び出し

```go
type Tool struct {
    Name, Title, Description string
    InputSchema              json.RawMessage
    Raw                      json.RawMessage // サーバーが返したツールの定義そのもの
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

- **要求の組み立て**: id は 1 から増やす int64。新方式では、`_meta` に版・`clientCapabilities = {}`・`clientInfo` を入れ、`meta` の値を加える。`meta` のキーが `io.modelcontextprotocol/` で始まるなら、送らずにエラーにする。旧方式では `meta` だけを `_meta` に入れ、空なら `_meta` を省く。
- **期限**: 1 つの `ctx` が書き込みと応答待ちの両方を覆う（§4.1）。応答の前に ctx が切れたら、その id の待ちを外す。`CancelNotice` が真なら、`notifications/cancelled`（`requestId`・`reason: "timeout"` または `"cancelled"`）を `CancelTimeout` の期限で送り、ctx のエラーを返す。kill するかは利用側が決める。
- **応答の読み取り**:
  - `error` → `*mcp.Error`。
  - `result` → `resultType` が無いか `complete` なら成功。それ以外（`input_required` を含む）は `ErrUnknownResultType`。根拠: 仕様 Messages §ResultType、RFP Out of Scope（`input_required` は認識しない結果型として扱う）。
- **`ListTools`**: `nextCursor` をたどる。`MaxToolPages` を超える、同じカーソルが繰り返される、`MaxTools` を超える、のどれかで失敗する（gem-agent の上限をそのまま移す）。`ttlMs` は最初のページの値を返し、負なら 0 として扱う（仕様 Caching）。
- **`CallTool`**: `args` が nil なら `{}`。`json.RawMessage` ならそのまま送る。結果の `content` のブロックは解釈せずに返す。

**エラー**: `ErrNotSent`、`ErrClosed`（読み取りが終わった。原因を包む）、`ErrNoCommonVersion`、`ErrUnknownResultType`、相手の JSON-RPC エラーは `*mcp.Error`、期限は ctx のエラー。

**エラーの見分け方**（利用側が再試行してよいか決めるため）: `errors.Is(err, ErrNotSent)` が真なら、要求は相手に届いていない。それ以外は、届いた可能性がある。

### 4.4 読み取りのゴルーチン

`conn.Recv()` を回し、受けたものを次のように扱う。

- 読めない JSON、オブジェクトでない JSON（配列を含む） → 捨てる。件数だけログに出す（バッチは読まない。RFP Out of Scope）。
- `method` と `id` がある（相手からの要求）:
  - 時代が旧方式、またはまだ決まっていない（`Open` の途中）とき → `ping` には `{}` で、それ以外には `-32601`「method not supported」で答える。どちらも 1 本の書き手のゴルーチンが、16 件までの列から、1 件ずつ `RefuseTimeout` の期限付きで書く。列が一杯なら、その応答は捨てる（相手が要求を大量に送っても、使う資源は増えない。リリース前の検証 F2）。根拠: 旧仕様 Ping（どちらの側も送れる。受け手は MUST respond promptly）。
  - 新方式のとき → 書かずに捨て、ログに残す。根拠: 仕様 stdio（クライアントは応答を書いてはならない。サーバーは要求を書いてはならない）。
- `method` だけ（通知） → 捨てる。
- `id` だけ（応答） → 自分が出した int64 の id なら、待っている呼び出しに渡す。それ以外は捨てる。
- `Recv` が終わったとき（EOF、`ErrLineTooLong`、その他） → 原因を `Err()` に置き、`Done()` を閉じ、待っているすべての呼び出しを `ErrClosed`（原因つき）で失敗させる。長すぎる行は、どの呼び出しへの応答かが分からないので、つなぎ全体を終わらせる。

### 4.5 上限と敵対的な入力

1 行は `MaxLine` まで。ツールの一覧は `MaxToolPages`・`MaxTools` まで。断りの書き込みは `RefuseTimeout` で区切る。相手の文字列をエラーに入れるときは 128 バイトまで（§1）。

### 4.6 テスト

- 開き方の表の各行。旧方式への戻りを、`-32601`・`-32602`・`-32000`・黙る相手（`ProbeTimeout`）・形の崩れた結果で確かめる（仕様 stdio §Backward Compatibility: 特定のコードに結び付けない）。
- `-32022` の後に、`supported` の版で探り直すこと。`-32020`・`-32021` では戻らないこと。
- stdin を読まないサーバーに対して、`CallTool` が期限で戻り、`abort` が呼ばれ、ロック待ちの 2 本目の呼び出しも期限で戻ること（knowledge の項目のテスト方法そのまま）。
- 応答の前に相手が終わったとき、待っている呼び出しがすべて `ErrClosed` で戻ること。
- 遅れて届いた探りの応答が捨てられること。旧方式の相手からの `ping` に `{}` で、他の要求に `-32601` で答えること。新方式の相手からの要求には何も書かないこと。
- `resultType` の 3 通り（無い・`complete`・`input_required`）。
- `Open` が `initialize` を取り消さないこと。
- 探り役 3 種のサーバーとの組み合わせ（§6.4。Phase 3 で行う）。

## 5. `httpwire`

### 5.1 `ValidateMarks`

```go
type Mark struct{ Path []string; Header string } // Path は properties のキーの並び
func ValidateMarks(inputSchema json.RawMessage) ([]Mark, error)
```

手順:

1. スキーマをオブジェクトとして読む。オブジェクトでなければエラー。
2. 「スキーマを値に取るキーワード」だけを、再帰的にたどる。2020-12 のもの: `properties`、`patternProperties`、`additionalProperties`、`items`、`prefixItems`、`contains`、`oneOf`、`anyOf`、`allOf`、`not`、`if`、`then`、`else`、`dependentSchemas`、`propertyNames`、`unevaluatedItems`、`unevaluatedProperties`、`$defs`、`contentSchema`。draft-07 のもの（仕様 Tools は draft-07 のスキーマも認める）: `definitions`、`dependencies`（値がスキーマのとき）、`additionalItems`、配列の形の `items`。値の形は、スキーマ 1 つ（オブジェクト）、スキーマの配列、名前からスキーマへの対応のどれかで、キーワードごとに決まった形で読む。その他のキー（`default`、`enum`、`const`、`examples` など）はデータなので、たどらない。
3. たどる途中で、「根から `properties` のキーだけでたどり着いたか」を持ち運ぶ。`properties` の下の各スキーマだけが、その性質を受け継ぐ。他のキーワードの下では失う。
4. スキーマオブジェクトに `x-mcp-header` があれば、次を確かめる。
   - 届き方: `properties` の鎖だけで届いている。根そのものに付いていても不正とする。
   - 値: 文字列で、空でなく、RFC 9110 の `tchar` だけからなる（制御文字もこれで除かれる）。
   - 型: そのスキーマの `type` が `"string"`・`"integer"`・`"boolean"` のどれか、またはそれらと `"null"` の配列（`null` だけは不可）。`type` が無い・`number` を含む・それ以外は不正。根拠: 仕様 streamable-http §Schema Extension。null の値はヘッダを省く、と同節の表が定めている。
   - 一意: すでに見た値と、大文字小文字を無視して重ならない。
5. 深さが 128 を超えたら、不正とする（敵対的な入力への備え）。

**テスト**: 仕様の例（`execute_sql` の `region`）が通ること。制約の各項目に、反する例を 1 つずつ用意する。空、`a b`、`\r`、重複（`Region` と `region`）、`number`、型なし、`items`（オブジェクトと配列の両方の形）の下、`additionalItems`・`dependencies` の下、`oneOf` の下、`$defs`・`definitions` の下（`$ref` の先）、根に付いた印、など。`default` の中の `{"x-mcp-header": …}` は無視されること。fuzz（`FuzzValidateMarks`）: panic しない。

### 5.2 値の符号化

```go
func ParamValue(v json.RawMessage) (s string, present bool, err error) // 写せない値は ErrUnmirrorable
func EncodeValue(s string) string
```

- `ParamValue`:
  - 文字列 → そのまま。
  - 数 → 値が整数で、−(2^53−1)〜2^53−1 の内なら、10 進の文字列にする。JSON の書き方は問わない（`42.0` は `42`、`1e3` は `1000`。サーバーは数として比べる。仕様 §Server Validation の Note）。端数がある・範囲外ならエラー。値は書かれた文字のまま正確に読む（`1.0000000000000000001` は整数でない）。64 バイトを超える書き方と、指数の絶対値が 400 を超える書き方は、読まずにエラーとする（安全な整数の範囲の値に、そんな書き方は要らない）。
  - `true`・`false` → そのまま。
  - `null` → `present = false`。
  - オブジェクト・配列 → エラー。
- `EncodeValue`: 次の 3 つをすべて満たせば、そのまま返す。満たさなければ `=?base64?` + `base64.StdEncoding(UTF-8)` + `?=` を返す。
  - すべてのバイトが 0x20〜0x7E か 0x09 である。
  - 先頭と末尾が空白でもタブでもない。
  - `=?base64?` で始まって `?=` で終わる形ではない。

**テスト**: 仕様 §Value Encoding の表の 5 行を、そのまま期待値にする。fuzz（`FuzzEncodeValue`）: 出力が常にヘッダとして安全な文字だけからなり、復号すると元に戻る。

### 5.3 `RequestHeaders`

```go
type Schemas interface{ Marks(tool string) ([]Mark, bool) }
func RequestHeaders(body []byte, legacyVersion string, s Schemas) (http.Header, error)
```

- 本文はオブジェクトでなければならない（でなければエラー）。
- **新方式**（`params._meta` の `MetaProtocolVersion` が文字列）:
  - `MCP-Protocol-Version` にその値。値はヘッダとして安全でなければエラー。
  - `Mcp-Method` に `method`。安全でなければエラー。
  - `tools/call`・`prompts/get` なら `params.name`、`resources/read` なら `params.uri` を `EncodeValue` して `Mcp-Name` に。無ければエラー。
  - `tools/call` で、`s` がそのツールの印を知っていれば、各 `Mark.Path` の位置の引数の値を `ParamValue` → `EncodeValue` して、`Mcp-Param-{Header}` に入れる。値が無い・`null` なら付けない。`ParamValue` のエラーはそのまま返す（中継はクライアントに `-32602` を返す）。
- **旧方式**（それ以外）: `legacyVersion` が空でなければ `MCP-Protocol-Version` にその値だけを入れる。`initialize` そのものには付けない（交渉の前）。根拠: 旧仕様 Lifecycle の Note（交渉の後のすべての要求に付ける）。

**テスト**: 仕様の 2 つの例（`tools/call` と `resources/read`）を、ヘッダの期待値にする。新方式・旧方式・`initialize` の場合。印のあるツールで、値が無い・`null`・整数・真偽・非 ASCII のとき。

### 5.4 `Tracker`

```go
type Rejection struct{ Tool, Reason string }
// ヘッダ名の定数 HeaderProtocolVersion・HeaderMethod・HeaderName・HeaderParamPrefix も公開する（中継が読むため）
type Tracker struct{ /* mu, pending (上限 1024、古いものから捨てる), legacyVersion, marks map[string][]Mark */ }
func NewTracker() *Tracker
func (t *Tracker) Outgoing(body []byte) (http.Header, error)
func (t *Tracker) Incoming(body []byte) (out []byte, rejected []Rejection, err error)
func (t *Tracker) LegacyVersion() string
func (t *Tracker) IsEraProbe(id json.RawMessage) bool
```

- **`Outgoing`**: 要求なら、その id と method と「新方式か」「`cursor` があったか」を覚える。そのうえで `RequestHeaders(body, t.legacyVersion, t)` を返す。
- **`Incoming`**: 覚えている id への応答なら、覚えた内容を外し、次のように扱う。それ以外は本文をそのまま返す。
  - `initialize` の結果 → `protocolVersion` が文字列なら `legacyVersion` にする。
  - 新方式の `tools/list` の結果 →
    - 各ツールに `ValidateMarks` を当て、不正なものを `tools` から除き、`Rejection` として返す。
    - 残ったツールの印を覚える。`cursor` の無い要求への応答なら、覚えていた印を先に空にする。
    - `tools` 以外のキーは、元の生の値のまま残して組み直す。
    - 覚えるツールは、合わせて 5000 までとする。超えた分のツールは `tools` から除き、理由「limit」の `Rejection` として返す。印を確かめずに通すと、仕様の MUST（不正な定義は除く・印の値は写す）を守れないからである。
  - 旧方式の `tools/list` の結果 → 手を入れない（今の動きを変えない。HTTP のクライアントの MUST は 2026-07-28 の規則である）。
- **`IsEraProbe`** *（2026-11-28 足す。ADR-031 §4）*: 覚えている id の要求が `server/discover`（新方式の探り）なら true。それ以外、覚えていない id なら false。覚えた内容は外さないので、`Incoming` より前に呼ぶ。中継が、旧方式の上流が探りを断ったことを、method を自分で読まずにログに書けるようにする。
- 複数のゴルーチンから呼べる。

**テスト**: `IsEraProbe` が探りの id で true、ほかの要求・覚えていない id・`Incoming` で外した後で false になること。`initialize` の往復で版を覚えること。印の不正なツールが除かれ、他のツールと他のキーが残ること。ページングで印が積み重なり、最初のページで入れ替わること。`pending` が上限で古いものから捨てられること。`-race`。

### 5.5 `Classify`

```go
type OutcomeKind int // Deliver, Accepted, Stream, Synthesized, Drop
type Outcome struct{ Kind OutcomeKind; Body []byte; Modern bool }
func Classify(id json.RawMessage, status int, contentType string, body []byte) Outcome
```

| 上流の応答 | 結果 |
|---|---|
| 202、または 2xx で本文が空 | Accepted |
| 2xx で `text/event-stream` | Stream（SSE は中継が読み、各イベントの本文を `Tracker.Incoming` に通す） |
| 2xx で `application/json` | Deliver（本文） |
| 2xx でそれ以外の種類 | Synthesized: `-32603`「upstream answered HTTP <status> with <type>」（`id` が無い通知なら Drop） |
| 2xx 以外で、本文が JSON-RPC のエラー応答（`jsonrpc: "2.0"`、`error.code` が整数） | Deliver（本文。id は下の規則で直す）。`Modern = IsModernErrorCode(code)`、または状態が 404 でコードが `-32601` なら `Modern = true` |
| 2xx 以外で、それ以外の本文（空・HTML・壊れた JSON） | Synthesized: `-32603`「upstream answered HTTP <status>: <本文の先頭 200 バイト、制御文字を除いたもの>」 |
| `id` が無い（通知の POST）で 2xx 以外 | Drop |

- 種類（content type）は `mime.ParseMediaType` で読み、型だけを比べる（`; charset=utf-8` などの引数は問わない）。読めなければ「それ以外の種類」とする。
- 2xx 以外で届けるエラーの本文の `id` が、無い・`null`・渡された `id` と違うときは、渡された `id` に書き換える。旧方式のサーバーは、セッションの無い要求に `id: null` の `400` を返すことがある。そのまま届けると、クライアントの要求は応えられないまま残る（knowledge「中継はクライアントの要求を未応答で放置しない」、仕様 Messages: エラー応答は同じ id を持つ）。
- id を書き換えるときは、ほかのメンバーの値を変えない。HTML の文字（`<`・`>`・`&`）を逃がさないエンコーダで書く *（2026-11-28 改め。`json.Marshal` は `\u003c` などに書き換え、上流の文言のバイトが変わっていた）*。メンバーの順は変わりうる（値は同じ）。作るエラーも同じエンコーダで書く。
- 作るエラーは `-32603` にする。新方式のエラーと認められないので、両対応のクライアントは旧方式に戻る（仕様 streamable-http §Backward Compatibility: empty or not a recognized modern error → fall back）。
- 上流の `-32601` を伴う `404` は、そのまま届ける。`Modern` は中継のログのための値で、届ける本文を変えない。

**HTTP の上で `client` を使う場合**（mcp-bridge の `inspect`。アーキテクチャ §4 判断 13）: 中継の HTTP の口を `client.Conn` に合わせる部分は中継のものである。その部分は次のように作る。
- `Send` → `Tracker.Outgoing` のヘッダで POST する。
- 応答 → `Classify`:
  - Deliver・Synthesized の本文 → `Tracker.Incoming` を通して `Recv` に渡す。
  - Stream → SSE の各イベントの本文を、同じく `Recv` に渡す。
  - Accepted・Drop → 何も渡さない。

こうすれば、上流が旧方式なら、`Open` は stdio と同じ規則で旧方式に戻る。

- 渡された `id` が JSON として読めなければ、作るエラーの id は `null` にする *（2026-11-28 足す。以前は本文が空になった）*。
- **受け入れた残余**: 書き換える本文に同じキーが重なっていれば、最後の 1 つだけが残る。JSON の仕様（RFC 8259）はキーの重複を想定しておらず、実害は見当たらない。

**テスト**: 表の各行。id を書き換えた本文と作ったエラーで、`<`・`&` がそのまま残ること。読めない id では id が `null` のエラーを作ること。仕様の互換性表の HTTP の行（「旧方式の上流は、認められる新方式のエラーを伴わない 4xx を返す」）を、`Classify` と `client.Open` をつないで確かめる。

## 6. `probe` と `cmd/mcpprobe`

### 6.1 探りのサーバー

```go
type ServerKind int // ServerLegacy, ServerDual, ServerModernOnly。String() は "legacy" / "dual" / "modern"
type ServerOptions struct {
    UnknownBeforeInit string // Legacy のみ: "method-not-found"（既定）, "invalid-params", "silent"
    Log               io.Writer
}
func Serve(ctx context.Context, kind ServerKind, in io.Reader, out io.Writer, opts ServerOptions) error
```

ツールを 1 つ持つ（`probe_echo`、引数 `text: string`）。各種の振る舞いは、仕様の文から直接書く。

- **Legacy**:
  - `initialize` には、旧方式の版の一覧（2025-11-25・2025-06-18・2024-11-05）にあればその版を、なければ 2025-11-25 を返す。
  - `server/discover` を含む知らないメソッドには、`UnknownBeforeInit` に従って答える（`-32601`・`-32602`、または黙る）。
  - 初期化の前の `tools/list` にも答える（寛容な旧方式のサーバーを模す。仕様の互換性表 Modern × Legacy の注）。
- **Dual**: `initialize` → 旧方式として答える。`_meta` 付きの要求 → 新方式として答える。`server/discover` に答える。
- **ModernOnly**: `initialize` に `-32602` を返し、文言に話す版（`2026-07-28`）を入れる（仕様 Versioning: SHOULD name the versions）。`_meta` の無い要求にも `-32602` を返す。

**記録**: 1 行 1 件の JSON（`{"t": RFC 3339 のナノ秒, "dir": "in"|"out", "line": "<受けた・書いた行そのもの>"}`）を `Log` に書く。`Log` が nil なら記録しない（パッケージとしての既定。コマンドの既定は §6.5）。

### 6.2 探りのクライアント

```go
type ClientKind int // ClientLegacyOnly, ClientDual, ClientModernOnly。String() は "legacy" / "dual" / "modern"
type ClientOptions struct {
    StepTimeout    time.Duration // 既定 5s
    RequestVersion string        // LegacyOnly の initialize で求める版。既定 2025-11-25
}
type Report struct {
    Kind       string
    Outcome    string     // "modern" | "legacy" | "failed"
    Version    string
    Steps      []Step     // 送った行・受けた行・かかった時間
    Violations []string   // MUST に反したもの
    Warnings   []string   // SHOULD に反したもの
    Error      string
}
func Run(ctx context.Context, kind ClientKind, in io.Reader, out io.Writer, opts ClientOptions) Report
```

- **LegacyOnly**: `initialize`（`RequestVersion`）→ `notifications/initialized` → `tools/list`（`_meta` なし）。
  - 求めた版が実在の版（2024-11-05・2025-03-26・2025-06-18・2025-11-25）でないのに、そのまま返ってきたら、Violations に「echo」を入れる（knowledge）。
- **Dual**: `server/discover`（`_meta` 付き、2026-07-28）を送る。
  - 結果が返る → 新方式で `tools/list`。
  - `-32022` → `supported` の版で続ける。
  - `-32020`・`-32021` → 失敗。
  - その他・`StepTimeout` の内に応答が無い → `initialize` → `notifications/initialized` → `tools/list`。
- **ModernOnly**: `server/discover` → 結果なら新方式で `tools/list`。それ以外は失敗（仕様 stdio: 新方式専用でも探りが RECOMMENDED。決まった形で失敗させる）。
- 新方式の応答で確かめること:
  - Violations: `resultType` が `complete` である。`server/discover` と `tools/list` に `ttlMs >= 0` と `cacheScope ∈ {public, private}` がある。`supportedVersions` が配列である。
  - Warnings: `_meta.serverInfo` がある。

### 6.3 `Expect` — 期待する結果

```go
func Expect(c ClientKind, s ServerKind) string // "modern" | "legacy" | "failed"
```

| クライアント \ サーバー | Legacy | Dual | ModernOnly |
|---|---|---|---|
| LegacyOnly | legacy | legacy | failed |
| Dual | legacy | modern | modern |
| ModernOnly | failed | modern | modern |

根拠: 仕様 Versioning §Compatibility Matrix の 9 行。

### 6.4 利用側のテストでの使い方

- 移行したサーバーの検証では、そのサーバーの `ToolServer` と `probe.Run` を `io.Pipe` でつなぐ。3 種のクライアントそれぞれで、`Outcome == Expect(kind, ServerDual)` と `len(Violations) == 0` を確かめる。
- 移行したクライアントの検証では、`probe.Serve` の 3 種（Legacy は `UnknownBeforeInit` の 3 通りも）に対して `client.Open` と `ListTools` を走らせる。結果の時代が `Expect(ClientDual, kind)` に合うことを確かめる。
- モジュール自身のテストも、同じ組み合わせを持つ。

### 6.5 `cmd/mcpprobe`

```
mcpprobe server -era legacy|dual|modern [-unknown method-not-found|invalid-params|silent] [-log <ファイル>]
mcpprobe client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect legacy|modern|failed] -- <コマンド> [引数…]
```

- `server` は stdin・stdout で探りのサーバーとして動く。Claude Code などの実機に起動させて測るときに使う（knowledge「時代を実測する」）。
  - 記録は `-log` のファイルに追記する。`-log` を省けば stderr に書く（RFP §5: 指定された場所、または stderr）。
- `client` は `--` の後のコマンドを子プロセスとして起動する（自分のプロセスグループで起動し、終わったらグループごと kill する）。
  - 各段の `StepTimeout` は、その段の書き込みと応答待ちの両方を覆う。期限が切れたらプロセスグループを kill する（knowledge「同期書き込みは無界」）。
  - 子プロセスが終わっていれば、その終了状態（`exit status N`、`signal: killed`）を `Report.Error` に入れる（knowledge「子プロセスの失敗は終了ステータスを surface する」）。`cmd.Wait` は、子の stdout を読み終えた後に 1 回だけ呼ぶ。
  - 報告を JSON で stdout に出す。
  - `-expect` があり、結果がそれと違えば、終了コード 1 で終わる。Violations があっても 1 で終わる。
- 配布用のバイナリは作らない。`go run github.com/nlink-jp/mcp/cmd/mcpprobe@<版>` で使う。

### 6.6 テスト

- 探りのサーバーとクライアントを互いにつないだ 9 通りが `Expect` に一致すること（探り役どうしの自己整合）。
- Legacy の `UnknownBeforeInit` の 3 通り。
- 記録が受けた行・書いた行をすべて含むこと。
- echo の検出（求めた版をそのまま返す偽のサーバーを、テストの中で作る）。

## 7. テストの期待値の出どころ（まとめ）

| 対象 | 期待値を決めるもの |
|---|---|
| `Inspect`・`Route` の各枝 | 各行に書いた仕様の節（JSON-RPC 2.0、仕様 Messages・Versioning、旧仕様 Lifecycle・Ping） |
| 版の交渉 | ADR-030 §3、旧仕様 §Version Negotiation、knowledge の echo の項目 |
| `ShapeResult`・結果の形 | 仕様 Messages §ResultType、Caching §Cacheable Results、`_meta` §Per-response |
| 取り消し | 仕様 Cancellation §Behavior Requirements |
| `client.Open` | 仕様 stdio §Backward Compatibility、Versioning §Backward Compatibility |
| 書き込みの詰まり | knowledge「同期書き込みは無界」 |
| `ValidateMarks`・符号化・ヘッダ | 仕様 streamable-http §Schema Extension・§Value Encoding・§Standard Request Headers の例と表 |
| `Classify` | 仕様 streamable-http §Backward Compatibility、Versioning §Compatibility Matrix |
| 探り役の組み合わせ | 仕様 Versioning §Compatibility Matrix（`Expect`） |

横断のテスト:
- **fuzz**: `FuzzReader`・`FuzzInspect`・`FuzzValidateMarks`・`FuzzEncodeValue` を、`-fuzztime` を限った短い実行で `make test` に入れる。
- **`-race`**: `make test` は `-race` で走らせる。
- **参照文書**: `TestTheReferenceNamesEveryExportedName`（toml にならう）。
- **依存**: `go.mod` に `require` が無いことをテストで確かめる（標準ライブラリだけ）。
