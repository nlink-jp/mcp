# アーキテクチャ: mcp

> Date: 2026-11-27
> Status: 承認済み（2026-11-27。判断 13・14 を含む）
> 要件: [mcp-rfp.ja.md](mcp-rfp.ja.md)（承認済み 2026-11-27）。根拠: 組織 ADR-030
> 読んだ仕様: `modelcontextprotocol/modelcontextprotocol` のコミット 2bbace5（2026-11-24）の
> `docs/specification/2026-07-28/` と `docs/specification/2025-11-25/`。以後この版に固定する

## 1. 全体像

モジュール `github.com/nlink-jp/mcp` は、6 つのパッケージからなる。どのパッケージも標準ライブラリだけを使い、`go 1.23` でビルドできる。

| パッケージ | 受け持つ RFP 項目 | 使う側 |
|---|---|---|
| `mcp`（ルート） | 2(a) 共通 | 他のすべて、利用側 |
| `mcp/wire` | 2(b)・2(c) の枠付け（1 行 1 メッセージ、行の長さの上限） | `server`・`client`、中継（2(b)-2 の枠付け） |
| `mcp/server` | 2(b)-1 ツールサーバー、2(b)-2 下位層 | サーバー 32 本、中継 2 本 |
| `mcp/client` | 2(c) クライアント | gem-agent・lagent、mcp-bridge の `inspect` |
| `mcp/httpwire` | 2(d) HTTP | mcp-bridge・slack-mcp-extender（`server` も x-mcp-header の検査に使う） |
| `mcp/probe` と `cmd/mcpprobe` | 2(e) 探り役 | 各リポのテスト、実機の測定 |

```mermaid
flowchart LR
  subgraph consumer_server[サーバー]
    tools[ツールとハンドラ]
  end
  subgraph consumer_client[クライアント]
    spawn[起動・サンドボックス・kill]
  end
  subgraph relay[中継]
    httpio[POST・SSE・OAuth]
  end
  tools --> S[server.ToolServer]
  S --> F[server.Frontend]
  F --> W[wire]
  spawn --> C[client.Client]
  C --> LC[client.LineConn]
  LC --> W
  httpio --> H[httpwire.Tracker / Classify]
  relay -. 自分の顔 .-> F
  relay -. inspect .-> C
  S -. 印の検査 .-> H
  P[probe（モジュールの他のパッケージを使わない）]
```

データの流れ:

- **サーバー**: 利用側は stdin・stdout を `ToolServer` に渡す。`ToolServer` は `wire` で 1 行ずつ読み、`Frontend` に通す。`Frontend` は時代を決め、自分で答えるもの（`initialize`、`server/discover`、`ping`、不正な要求）には答える。答えないものを `ToolServer` に返す。`ToolServer` は `tools/list` に答え、`tools/call` をハンドラに渡し、結果を時代に合わせた形にして書く。
- **クライアント**: 利用側は子プロセスを起動し、その stdin・stdout と kill の関数を `LineConn` に渡す。`client.Open` が探りと旧方式への戻りを行う。以後 `ListTools`・`CallTool` が要求を書き、応答を突き合わせる。
- **中継**: 中継は、クライアント側の行を `wire` で読み書きし（上限と長すぎる行の扱いはモジュールのもの）、今までどおり転送する。上流へ POST するたびに `httpwire.Tracker` からヘッダを得る。上流の応答は `Tracker` に通し、交渉された版と、ツールのスキーマを覚えさせる。不正な印のツールはそこで除かれる。2xx でない応答は `httpwire.Classify` で判定する。手元で答える要求（slack-mcp-extender の追加ツール）は、`server.Inspect` で読み、`server.ShapeResult` で時代に合わせた形にする。

## 2. 部品と契約

### 2.1 `mcp`（ルート）

**持つもの**: 版の一覧（旧方式 `2025-11-25`・`2025-06-18`・`2024-11-05`、新方式 `2026-07-28`）、`Era`（Legacy・Modern）、`_meta` の予約キーの定数、`Implementation{Name, Version}`、JSON-RPC のエラー型 `*Error{Code, Message, Data}` とコードの定数、新方式のエラーと認められるコードかを答える `IsModernErrorCode`。

**契約**: 定数と小さな型だけを持つ。入出力をせず、状態を持たない。`IsModernErrorCode` が真を返すのは、2026-07-28 が定義する `-32020`・`-32021`・`-32022` だけである。`-32020`〜`-32099` の範囲でも、定義されていないコードは認めない（仕様: 定義されていないコードを出してはならないので、それを受けても新方式の印にはならない）。

**持たないもの**: 2025-03-26（ADR-030 §3）。組織独自のエラーコードは定数として持たない。必要になれば `-32768`〜`-32000` の外に置く。

### 2.2 `wire`

**持つもの**: 上限つきの行読み取り（`Reader`）と、1 行を 1 回で書く書き込み（`Writer`。直列化つき）。公開するのは、中継が RFP 2(b)-2 の枠付けをモジュールから受けるためである。

**契約**: `Reader.Next()` は、改行までの 1 行を返す。上限を超えた行は、改行まで読み捨てて「長すぎた」と知らせ、次の行から読み続ける（クライアントの読み取りは、長すぎる行の時点で終える。詳細設計 §3.1）。空行は飛ばす。`Writer.Write(msg)` は JSON を詰めて改行を足し、1 回の `Write` で書く。複数のゴルーチンから呼べる。

**持たないもの**: JSON の意味。期限（呼ぶ側が持つ）。

### 2.3 `server`

2 層からなる。

**`Frontend`（下位層、RFP 2(b)-2）**

- `Inspect(line) Incoming` — 状態を持たない純粋関数。1 行を読み、種類（要求・通知・応答・不正）、`id`、`method`、`params`、`_meta`、時代、版、不正なら JSON-RPC のエラー（コードと文言）を返す。
- `Frontend.Route(in) (out, reply, mine)` — 時代の選択の表（詳細設計 §3.3）を実装する状態機械。プロセスが `initialize` を受けたかを覚える。`initialize`・`server/discover`・`ping`・通知・時代と版の誤りには、自分で `reply` を作る。それ以外は `mine=true` として呼ぶ側に返す。返す要求は、新方式なら版の検査を通っている。
- `ShapeResult(in, info, result)` — 呼ぶ側が作った結果を、その要求の時代の形にする。新方式なら `resultType` と `_meta.serverInfo` を足す。
- 応答に載せる `capabilities`・`serverInfo`・`instructions` は、呼ぶ側が `Info` で渡す。中継が上流を開いた後に分かる値は `SetInfo` で差し替える（以後の応答から使う）。

**`ToolServer`（RFP 2(b)-1）**

- `New(info, opts)`、`AddTool(tool, handler) error`、`Serve(ctx, in, out) error`。
- `Frontend` の上で、ツールの一覧（登録順）、`tools/list`、`tools/call`、取り消し、作業者（ワーカー）の数、終了の手順を持つ。
- ハンドラは `func(ctx, *Request) (*Result, error)`。`Request` は引数・その要求の `_meta` 全体・時代・版を持つ。
  - ツールの失敗は `Result{IsError: true}` で返す。
  - `error` を返すのは、サーバーの内部の失敗のときに限る。これは `-32603` になる。
  - ハンドラが panic しても、モジュールが受け止めて `-32603` にする。
- `notifications/cancelled` を受けると、まだ始まっていない呼び出しは列から外し、走っている呼び出しはハンドラの context を取り消す。どちらの場合も、その要求には何も書かない。

**持たないもの**: 引数のスキーマ検査（各サーバーの strict args のテストが持つ）、応答の大きさの上限、`{code, message, details}` の中身、作業ディレクトリの判定（pathguard）、resources・prompts、ログの通知。

### 2.4 `client`

- `Conn` — メッセージを 1 つずつ送り受けする口: `Send(ctx, msg) error`、`Recv() ([]byte, error)`、`Close() error`。
- `NewLineConn(r, w, abort, opts)` — stdio 用の `Conn`。`Send` は期限を書き込みの**前**に張る。期限が切れると、利用側が渡した `abort`（子プロセスの kill）を呼んで詰まった書き込みを解き、`ErrNotSent` を返す。
- `Open(ctx, conn, opts) (*Client, error)` — 探り（`server/discover`）、新方式の版の選択、旧方式への戻り（`initialize` と `notifications/initialized`）。判定した時代は、その `Client` が生きている間（= そのプロセスの間）保つ。
- `Client.ListTools`・`Client.CallTool` — 要求 `id` の採番、`_meta` の組み立て、応答の突き合わせ、`resultType` の読み取り、ページングの上限。
- `Client.Done()`・`Client.Err()` — 読み取りが終わったこと（相手の終了・長すぎる行）とその原因。
- 相手からの要求: 旧方式（または時代がまだ決まっていない間）は、`ping` に `{}` で答え（旧仕様 Ping: どちらの側も送れて、受け手は MUST respond）、それ以外を `-32601` で断る。どちらも別のゴルーチンから、期限付きで書く。新方式では書かずに捨てる（仕様 stdio: クライアントは応答を書いてはならない）。

**持たないもの**: プロセスの起動・サンドボックス・kill と再起動（`abort` は利用側の関数）、エラーの表示、ツール結果の中身の解釈（ブロックはそのまま返す）、結果のキャッシュ、取り消しの後の kill。

### 2.5 `httpwire`

- `EncodeValue`（Base64 の哨兵の規則）と `ParamValue`（型ごとの文字列化）。
- `ValidateMarks(inputSchema) ([]Mark, error)` — `x-mcp-header` の印の検査。印の場所（`properties` の鎖）と見出し名を返す。
- `RequestHeaders(body, legacyVersion, schemas)` — 本文から標準ヘッダと `Mcp-Param-*` を作る。
- `Tracker` — 中継の上流側の状態。出ていく要求の `id` と `method` を覚える。戻ってきた `initialize` の結果から版を、`tools/list` の結果からツールの印を覚える。`tools/list` の結果からは、印が不正なツールを除く。`Outgoing(body) (http.Header, error)`、`Incoming(body) ([]byte, []Rejection, error)`。
- `Classify(id, status, contentType, body) Outcome` — 上流の HTTP 応答を、「そのまま届ける」「受理だけ（202）」「SSE を読む」「失敗を作って届ける」に分ける。最後の場合は、新方式のエラーと認められない JSON-RPC のエラーを作る。これによって、両対応のクライアントは旧方式へ戻れる。

**持たないもの**: 通信そのもの（POST、SSE の読み取り、`Mcp-Session-Id`、OAuth、TLS、再試行）、HTTP のサーバー側の照合、時代の変換。

### 2.6 `probe` と `cmd/mcpprobe`

- 探りのサーバー 3 種（Legacy・Dual・ModernOnly）と、探りのクライアント 3 種（LegacyOnly・Dual・ModernOnly）。
  - サーバーは受けた行と書いた行をすべて JSON Lines で記録する（指定した場所、無ければ stderr）。
  - クライアントは開き方と `tools/list` を通し、その手順を報告する。
- `Expect(clientKind, serverKind)` — 仕様の互換性表から引いた、期待する結果。
- `cmd/mcpprobe server -era …` と `cmd/mcpprobe client -era … -- <コマンド>`（`go run` で使う）。

**契約**: 探り役は `server`・`client`・`httpwire` のコードを使わない。版の文字列も含めて、仕様の文から直接書く。モジュールを自分自身で確かめることにならないようにするためである（§4 判断 7）。

**持たないもの**: ツールの呼び出し（`probe_echo` を 1 つ持つが、呼ぶのは利用側のテストが望むときだけ）、HTTP の探り。

## 3. 範囲外

RFP §3 Out of Scope のとおり。設計の中で改めて範囲外としたものは次のとおり。

- 中継の時代の変換。`Frontend` と `client` と `httpwire` を組み合わせれば書ける。ただし、組み合わせ方の方針は中継の設計に属する。
- クライアントの結果キャッシュ（`ttlMs` は値として返すだけ）と、時代の判定の再起動をまたぐ保存（仕様では MAY）。
- JSON-RPC のバッチは、送らず、読まない（RFP Out of Scope）。サーバーは配列に `-32600` を返す。クライアントは配列の行を読めない行として捨てる。
- サーバーの stdout への書き込みの期限。参照する文書に要求が無い（knowledge の項目はクライアントから子プロセスへの書き込みの話）。
- HTTP の `HeaderMismatch` を受けた後の `tools/list` と再試行（仕様の SHOULD）。中継のものである。

## 4. 明らかでない判断

| # | 判断 | 採った案 | 代案と、採らなかった理由 |
|---|---|---|---|
| 1 | サーバーの並行処理 | 読み取りは 1 本のゴルーチンで止めずに回す。`tools/call` だけを列に積み、作業者は既定で 1 本。列が一杯なら、その `tools/call` に `-32603`「server busy」を返す（読み取りを止めないので、`ping` と取り消しは読み続けられる） | **すべて直列**（今の骨格）: 走っている呼び出しの間に `notifications/cancelled` を読めない。**既定で並行**: 直列を前提に書かれたハンドラ（DuckDB の作業領域、ジョブの管理）にデータ競合を持ち込む。並行にするかは各サーバーが選ぶ |
| 2 | 新方式の要求をどう見分けるか | `_meta` に新方式の要求キー（`protocolVersion`・`clientCapabilities`・`clientInfo`・`logLevel`）が 1 つでもあれば新方式とする。必須キーが欠けていれば `-32602` | **`protocolVersion` だけで見る**: `clientCapabilities` だけを持つ壊れた新方式の要求が、旧方式として通ってしまう |
| 3 | `initialize` の前の、`_meta` の無い要求 | `-32602`（`ping` だけは答える） | **旧方式として寛容に通す**（今の骨格）: 旧方式の仕様は初期化を最初のやり取りと定める（MUST）。新方式の仕様も、`_meta` の欠けた要求に `-32602` を求める。どちらの読み方でも誤りは 1 つで済む |
| 4 | 旧方式の結果の形 | 旧方式の要求には今の形で答える（`resultType`・`ttlMs`・`serverInfo` を付けない） | **両時代で同じ形**: 害は無い。だが旧方式のクライアントから見える応答が今と変わり、各サーバーの既存テストを一斉に書き換えることになる |
| 5 | `supportedVersions` と `UnsupportedProtocolVersionError.data.supported` に何を並べるか | 新方式の版だけを並べる | **旧方式の版も並べる**（仕様の例の 1 つにある）: 新方式の要求の中で旧方式の版を選ぶ道は無い。並べると、クライアントを誤った再試行に誘う |
| 6 | `ttlMs`・`cacheScope` の既定値 | 300000（5 分）、`private`。サーバーは変えられる | **`public`**: 共有の中継が、利用者の違う応答を混ぜてよいと読める。設定によってツールの一覧が変わるサーバーがある（鍵があるときだけ出るツール）。誤っても損をしない方を既定にする。**長い TTL**: 再起動をまたいで保存するクライアントが、更新後の新しいツールを見落とす |
| 7 | 探り役の作り | 仕様の文から直接、モジュールのコードを使わずに書く | **モジュールの `client` で両対応の探りを作る**: 量は減る。だが「モジュールのサーバー × モジュールのクライアント」の組で、同じ読み違いが打ち消し合って見えなくなる |
| 8 | 書き込みの詰まりを解く手段 | 利用側が `abort`（kill）を `LineConn` に渡し、モジュールは期限切れのときにそれを呼ぶ | **モジュールが stdin を閉じる**: 閉じても、詰まった `Write` は解けない（読み口が閉じたときに EPIPE で解ける。knowledge）。**`abort` を持たない**: 期限切れの後も書き込み中のゴルーチンとロックが残る |
| 9 | 相手が答えた旧方式の版 | どの文字列でも受け入れて覚える（HTTP のヘッダに使う）。知らない版なら、利用側のロガーに一度だけ出す。**旧仕様の SHOULD（disconnect）からの意図した逸脱** | **知らない版なら切る**（仕様の SHOULD）: 2025-03-26 を名乗る web-fetch のように、今動いている接続を、クライアントの移行が先に壊す（ADR-030 §5 ではクライアントがサーバーより先に移行する） |
| 10 | HTTP の失敗をクライアントにどう届けるか | JSON-RPC のエラーの本文ならそのまま届ける。それ以外（空・HTML など）は `-32603` のエラーを作って届ける | **HTTP の状態コードを JSON-RPC のコードに写す**: 新方式のコードと紛れる余地を作る。仕様では、作ったエラーが相手のエラーと紛れてはならない |
| 11 | `tools/list` の順 | 登録順 | **名前順**: 今のサーバーが見せている順（`get_usage` を先頭に置くなど）が変わり、各サーバーの既存の一覧テストも変わる。どちらも決まった順であることに違いは無い |
| 12 | 行の長さの上限の既定値 | サーバー・クライアントとも 16 MiB。利用側が変えられる | 今の上限は 1 MiB〜16 MiB とまちまちである（web-fetch 16 MiB、gem-agent 10 MiB、mcp-bridge 8 MiB、骨格 1 MiB）。どのサーバーも、移行で今より厳しくならないようにする |
| 13 | 開き方の本文（探り・`initialize`・`notifications/initialized`）をどこで作るか | `client` が作る。HTTP でも、`client` を中継の HTTP の上の `Conn` で使う（mcp-bridge の `inspect`）。`httpwire` は作らない。**RFP 2(d) の書き方（開き方の本文は `httpwire`）からの置き場所の変更で、運用者の承認が要る** | **`httpwire` にも作る**: 同じ本文と同じ戻りの規則が 2 か所になる。それは ADR-030 が終わらせようとしている写しそのものである。転送するだけの中継（mcp-bridge、slack-mcp-extender）は、開き方の本文を自分では作らない。クライアントが作ったものを通すだけなので、`httpwire` に作っても使う側が無い |
| 14 | `AddTool` の検査 | 名前（仕様 Tool Names の SHOULD を必須として）、重複、`inputSchema` の形、`x-mcp-header` の印を検査する。**RFP が名指ししていない入力の検査で、運用者の承認が要る** | **検査しない**: 自分のサーバーが、HTTP のクライアントに捨てられるツール（印が不正）や、一覧で衝突するツールを出しても、移行のテストで見つからない |
| 15 | 意図した SHOULD からの逸脱 | `CancelNotice` の既定は false（旧仕様・仕様 Cancellation の「期限切れの要求は取り消す」SHOULD に対して）。送るかどうかは利用側が決める（RFP 2(c)）。`Open` は `initialize` を取り消さない（旧仕様: MUST NOT be cancelled） | **既定で送る**: gem-agent と lagent は送らないと決めている。送った直後に kill するので、協力的なサーバーにも行動する時間が無い（knowledge） |

## 5. RFP 項目との対応

| RFP | 部品 |
|---|---|
| 2(a) 版・`_meta` キー・エラーコード・`resultType` | `mcp`、`server.ShapeResult` |
| 2(b)-1・2(b)-2 枠付け | `wire` |
| 2(b)-1 時代の選択・版・`server/discover`・`ping`・失敗の返し方 | `server.Frontend` |
| 2(b)-1 結果の形・`tools/list` の順・取り消し・ハンドラに渡すもの・ツールの失敗 | `server.ToolServer` |
| 2(b)-2 下位層 | `server.Inspect`・`Frontend`・`ShapeResult` |
| 2(c) 開き方・突き合わせ・`resultType`・取り消し | `client.Client` |
| 2(c) 期限と詰まりの解除 | `client.LineConn` |
| 2(d) 標準ヘッダ・`x-mcp-header`・符号化 | `httpwire.RequestHeaders`・`ValidateMarks`・`EncodeValue`・`ParamValue` |
| 2(d) 応答の判定・旧方式の版ヘッダ | `httpwire.Classify`・`Tracker` |
| 2(d) 開き方の本文 | `client`（判断 13。`inspect` は `client` を HTTP の `Conn` の上で使う） |
| 2(e) 探り役 | `probe`・`cmd/mcpprobe` |
| Input/Output（上限・ログ） | `wire`、各 `Options.Logger` |
| External Dependencies（標準ライブラリ・`go 1.23`） | `go.mod`、`make` の検査（開発計画） |

どの部品も RFP のいずれかの項目を受け持つ。RFP の外のものは持たない（§3）。
