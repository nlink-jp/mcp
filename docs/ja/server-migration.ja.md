# 自前の MCP サーバを nlink-jp/mcp に移す — 共通の方針

| 項目 | 値 |
|---|---|
| 状態 | 草案（2026-11-27） |
| 対象 | 自前の stdio MCP サーバ 32 本（組織 ADR-030 §5 の第 4 段） |
| 前提 | nlink-jp/mcp v0.3.0（EOF の意味の改め。詳細設計 §3.5） |
| 判定役 | 組織 ADR-030、この文書、各リポの ADR |

各リポは、この文書に従って自分の作業として移す（ADR-025）。リポごとの ADR には、この文書を引いたうえで、
そのリポだけの違いを書く。この文書に無い判断が要ったら、リポの側で決めずに、先にこの文書を改める。

## 1. 家系

32 本は、手書きのプロトコル層を写して分かれた 3 つの家系である（2026-11-27 の調査）。

| 家系 | リポ | いまの公開の形 | 参照実装 |
|---|---|---|---|
| A: lookup 1 系統 | abuse, asn, cert, doh, icloud-relay, mac, malware, rdns, tor-exit, urlscan, vpn, whois | `internal/mcp.Serve(…)`（引数は 4 通り）、`toolsList()` と `toolsCall(ctx, params)` | asn-lookup |
| B: lookup 2 系統 | cve, gti, opencti, otx, shodan, brave-search, web-fetch | `internal/mcp.Server{…}.Serve`、`toolDefinitions()` と `dispatch`。brave・web-fetch は `mcp.New(version, tools…)` | shodan-lookup |
| C: mcpserver | pcap-analyzer-mcp, ask-gemini-mcp, ask-llm-mcp, bigquery-mcp, chrome-pilot-mcp, data-toolbox-mcp, report-studio-mcp, splunk-mcp, video-studio-mcp, voice-studio-mcp, gem-scribe, image-forge, voice-scribe | `mcpserver.New/RegisterTool/Tools/Call/SetInstructions/RequestMeta/RawResult` | data-toolbox-mcp |

## 2. 外から見える形は変えない

呼び出し側（`internal/app`・`cmd`）とツールの実装は変えない。プロトコル層の中身だけを `server.ToolServer` にする。

- **A・B 家系**: `Serve` / `Server` / `New` の名前と引数を残す。中身では、次の 3 つを行う。
  1. `server.New` で `ToolServer` を作る。
  2. いまのツールの定義の一覧を順に `AddTool` に渡す。各ツールのハンドラは、いまの振り分け（`toolsCall` / `dispatch`）を呼ぶ。
  3. `Serve` に渡す。

  手書きの `request`・`response`・`rpcError`・`handle`・`initializeResult`・`negotiateProtocolVersion` は消す。
- **C 家系**: `mcpserver` パッケージを、モジュールの上の薄い層として書き直す。公開の名前は残す。
  - `RegisterTool` は登録表に積む。`Serve` が、登録順に `AddTool` してから `ToolServer.Serve` を呼ぶ。
  - `Tools()`・`Call()` は登録表から引く（試験と in-process の呼び出しのため）。
  - `RequestMeta(ctx)` は、ハンドラの入口で `req.Meta` を ctx に載せて残す（`WithRequestMeta` も残す）。
  - `RawResult` と `ContentBlock` は `[]json.RawMessage` に組み直す。それ以外の値は、いまと同じく `json.Marshal` して text block 1 つにする。
  - `SetInstructions` は `Info.Instructions` に渡す。
  - `internal/transport` と `internal/jsonrpc` のうち、プロトコル層だけが使っていたものは消す。
- **モジュールに渡す値**（全 32 本で同じ）:
  - `Info.Server`: いまの名前と版。
  - `Info.Instructions`: いまの instructions。
  - `Capabilities`・`TTLMillis`・`CacheScope`: 既定のまま。
  - `Options.Workers`: 1。サーバ内の共有の状態（DB のキャッシュ、課金のガード、ジョブの管理）が直列を前提にしているので、いまと同じにする。
  - `QueueDepth`・`ShutdownGrace`・`MaxLine`: 既定のまま。
  - `Logger`: stderr への `slog`（Warn 以上）。stdout には JSON-RPC だけを書く。

## 3. ツールの失敗はツールの結果のまま

- 厳格な引数の解釈は各リポに残す（`decodeArgs`・`DisallowUnknownFields`、cert・vpn の大文字小文字の照合）。`{code,message,details}` を text に入れる isError も残す。
- ハンドラが Go の error を返すのは、本当の内部の失敗だけにする（モジュールが -32603 にする）。C 家系の `(any, error)` は、いまと同じく次のように isError に写す。
  - `*toolerr.Error` は、その JSON にする。
  - それ以外の error は `err.Error()` の text にする。
- 応答の大きさの上限も各リポに残す（cert・vpn・shodan・cve・opencti の 128 KB、`capStrings`、`trimTail`、`capDescription` など）。
- C 家系の ask-gemini・ask-llm が呼び出しごとに出しているログは、薄い層に残す。

## 4. モジュールが決めることは、モジュールに任せる

次の振る舞いは移行で変わる。各リポで旧の振る舞いを再現しない。試験と文書をこちらに合わせる。

| 事象 | 移行の前 | 移行の後（モジュール） |
|---|---|---|
| initialize の前の `tools/*`・未知メソッド | 答える | -32602 |
| 未知のツール | 家系 A は -32602（cert・vpn は isError の `unknown_tool`）、家系 B は isError（`unknown_tool` / `invalid_argument(s)`）、家系 C は -32601 | -32602「unknown tool」 |
| オブジェクトでない `arguments` | ハンドラの isError | -32602 |
| `"id":null` の要求 | 通知として黙る | -32600 |
| `ping` | 家系 A・B は `{}`、家系 C は -32601 | `{}`（旧方式） |
| parse error | 停止、または詳しい文で続行 | 「parse error」で続行 |
| 1 行の上限を超えた行 | 停止（pcap は空回り） | -32600 で続行（16 MiB） |
| バッチ | -32700 | -32600 |
| panic | 落ちる（pcap・report-studio・web-fetch は isError） | -32603、続行 |
| 版 | 固定の 2024-11-05、または旧方式の交渉 | 旧方式の交渉と新方式の `server/discover` |
| `notifications/cancelled` | 無視 | 待ち行列から外す、または ctx を取り消す |
| stdin の EOF | 届いた要求に答えてから終わる | 同じ（v0.3.0） |

- 未知のツールが MCP から isError で届くことは無くなる。そこで `unknown_tool` を usage.md の表から外し、定数は CLI などで使っていなければ消す。usage.md の網羅を確かめる試験も合わせて直す。
- pcap・report-studio・web-fetch が自分で panic を拾っていた処理は外す（モジュールが -32603 にして続ける）。

## 5. 取り消しが本当に効くようになることへの手当て

移行の後は、ハンドラの ctx が呼び出しごとの子になる。`notifications/cancelled` を受けたときと、ハンドラが戻ったときに取り消される。

- 呼び出しより長く生きるものは、サーバの寿命の ctx で動かす。
  - chrome-pilot の Chrome の起動（`exec.CommandContext`）がこれに当たる。このままだと、最初の呼び出しが終わった時点で Chrome が kill される。
  - ジョブを `ServerCtx` / `JobCtx` / マネージャの ctx で動かしているリポは、そのままでよい。
- 課金の後の読み取りや記録は `context.WithoutCancel` にする。shodan の検索の後のクレジットの読み取りがこれに当たる。取り消されると `halt` に入り、以後の検索が止まる。
- ctx を受け取るエンジンには、ハンドラの ctx を渡す（urlscan は `context.Background()` を固定で渡している）。ctx を受け取らないエンジンは、そのままでよい（取り消しても止まらないだけで、結果は書かれない）。
- `update_db` / `update_list` などの書き込みが途中で取り消されても、半端なファイルが残らないことを各リポで確かめる（一時ファイルに書いてから rename する）。残るなら直す。
- 「cancelled は無視する」と書いた文書とコメントを実態に合わせる（brave の usage.md・CLAUDE.md・server.go、web-fetch の server.go）。

## 6. 試験

- **モジュールの仕事を確かめる試験は外す。** parse error・バッチ・未知メソッド・ping・版の交渉・id の扱いの試験がこれに当たる。モジュール自身が試験している。
- **ツールの試験は、モジュールの `client` で動かす。**
  - `io.Pipe` の上で `ToolServer` を `Serve` し、`client.NewLineConn` と `client.Open` で開く。
  - `ListTools` と `CallTool` を使う。
  - ヘルパは各リポの `internal/…/clienttest_test.go` に置く。
  - 握手を手で書かないので、組織 ADR-030 §6 に触れない。
- **探りのクライアント 3 種を当てる試験を足す**（ADR-030 §7）。
  - `probe.Run` を、旧方式のみ・両対応・新方式のみの 3 種で走らせる。
  - 結果は `probe.Expect(kind, probe.ServerDual)` と一致し、違反と警告が 0 であること。
  - 雛形は `lib-series/mcp/probe_matrix_test.go`。
- **Go のツールの定義を直接見る試験**（スキーマが閉じていること、usage.md の網羅）は、AddTool に渡すのと同じ定義の出所から引く。
- **e2e** は、バイナリを stdio で動かす相手の代役として残す。
  - 壊れた行を送る試験もあるので、モジュールの `client` には移さない。
  - 先に initialize を送り（家系 C の多くはすでに送っている）、答えを id で待つ形に直す。
  - 移行の後の振り方（表）に合わせる。
  - これらは ADR-030 §6 の除外に名指しで足す（§9）。

## 7. 文書と版

- 「依存ゼロ」「標準ライブラリのみ」と書いた README の日英・AGENTS.md・CLAUDE.md・doc.go を改める。新しい書き方は「標準ライブラリと、同じ規則で書かれた nlink-jp のモジュール（組織 ADR-030）」。
- CHANGELOG に、新方式への対応と、§4 の表のうちそのリポで変わる行を書く。
- 版は minor を上げる（新方式への対応は機能の追加）。
- 各リポに ADR を置く（日英、INDEX）。ADR の置き場が無いリポには `docs/{en,ja}/adr/` を作る。ADR の番号は、そのリポの次の番号。
  - **書くこと**: この文書を引くこと、家系、リポごとの違い（§3〜§5 で当てはまる項）、試験の直し、見つけた不具合。

## 8. 移行のついでに直す、見つかった不具合

それぞれ別の `fix:` コミットにする。移行中に新しく見つけたものも、同じ扱いにする。

| リポ | 不具合 |
|---|---|
| pcap-analyzer-mcp | 上限を超えた行で読み取りが空回りする（`bufio.Scanner` の ErrTooLong の後。推論で、未確認）。移行で直る。試験で確かめる |
| rdns-lookup | `scripts/e2e.sh` が廃止された `workspace_root` を送っている |
| urlscan-lookup | `toolsCall` が `context.Background()` を固定で渡している。`tools.go:248` のコメントが途中で切れている |
| chrome-pilot-mcp | SIGINT で後始末の defer（`m.Shutdown`）が走らない |
| shodan-lookup | 取り消された ctx でクレジットの読み取りが失敗し、検索が止まる（§5） |

## 9. 組織 ADR-030 §6 の除外に足すもの（組織 ADR の改訂）

相手の代役として握手を手で書く e2e を、パスで名指しする。

- `cybersecurity-series/{cert,cve,shodan,vpn}-lookup/e2e/live_test.go`
- `cybersecurity-series/opencti-lookup/e2e/binary_live_test.go`
- `cybersecurity-series/{doh,malware,otx,rdns}-lookup/scripts/e2e.sh`
- `util-series/{brave-search,web-fetch}/scripts/e2e.sh`
- `util-series/{ask-gemini-mcp,ask-llm-mcp,data-toolbox-mcp}/e2e/`
- `util-series/report-studio-mcp/e2e/e2e_test.go`

pcap-analyzer-mcp と voice-studio-mcp の e2e は、すでに名指しされている。

## 10. 進め方

1. 参照実装を 1 本ずつ、リリースまで進める。順は asn-lookup（A）→ shodan-lookup（B）→ data-toolbox-mcp（C）。穴が見つかったら、この文書を先に直す。
2. 残りは家系ごとに 1 本ずつ進める。
   - 双子・兄弟は組として同じ形にする（ask-gemini と ask-llm、gem-scribe・voice-scribe・image-forge、brave-search と web-fetch）。
   - image-forge は GUI に同梱されているので、出した後に GUI も出し直す。
3. リリースの前に、家系ごとに 1 回、独立検証を行う（読むだけ。この文書とその家系の ADR に照らす）。
4. 全部が済んだら、中継 2 本・クライアント 2 本を最新タグに上げる。
5. 移行が済んだサーバが新方式で開くことを実機で確かめる。gem-agent に登録された 30 本を、使い捨ての試験で開き直す。
