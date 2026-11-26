# mcp

nlink-jp の MCP サーバー・クライアント・中継のためのプロトコル層です。標準ライブラリだけで書いた、1 つの
Go モジュールです。これを使う実装は、すべて **両時代対応（dual-era）** になります。サーバーは、握手の
`initialize` で開くクライアント（旧方式。MCP 2025-11-25 まで）にも、要求ごとの `_meta` に版を載せる
クライアント（新方式。MCP 2026-07-28）にも答えます。クライアントは、仕様の定めどおりに探り、必要なら
旧方式へ戻ります。

根拠は組織 ADR-030 です。承認済みの要件と設計は [`docs/ja/`](docs/ja/) にあります
（[RFP](docs/ja/mcp-rfp.ja.md)、[アーキテクチャ](docs/ja/architecture.ja.md)、
[詳細設計](docs/ja/design.ja.md)、[開発計画](docs/ja/development-plan.ja.md)）。

> **状態: 開発中（Phase 2 完了、次は Phase 3。未リリース）。** 以下の API は設計のものです。v0.1.0 までに変わることがあります。

## パッケージ

| パッケージ | 持つもの |
|---|---|
| `github.com/nlink-jp/mcp` | 版、`_meta` のキー、エラーコード、JSON-RPC のエラー型 |
| `github.com/nlink-jp/mcp/wire` | 1 行 1 メッセージの枠付け（行の長さの上限つき） |
| `github.com/nlink-jp/mcp/server` | 両時代対応の stdio のツールサーバーと、中継が使う下位層 |
| `github.com/nlink-jp/mcp/client` | 両時代対応の stdio のクライアント（探り・戻り・期限・呼び出し） |
| `github.com/nlink-jp/mcp/httpwire` | （Phase 3）Streamable HTTP のヘッダ、`x-mcp-header`、応答の判定 |
| `github.com/nlink-jp/mcp/probe` | （Phase 3）検証用の探りのサーバーとクライアント |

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
