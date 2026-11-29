# mcp

nlink-jp の MCP サーバー・クライアント・中継のためのプロトコル層です。標準ライブラリだけで書いた、1 つの
Go モジュールです。これを使う実装は、すべて **両時代対応（dual-era）** になります。サーバーは、握手の
`initialize` で開くクライアント（旧方式。MCP 2025-11-25 まで）にも、要求ごとの `_meta` に版を載せる
クライアント（新方式。MCP 2026-07-28）にも答えます。クライアントは、仕様の定めどおりに探り、必要なら
旧方式へ戻ります。

根拠は組織 ADR-030 です。承認済みの要件と設計は [`docs/ja/`](docs/ja/) にあります
（[RFP](docs/ja/mcp-rfp.ja.md)、[アーキテクチャ](docs/ja/architecture.ja.md)、
[詳細設計](docs/ja/design.ja.md)、[開発計画](docs/ja/development-plan.ja.md)）。

> **状態: v0.1.0。** v0.x の間は、利用側で落ち着くまで API が変わることがあります。

## パッケージ

| パッケージ | 持つもの |
|---|---|
| `github.com/nlink-jp/mcp` | 版、`_meta` のキー、エラーコード、JSON-RPC のエラー型 |
| `github.com/nlink-jp/mcp/wire` | 1 行 1 メッセージの枠付け（行の長さの上限つき） |
| `github.com/nlink-jp/mcp/server` | 両時代対応の stdio のツールサーバーと、中継が使う下位層。nlink-jp のサーバーは、このサーバーを組み立てる [nlink-jp/mcptool](https://github.com/nlink-jp/mcptool) に載せる。ほかで組み立てたものは `check-org.sh` が断る（組織 ADR-031） |
| `github.com/nlink-jp/mcp/client` | 両時代対応の stdio のクライアント（探り・戻り・期限・呼び出し） |
| `github.com/nlink-jp/mcp/httpwire` | Streamable HTTP のヘッダ、`x-mcp-header`、上流側の Tracker、応答の判定 |
| `github.com/nlink-jp/mcp/probe` | 検証用の探りのサーバーとクライアント（仕様の文から書いたもの） |
| `github.com/nlink-jp/mcp/cmd/mcpprobe` | 探り役をコマンドとして。実機の測定に使う |

## サーバーやクライアントを探る

```bash
# このサーバーは両時代対応か。種類ごとの探りのクライアントを当てる。
go run github.com/nlink-jp/mcp/cmd/mcpprobe@latest client -era dual   -expect modern -- my-mcp-server --flag
go run github.com/nlink-jp/mcp/cmd/mcpprobe@latest client -era legacy -expect legacy -- my-mcp-server --flag

# このクライアントはどの時代を話すか。MCP の設定に探りのサーバーを登録する:
#   command: go   args: run github.com/nlink-jp/mcp/cmd/mcpprobe@latest server -era legacy -log /path/to/record.jsonl
```

`client` は JSON の報告（結果、手順、MUST に反したもの、SHOULD に反したもの）を出し、結果が
`-expect` と違うか MUST に反したものがあれば終了コード 1 で終わります。`server` は受けた行と書いた行を
すべて、`-log` のファイル（無ければ stderr）に記録します。

## 版

- 旧方式: 2025-11-25・2025-06-18・2024-11-05。一覧にある版を求められればその版を、それ以外は 2025-11-25 を
  返します。2025-03-26 は名乗りません（JSON-RPC バッチの受信が必須のため）。
- 新方式: 2026-07-28。

## 対応しないもの

Roots、Sampling、Logging、`subscriptions/listen`、Tasks 拡張、複数往復の要求、resources と prompts、
JSON-RPC のバッチ、HTTP の送受信そのもの（POST・SSE・セッション・OAuth は各中継に残ります）。

## ビルドとテスト

```bash
make test   # -race で単体テスト、続けて各 fuzz を短く走らせる
make vet
make build
```

標準ライブラリだけ。`go 1.23`。

## ライセンス

MIT
