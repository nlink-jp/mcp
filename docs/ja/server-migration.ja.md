# 自前の MCP サーバを nlink-jp/mcp に移す — 共通の方針

| 項目 | 値 |
|---|---|
| 状態 | 承認済み（2026-11-27）・実施済み（2026-11-28、32 本すべて）。この方針が各サーバに残した層（取り次ぎの層・引数の読み取り・誤りの型・ジョブの管理）は、その後 nlink-jp/mcptool に移った（組織 ADR-031。mcptool の `docs/ja/migration.ja.md`、2026-11-29 に実施済み）。新しいサーバは mcptool に載せ、この文書には従わない |
| 対象 | 自前の stdio MCP サーバ 32 本（組織 ADR-030 §5 の第 4 段） |
| 前提 | nlink-jp/mcp v0.3.0（EOF の意味の改め。詳細設計 §3.5） |
| 判定役 | 組織 ADR-030、この文書、各リポの ADR |

この文書は nlink-jp/mcp の文書であり、モジュールを使う側への手引きである。各サーバは、この文書に従って
自分の作業として移る（組織 ADR-025 §6: 組織の決定は、各プロジェクトの中で 1 本ずつ行う）。

- 各リポの ADR は、この文書を引いたうえで、そのリポだけの違いを書く。
- あるサーバの作業の中で、この文書に無い判断が要ったら、そのサーバの側では決めない。nlink-jp/mcp に issue を立て
  （ADR-025 §2）、この文書の改めを nlink-jp/mcp の作業として行ってから、サーバの作業に戻る。
- 他のリポが要るもの（§9 の組織 ADR の改訂など）は、そのリポへの issue として書く。どのサーバの計画の段にもしない。

## 1. 家系

32 本は、手書きのプロトコル層を写して分かれた 3 つの家系である（2026-11-27 の調査）。

| 家系 | リポ | いまの公開の形 | 参照実装 |
|---|---|---|---|
| A: lookup 1 系統 | abuse, asn, cert, doh, icloud-relay, mac, malware, rdns, tor-exit, urlscan, vpn, whois | `internal/mcp.Serve(…)`（引数は 4 通り）。`toolsList()` と `toolsCall(…)`（ctx を取るのは 5 本、取らないのは cert・doh・malware・rdns・urlscan・vpn・whois の 7 本） | asn-lookup |
| B: lookup 2 系統 | cve, gti, opencti, otx, shodan, brave-search, web-fetch | `internal/mcp.Server{…}.Serve`、`toolDefinitions()` と `callTool`（otx・brave・web-fetch は `get_usage` を `callTool` の中で答える）。brave・web-fetch は `mcp.New(version, tools…)` | shodan-lookup |
| C: mcpserver | pcap-analyzer-mcp, ask-gemini-mcp, ask-llm-mcp, bigquery-mcp, chrome-pilot-mcp, data-toolbox-mcp, report-studio-mcp, splunk-mcp, video-studio-mcp, voice-studio-mcp, gem-scribe, image-forge, voice-scribe | `mcpserver.New(name, version, *transport.StdioTransport, logger)`・`RegisterTool`・`Serve`。リポによって `Tools`・`Call`・`SetInstructions`・`RequestMeta`・`RawResult` が付く。gem-scribe・image-forge・voice-scribe は `internal/mcp/{mcpserver,transport,jsonrpc}` にある | data-toolbox-mcp |

## 2. 外から見える形は変えない

呼び出し側（`internal/app`・`cmd`）とツールの実装は変えない。プロトコル層の中身だけを `server.ToolServer` にする。
公開の名前は消さない。試験のために足すのはよい（§6）。

- **A・B 家系**: `Serve` / `Server` / `New` の名前と引数を残す。`Serve` の中で、次の 3 つを行う。
  1. `server.New` で `ToolServer` を作る（`Serve` を呼ぶたびに作るので、試験で 2 回呼んでもよい）。
  2. いまのツールの定義の一覧を順に `AddTool` に渡す。
  3. ストリームを `ToolServer.Serve` に渡す。

  各ツールのハンドラは、いまの `tools/call` の処理のうち、**名前で振り分けてから結果を包むまでの部分**を呼ぶ。
  家系 A は `toolsCall`、家系 B は `callTool` である。`get_usage` の扱いと、`toolText`・`capStrings`・`rawText` による包みもこの部分に含まれる。

  - 渡す params は `{name, arguments, _meta}` で、`req.Name`・`req.Arguments`・`req.Meta` から組み立てる。
  - opencti のように `_meta` を ctx に載せて読むリポも、いまと同じ経路で受け取る。
  - 返ってきた結果は `server.Result` に写す。JSON-RPC のエラーを返す経路（params の解釈の失敗、未知のツール）は、モジュールが先に弾くので届かない。

  手書きの `request`・`response`・`rpcError`・`handle`・`initializeResult`・`negotiateProtocolVersion` と、読み書きのループは消す。
- **C 家系**: `mcpserver` パッケージを、モジュールの上の薄い層として書き直す。
  - `transport.NewStdioTransport(in, out)` は、入出力の入れ物として残す。呼び出し側は、いまの in と、dup した out を渡し続ける。中の `bufio.Scanner` と読み書きの処理は消す。
  - `RegisterTool` は登録表に積む。`Serve` が、登録順に `AddTool` してから `ToolServer.Serve(ctx, t.In, t.Out)` を呼ぶ。
  - いまある `Tools()`・`Call()` は登録表から引く。無いリポで、試験のために要るなら足す。
  - `RequestMeta(ctx)` は、ハンドラの入口で `req.Meta` を ctx に載せて残す（`WithRequestMeta` も残す）。
  - `RawResult` と `ContentBlock` は `[]json.RawMessage` に組み直す。それ以外の値は、いまと同じく `json.Marshal` して text block 1 つにする。
  - `SetInstructions` は `Info.Instructions` に渡す。
  - `internal/jsonrpc` のうち、プロトコル層だけが使っていたものは消す。
- **モジュールに渡す値**（全 32 本で同じ）:
  - `Info.Server`: いまの名前と版。
  - `Info.Instructions`: いまの instructions。
  - `Capabilities`・`TTLMillis`・`CacheScope`: 既定のまま。
  - `Options.Workers`: 1。サーバ内の共有の状態（DB のキャッシュ、課金のガード、ジョブの管理）が直列を前提にしているので、いまと同じにする。
  - `Options.QueueDepth`: 256。移行前は、並べて送られた呼び出しを断らずに待たせていた。既定の 16 だと、長い呼び出しの間に 17 件目から -32603「server busy」になる。
  - `ShutdownGrace`・`MaxLine`: 既定のまま。
  - `Logger`: リポにすでにある `slog`（ファイルへ出すリポはそれ）。無ければ stderr への `slog`（Warn 以上）。stdout には JSON-RPC だけを書く。
- **シグナル**: 呼び出し側は、SIGINT と SIGTERM で取り消される ctx（`signal.NotifyContext`）を `Serve` に渡す。モジュールは ctx の取り消しですぐに戻るので、後片づけの defer（一時ファイルの削除、コンテナの停止など）が走る。`context.Background()` を渡すと、SIGTERM でプロセスが落ち、defer が走らない。*（2026-11-28 追加。issue nlink-jp/mcp#1。asn-lookup の移行で見つかった。）*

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
| `"id":null` の要求 | 家系 A・C は通知として黙る。家系 B は `initialize`・`ping`・`tools/list` には答え、それ以外には黙る | -32600 |
| `ping` | 家系 A・B は `{}`、家系 C は -32601 | `{}`（旧方式） |
| parse error | 停止、または詳しい文で続行 | 「parse error」で続行 |
| 枠付け | 家系 A は `json.Decoder` で読む（行の上限が無く、複数行の JSON も 1 行に 2 件も通る）。家系 B・C は 1 行 1 件で、上限を超えると停止（pcap は空回り） | 1 行 1 件。16 MiB を超えた行は -32600 を返して続行 |
| バッチ | -32700 | -32600 |
| panic | 落ちる（pcap・report-studio・web-fetch は isError。report-studio はスタックをログに残す） | -32603 を返して続行。ログに残すのは panic の値だけ |
| stdout への書き込みの失敗 | 家系 C はログに出して読み続ける | 止めて、そのエラーを返す |
| 版 | 固定の 2024-11-05、または旧方式の交渉 | 旧方式の交渉と、新方式の `server/discover` |
| `notifications/cancelled` | 無視 | 待ち行列から外す、または ctx を取り消す |
| ctx の取り消し（SIGTERM など） | 読み取りの合間にしか見ない（待っている間の SIGTERM は効かず、後片づけの defer が走らない） | すぐに抜けて nil を返す（後片づけが走る）。`errors.Is(err, context.Canceled)` で見分けていた呼び出し側の処理は使われなくなるので消す |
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
- `update_db` / `update_list` などの書き込みが途中で取り消されても、半端なファイルが残らないことを、各リポで**試験で**確かめる（一時ファイルに書いてから rename する）。残るなら直す。
  - 試験の形: ctx を待つ取得の代役を使い、クライアントの `CancelNotice` で途中で取り消す。そのうえで、元のファイルがバイト単位で同じであること、一時ファイルが残らないことを確かめる。*（2026-11-28 追加。issue nlink-jp/mcp#1。）*
- **取り消しは失敗ではない。** 取り消しを、取得の失敗と同じ経路（前回の内容で埋める、警告に積んで続ける、ソフトな失敗として扱う）に入れない。
  - どの段でも `ctx.Err()` を見て止め、書き込みの前にもう一度確かめる。
  - 試験は、最初の段だけでなく、どの段でも取り消す（2 本目以降の取得、本文の途中）。
  - *（2026-11-28 追加。issue nlink-jp/mcp#2。家系 A の検証で、mac が最初の登録簿でしか止まらず、残りを欠いた保存先を書き直していた。）*
- **状態を作る・消す外部の命令は、取り消しで途中で殺さない。**
  - `podman run` / `podman rm` などは、`context.WithoutCancel` に上限時間を付けて最後まで動かし、作ったものは記録する。途中で殺すと、記録されないコンテナが残り、後片づけでも止まらない。
  - `exec.CommandContext` が時間切れや取り消しで殺すのは、手元のクライアントだけである。`podman exec` の中の処理は動き続ける（実測）。コンテナの中でも止める。
  - *（2026-11-28 追加。issue nlink-jp/mcp#2。data-toolbox-mcp の検証で見つかった。）*
- **シャットダウンの猶予を過ぎた SIGTERM では、書き込みの途中でプロセスが終わりうる。** 一時ファイルが残りうるので、`cache clear` などの掃除は、それも消す。*（2026-11-28 追加。issue nlink-jp/mcp#2。）*
- 「cancelled は無視する」と書いた文書とコメントを実態に合わせる（brave の usage.md・CLAUDE.md・AGENTS.md・server.go、web-fetch の server.go）。

## 6. 試験

- **モジュールの仕事を確かめる試験は外す。** parse error・バッチ・未知メソッド・ping・版の交渉・id の扱いの試験がこれに当たる。モジュール自身が試験している。
- **サーバを JSON-RPC で動かす試験は、どこにあっても、モジュールの `client` で動かす。** これは `internal/mcp`・`mcpserver`・`tools` の試験も、`internal/app`・`cmd` の配線の試験も同じである。
  - `io.Pipe` の上でサーバ（またはサブコマンドの入口）を動かし、`client.NewLineConn` と `client.Open` で開く。
  - `ListTools` と `CallTool` を使う。
  - ヘルパは、それを使うパッケージの `_test.go` に置く（パッケージをまたいで共有しない）。
  - 握手を手で書かないので、組織 ADR-030 §6 に触れない。
  - JSON-RPC の行をクライアントで再生する中継のヘルパは、通知と ping を、サーバに代わって答えない（受け取ったら試験を落とす）。答えると、それを確かめる試験が何も確かめない。initialize の行には、クライアントが開いたときに受け取った値（版・serverInfo・instructions）だけで答え、値を自分で作らない。開いたときの instructions は、クライアントが受け取った値を比べる。*（2026-11-28 追加・同日改訂。issue nlink-jp/mcp#2。）*
  - 該当する配線の試験の例: abuse・cert・vpn・opencti の `internal/app/app_test.go`、malware の `integration_test.go`、brave・web-fetch の `app_test.go`、pcap・data-toolbox の `cmd/serve_test.go`、chrome-pilot・report-studio の `cmd/root_test.go`。
- **シグナルの試験は、登録したシグナルまで確かめる。** `signal.NotifyContext` の代役は、受け取ったシグナルの一覧に SIGINT と SIGTERM があることを確かめる。*（2026-11-28 追加。issue nlink-jp/mcp#2。）*
- **探りのクライアント 3 種を当てる試験を足す**（ADR-030 §7）。
  - `probe.Run` を、旧方式のみ・両対応・新方式のみの 3 種で走らせる。
  - 結果は `probe.Expect(kind, probe.ServerDual)` と一致し、違反と警告が 0 であること。
  - 雛形は `lib-series/mcp/probe_matrix_test.go`。
- **ツールの定義を直接見る試験**（スキーマが閉じていること、usage.md の網羅）は、AddTool に渡すのと同じ定義の出所から引く。そのための公開の名前（`Tools()` など）が無ければ足す。
- **e2e** は、バイナリを stdio で動かす相手の代役として残す。
  - 壊れた行を送る試験もあるので、モジュールの `client` には移さない。
  - 先に initialize を送り（家系 C の多くはすでに送っている）、答えを id で待つ形に直す。
  - 移行の後の振る舞い（§4 の表）に合わせる。
  - ADR-030 §6 の除外に名指しされていない e2e は、§9 の issue で扱う。

## 7. 文書と版

- 「依存ゼロ」「標準ライブラリのみ」と書いた README の日英・AGENTS.md・CLAUDE.md・doc.go を改める。新しい書き方は「標準ライブラリと、同じ規則で書かれた nlink-jp のモジュール（組織 ADR-030）」。
- CHANGELOG に、新方式への対応と、§4 の表のうちそのリポで変わる行を書く。
- 版は minor を上げる（新方式への対応は機能の追加）。
- 各リポに ADR を置く（日英）。*（2026-11-28 改訂。issue nlink-jp/mcp#2。INDEX は、どのリポにも無いので求めない。）*ADR の置き場が無いリポには `docs/{en,ja}/adr/` を作る。ADR の番号は、そのリポの次の番号。
  - **書くこと**: この文書を引くこと、家系、リポごとの違い（§2〜§5 で当てはまる項）、試験の直し、見つけた不具合。

## 8. 移行のついでに直す、見つかった不具合

それぞれ別の `fix:` コミットにする。移行中に新しく見つけたものも、同じ扱いにする。

| リポ | 不具合 |
|---|---|
| pcap-analyzer-mcp | 上限を超えた行のあと、stdin を二度と読まずに -32700 を書き続ける（`bufio.Scanner` の ErrTooLong の後。推論で、未確認）。移行で直る。試験で確かめる |
| rdns-lookup | `scripts/e2e.sh` が廃止された `workspace_root` を送っている |
| urlscan-lookup | `toolsCall` が `context.Background()` を固定で渡している。`tools.go:248` のコメントが途中で切れている |
| chrome-pilot-mcp | SIGINT で後始末の defer（`m.Shutdown`）が走らない |
| shodan-lookup | 取り消された ctx でクレジットの読み取りが失敗し、検索が止まる（§5） |

## 9. 他のリポへの依存（issue として出す）

- **組織 ADR-030 §6 の除外（nlink-jp/.github への issue）**: 相手の代役として握手を手で書く e2e を、パスで名指しして足す改訂を求める。ADR-030 §6 の検査はまだ check-org に入っていないので、改訂を待つあいだも、サーバの移行は止まらない。
  - `cybersecurity-series/{cert,cve,shodan,vpn}-lookup/e2e/live_test.go`
  - `cybersecurity-series/opencti-lookup/e2e/binary_live_test.go`
  - `cybersecurity-series/{doh,malware,otx,rdns}-lookup/scripts/e2e.sh`
  - `util-series/{brave-search,web-fetch}/scripts/e2e.sh`
  - `util-series/{ask-gemini-mcp,ask-llm-mcp,data-toolbox-mcp}/e2e/`
  - `util-series/report-studio-mcp/e2e/e2e_test.go`

  pcap-analyzer-mcp と voice-studio-mcp の e2e は、すでに名指しされている。
- **各サーバのリポへの issue**（ADR-030 §5「各リポの issue が要件を運ぶ」）: 移行に着手する前に、要件（ADR-030 とこの文書）を運ぶ issue を、そのリポに立てる。移行のコミットとリリースで閉じる。
- **最新タグを使う側**（中継 2 本・クライアント 2 本）が v0.3.0 に上がるのは、それぞれのリポの作業である（ADR-030 §6）。それぞれに issue で知らせる。

## 10. 進め方

1. 最初のサーバの移行の前に、実際の相手（クライアント）を、日付と版をつけて測り直す（ADR-030 §7）。測るのは Claude Code・gem-agent・lagent。時代が変わった相手があれば、ADR-030 の表の改めを、nlink-jp/.github への issue で求める。
2. 参照実装を 1 本ずつ、リリースまで進める。順は asn-lookup（A）→ shodan-lookup（B）→ data-toolbox-mcp（C）。穴が見つかったら、冒頭の手順（nlink-jp/mcp への issue と、この文書の改め）を踏む。
3. 残りは家系ごとに 1 本ずつ進める。
   - 双子・兄弟は組として同じ形にする（ask-gemini と ask-llm、gem-scribe・voice-scribe・image-forge、brave-search と web-fetch）。
   - image-forge は GUI に同梱されているので、image-forge のリリースの手順として、GUI も出し直す（check-org の 16 番）。
4. リリースの前に、家系ごとに 1 回、独立検証を行う（読むだけ。この文書とその家系の ADR に照らす）。
5. 移行が済んだサーバが新方式で開くことを、実機で確かめる。gem-agent に登録された 30 本を、使い捨ての試験で開き直す。
