# 開発計画: mcp

> Date: 2026-11-27
> Status: 承認済み（2026-11-27。判断 13・14 を含む）
> 上位文書: [mcp-rfp.ja.md](mcp-rfp.ja.md)、[architecture.ja.md](architecture.ja.md)、[design.ja.md](design.ja.md)

## フェーズ概要

| Phase | 内容 | 終わりの印 |
|---|---|---|
| 1 | 設計（この 3 文書） | 独立した検証 1 回の後、運用者が承認する |
| 2 | Core: `mcp`、`wire`、`server`、`client` | 下の完了条件 |
| 3 | Features: `httpwire`、`probe`、`cmd/mcpprobe` | 下の完了条件 |
| 4 | Release: 文書、リリース前の検証、v0.1.0 | lib-series に v0.1.0 |

各 Phase は、終わった時点で単独でレビューできる。Phase 2 はサーバーとクライアントだけで閉じ、Phase 3 はそれを使う。

## Phase 1: 設計（完了 2026-11-27）

### タスク

1. アーキテクチャ・詳細設計・開発計画を `docs/{ja,en}/` に書く。
2. 独立した検証を 1 回行う。問いは決めておく（ADR-029 §2）。
   - RFP の各項目が部品に対応し、各部品が RFP の項目に対応するか（欠けも、はみ出しも無いか）。
   - 各部品の入力・出力・上限・失敗と敵対的な入力の扱い・テストの期待値が決まっているか。
   - 仕様（コミット 2bbace5）と食い違う点は無いか。knowledge の MCP の項目（キャンセル、中継の未応答、書き込みの詰まり、版の echo、時代の実測）に反する点は無いか。
3. 著者が所見を分ける（直す・設計の変更の依頼・範囲外）。
4. 運用者が承認する。

### 完了条件

- 3 文書が日英でそろっている。
- 検証の所見と、その扱いが記録されている（この文書の末尾）。
- 運用者が承認している。

## Phase 2: Core 実装

### 前提条件

- Phase 1 の承認。
- リポジトリの作成（`_wip/mcp` で `git init`、CONVENTIONS.md Phase 2 のひな形、`Makefile`、`go.mod` は `go 1.23`）。作るのは運用者の判断の後とする。

### タスクと完了条件

| # | タスク | 完了条件 |
|---|---|---|
| 2.1 | `mcp`（ルート） | 詳細設計 §2 のテストが通る |
| 2.2 | `wire` | §3.1 のテストと `FuzzReader`（短い実行）が通る |
| 2.3 | `server.Inspect`・`ErrorReply` | §3.2 の表の全行と `FuzzInspect` が通る |
| 2.4 | `server.Frontend`・`ShapeResult` | §3.3 の全枝と §3.4 の全セルが通る。戻りの条件を反転させるとテストが落ちることを手で 1 回確かめる |
| 2.5 | `server.ToolServer` | §3.5 のテスト（探り役との組み合わせと `x-mcp-header` の印の検査を除く）が `-race` で通る。`Workers=1` と `4` の両方で通る |
| 2.6 | `client.LineConn` | stdin を読まない相手、ロック待ちの 2 本目の呼び出し、`abort` の呼び出しのテストが通る |
| 2.7 | `client.Open`・呼び出し・読み取り | §4.6 のテスト（探り役との組み合わせを除く）が `-race` で通る |
| 2.8 | モジュール内の結合 | `ToolServer` と `client` を `io.Pipe` でつなぎ、新方式・旧方式の両方で `tools/list` と `tools/call` が往復する |

各タスクは 1 つ以上の小さな型付きコミットにする。テストは実装と同じコミットに入れる。

## Phase 3: Features

### タスクと完了条件

| # | タスク | 完了条件 |
|---|---|---|
| 3.1 | `httpwire.EncodeValue`・`ParamValue` | 仕様 §Value Encoding の表の 5 行と `FuzzEncodeValue` が通る |
| 3.2 | `httpwire.ValidateMarks` と `AddTool` での使用 | §5.1 の制約ごとの否定例と `FuzzValidateMarks` が通る。`ToolServer.AddTool` に印の検査を足し、§3.5 の該当テストが通る |
| 3.3 | `httpwire.RequestHeaders`・`Tracker` | §5.3・§5.4 のテストが `-race` で通る |
| 3.4 | `httpwire.Classify` | §5.5 の表の全行が通る。`Classify` と `client.Open` をつないで、旧方式の HTTP の上流への戻りを確かめる |
| 3.5 | `probe` | §6.6 の 9 通りが `Expect` に一致する |
| 3.6 | `probe` とモジュールの組み合わせ | `ToolServer` に対して探りのクライアント 3 種、`client` に対して探りのサーバー 3 種（Legacy は 3 通り）が `Expect` に一致し、Violations が 0 件 |
| 3.7 | `cmd/mcpprobe` | `make build` で `dist/` に出る。`go run ./cmd/mcpprobe client -era dual -- go run ./cmd/mcpprobe server -era legacy` の報告が `legacy` になる |

## Phase 4: Release

### タスク

1. README.md・README.ja.md・CHANGELOG.md・AGENTS.md・CLAUDE.md を書く。
2. 参照文書 `docs/{en,ja}/reference` を書き、`TestTheReferenceNamesEveryExportedName` を通す。
3. 依存のテストを通す（`go.mod` に `require` が無い）。
4. リリース前に、独立した検証を 1 回行う。照らすのは実装と詳細設計である。その後、修正の差分に 1 回行う。3 回目は運用者の許可が要る。修正の差分の検証で high が出たら、設計に戻る（ADR-029 §4）。
5. CONVENTIONS.md §Release Checklist に従って v0.1.0 を出す。
   - ライブラリなので、配布物・notarize・Homebrew は無い。`make vuln` は通す。
   - lib-series の傘のリポジトリにサブモジュールとして加える。org の profile README に載せる。`check-org.sh` を通す。
6. 得た知見を `nlink-jp/knowledge` に返す。

### 完了条件

- v0.1.0 のタグと GitHub のリリースがある。
- lib-series の傘のリポジトリのポインタが更新されている。
- `check-org.sh` が通る。

## 依存（この計画の段には含めない — ADR-025）

v0.1.0 の後に、各リポが自分の作業として行う。ADR-030 §5 の順で、各リポの issue が運ぶ。

- mcp-bridge・slack-mcp-extender の移行（`httpwire.Tracker`・`Classify`、slack-mcp-extender は追加ツールに `server.Inspect`・`ShapeResult`。時代の変換をするかは各設計で決める）。
- gem-agent・lagent・shell-agent-v2 の移行（`client.Open` と `LineConn`。`abort` には今の kill の関数を渡す）。*（注記 2026-11-27: shell-agent-v2 は移行せずアーカイブした。組織 ADR-030 §5 もそのように改めた。）*
- サーバー 32 本の移行（`server.ToolServer`。lookup の 2 系統を先に）。
- `check-org.sh` への ADR-030 §6 の検査の追加（`.github`）。
- 実機の測り直し（`cmd/mcpprobe server` を使う。ADR-030 §7）。

## リスクと対策

| リスク | 対策 |
|---|---|
| 仕様の読み違いが、モジュールと探り役の両方に入る | 探り役はモジュールのコードを使わずに、仕様の文から直接書く（アーキテクチャ §4 判断 7）。リリース前の検証で、探り役の `Expect` と各規則を仕様の節と突き合わせる |
| 並行にしたハンドラのデータ競合 | 既定は作業者 1 本。並行にするかは各サーバーの移行の中で決める |
| 実機のクライアントが、仕様より厳格または寛容になる | リリースの後、最初のサーバー移行の前に、`cmd/mcpprobe` で実機を測り直す（依存の節） |
| 次の改訂で仕様が動く | 読む版をコミット 2bbace5 に固定した。後の改訂は、本モジュールの新しいリリースで扱う（ADR-030 §3） |

---

## 設計の検証の記録

**2026-11-27、1 回目（予定どおり 1 回で終える）。** 独立したレビュアーが、問いを決めたうえで、日本語の 3 文書を RFP・仕様（2bbace5）・ADR-030/029・knowledge と照らした。所見は 20 件（high 2、medium 9、low 9）と、範囲外の記録 2 件である。著者が次のように分けた。

| # | 重さ | 所見 | 扱い |
|---|---|---|---|
| F1 | high | クライアントが旧方式の `ping` を断る（旧仕様 Ping: どちらの側も送れる、MUST respond） | 直した: 旧方式・時代が未定の間は `{}` で答える（設計 §4.4） |
| F2 | high | `Classify` が `id` の無い・違うエラー本文をそのまま届け、クライアントの要求が未応答で残る | 直した: 渡された `id` に書き換える（§5.5） |
| F3 | medium | 下位層の枠付けを中継が受けられない | 直した: `wire` を公開した（アーキテクチャ §2.2） |
| F4 | medium | 上流から得た値を、中継がいつ渡すかが決まっていない | 直した: `Frontend.SetInfo`（§3.3） |
| F5 | medium | 壊れた `params` の `initialize` の扱いが、2 か所で食い違う | 直した: `Inspect` の `params` の検査から `initialize` を除く（§3.2） |
| F6 | medium | 版より先に他の項目を検査し、後の版のクライアントを誤って旧方式に戻す | 直した: 版を先に見る（§3.3-5） |
| F7 | medium | 新方式の相手にクライアントが応答を書く（仕様 stdio: MUST NOT） | 直した: 新方式では捨てる（§4.4） |
| F8 | medium | `404` と `-32601` の組を新方式と見なしていない（RFP 2(d)） | 直した: `Modern = true`（§5.5） |
| F9 | medium | 印の検査が draft-07 のキーワードを見落とす | 直した: `dependencies`・`additionalItems`・配列の `items` を足した（§5.1） |
| F10 | medium | 5000 を超えたツールを、印を確かめずに通す | 直した: 除いて `Rejection`「limit」にする（§5.4） |
| F11 | medium | Phase 2 の完了条件が、Phase 3 の探り役と `ValidateMarks` に依存する | 直した: 探り役と印の検査を Phase 3 の条件に移した |
| F12 | low | 列が一杯で読み取りが止まり、`ping` と取り消しが読めない | 直した: `-32603`「server busy」（判断 1、§3.5） |
| F13 | low | `LineConn` の `abort` の回数・ロック待ちでの期限・`abort` の後の `Send` が決まっていない | 直した（§4.1） |
| F14 | low | SHOULD からの逸脱が、逸脱と明記されていない。`initialize` を取り消さないことも書かれていない | 直した（判断 9・15、§4.2） |
| F15 | low | 探りの記録の既定が、RFP §5（無ければ stderr）と違う | 直した: 既定を stderr にした（§6.5） |
| F16 | low | `mcpprobe client` が子の終了状態を報告せず、書き込みの期限も書かれていない | 直した（§6.5） |
| F17 | low | `mine` の向きがアーキテクチャと詳細設計で逆 | 直した |
| F18 | low | 細かな未決（版の一覧の形、id の型、文字列でない `method`、`1e3`、content type の引数、`-32022` の 2 回目の失敗、探りの時刻） | 直した（§1・§2・§3.2・§4.2・§5.2・§5.5） |
| F19 | low | RFP に無いもの（`AddTool` の検査、クライアントのバッチ読み取り、内容の補助関数、`Tools()`、`ErrInputRequired`） | バッチ読み取り・補助関数・`Tools()`・`ErrInputRequired` は削った。`AddTool` の検査は残し、判断 14 として**運用者の承認を求める** |
| F20 | low | RFP 2(d) は開き方の本文を `httpwire` に置くが、設計は `client` に置き、HTTP の `Conn` の作り方も書いていない | 作り方を §5.5 に書いた。置き場所の変更は判断 13 として**運用者の承認を求める**。英語版は Phase 1 の残りの作業だった（その後に書いた） |

範囲外として記録したもの（アーキテクチャ §3）: サーバーの stdout への書き込みの期限。`HeaderMismatch` の後の再試行（中継のもの）。

2 回目の検証はしない（ADR-029 §4: 設計の検証は 1 回。直した差分の確かめは、運用者の承認に委ねる）。

**2026-11-27、運用者が設計を承認した。** 判断 13（開き方の本文は `client` が作る）と判断 14（`AddTool` の検査）も、あわせて承認された。Phase 1 はこれで終わる。Phase 2 の前提のリポジトリの作成は、運用者の判断を待つ。

## リリース前の検証の記録

**2026-11-27、1 回目（実装を詳細設計と照らす）。** 独立したレビュアーが、問いを決めたうえで検証した。所見は high 2・medium 5・low 3 と、テストの抜け、設計の穴である。Go 1.23 より新しい API は使っていない（`go vet` の `stdversion` で確かめた）。著者は次のように分けた。

| # | 重さ | 所見 | 扱い |
|---|---|---|---|
| F1 | high | 探りのコマンドが、話し続けるサーバーで止まり、報告を出さない | 直した: `probe.Run` の読み取りは終わった後も読み捨て続ける |
| F2 | high | サーバーの要求 1 件ごとにゴルーチンを作り、大量の要求で資源が際限なく増える | 直した: 書き手 1 本と 16 件の列。一杯なら捨てる（設計 §4.4 を改めた） |
| F3 | medium | 届いた応答が、相手の終了と重なると `ErrClosed` になる | 直した |
| F4 | medium | `ErrClosed` が原因を包んでいない | 直した（`%w: %w`） |
| F5 | medium | 取り消した列の中の要求が、列の場所を空けない | 直した: 列を取り除ける形にした |
| F6 | medium | httpwire のエラーの文言に、相手の値が切られずに入る | 直した: 128 バイトで切り、制御文字を置き換える |
| F7 | medium | 探りのクライアントが、配列でない `supportedVersions` を違反として記録しない | 直した |
| F8 | low | `"supportedVersions": null` が戻りにならない | 直した |
| F9 | low | 整数に丸まる端数を受け入れる | 直した: 書かれた文字のまま正確に読む。長すぎる書き方は読まない（設計 §5.2 を改めた） |
| F10 | low | 期限と同時に終わった書き込みを `ErrNotSent` と報告しうる | 直した |
| テスト | — | 列から外すこと、ロック待ち、`Open` の途中の `ping`、配列でない版、話し続けるサーバー、httpwire の文言の上限 | テストを足した |

設計の穴として記録したもの（直さない）: 同じ id の要求が同時に 2 つある場合（クライアントは id を重ねてはならない。仕様 Messages）。stdout を読まないクライアントへのサーバーの書き込み（アーキテクチャ §3 の範囲外）。`mcpprobe client` の kill は `Run` の後になる。小さなもので直したもの: 探りの種類の `String` が範囲外で panic しない。期限切れの書き込みのエラーが `context.DeadlineExceeded` も包む。`id` の無い通知への 2xx の別の種類は Drop（設計 §5.5 を改めた）。

修正の差分の検証を 1 回行う（ADR-029 §4）。

**2026-11-27、修正の差分の検証（1 回。これで終える）。** 10 件の修正はどれも所見を直していた（レビュアーが修正前のコードに新しいテストを当て、落ちることを確かめた）。high・medium は無し。low 3 件と気付き 2 件を直した: F10 のテストが無かった（足した）。F6 のテストが不正な JSON で `clip` に届いていなかった（直した）。列から外した要求が裏の配列に残り、引数を抱え続けうる（参照を消すようにした）。`ParamValue` が `4/2` や `0x10` のような JSON でない数を読めた（JSON として正しいことを先に確かめる）。16 MiB を超える行で、探りのクライアントが段の期限まで待つ（すぐ失敗を伝えてから読み捨てる）。3 回目の検証はしない（ADR-029 §4）。
