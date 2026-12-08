# API 仕様

サーバー起動後、ブラウザで `http://localhost:8080/docs` にアクセスすると、対話型 API ドキュメント(Swagger UI)を確認・検証できます。画面の表示に使うファイルは `unpkg.com` から読み込むため、ブラウザがインターネットに接続できる必要があります。OpenAPI 定義は `/openapi.yaml` で取得できます。

## 1. ヘルスチェック

```bash
curl http://localhost:8080/health
```

**レスポンス例:**
```json
{
  "status": "ok",
  "version": "1.1.0"
}
```

`/health` はサーバーの応答だけを返し、TeX のコマンドやフォントの状態は確認しません。

## 2. TikZ レンダリング

`POST /api/v1/render/tikz` に TikZ コードを送信します(認証ヘッダー `X-API-Key` が必須です)。

```bash
curl -X POST http://localhost:8080/api/v1/render/tikz \
  -H "Content-Type: application/json" \
  -H "X-API-Key: your_secret_key" \
  -d '{
    "code": "\\begin{tikzpicture}\n\\draw[thick, fill=blue!20] (0,0) circle (1.5cm);\n\\node at (0,0) {日本語テスト};\n\\end{tikzpicture}",
    "format": "svg",
    "timeout_ms": 10000
  }'
```

`your_secret_key` は、サーバーの [`API_KEY`](deployment.md#環境変数) に設定した値に置き換えてください。

**リクエストパラメータ:**

| フィールド | 型 | 必須 | デフォルト | 説明 |
| :--- | :---: | :---: | :---: | :--- |
| `code` | string | **必須** | - | TikZ コード(`\begin{tikzpicture}...\end{tikzpicture}`) |
| `format` | string | 任意 | `svg` | 出力フォーマット。`svg` 以外は `400` |
| `preamble` | string | 任意 | - | 追加の LaTeX パッケージや TikZ ライブラリ指定 |
| `timeout_ms` | integer | 任意 | サーバーの上限 | レンダリングの期限(ミリ秒)。`1000`〜`15000` の範囲外は `400` |

- サーバーの上限は [`EXEC_TIMEOUT_SEC`](deployment.md#環境変数) の値(既定は 10 秒、最大 15 秒)です。上限を超える `timeout_ms` は、上限に切り詰めます
- 期限には、同時実行の空きを待つ時間も含まれます([負荷とメモリ](limitations.md#負荷とメモリ)を参照)
- リクエスト本文は 1 MiB(1048576 バイト)までです

**レスポンス例 (`200 OK`):**
```json
{
  "status": "success",
  "format": "svg",
  "svg": "<svg xmlns=\"http://www.w3.org/2000/svg\" ...>...</svg>",
  "cached": false,
  "hash": "a1b2c3d4...",
  "compile_time_ms": 320
}
```

## 3. エラー応答

`POST /api/v1/render/tikz` が返す下表のエラーは、`status`、`error_code`、`message` を持つ JSON です。

```json
{
  "status": "error",
  "error_code": "PAYLOAD_TOO_LARGE",
  "message": "リクエストボディが大きすぎます。1 MiB (1048576 バイト) 以内にしてください。"
}
```

| ステータス | `error_code` | 主な原因 |
| :---: | :--- | :--- |
| `400` | `INVALID_REQUEST` | JSON の形式の誤り、空の `code`、範囲外の `format` や `timeout_ms` |
| `401` | `UNAUTHORIZED` | `X-API-Key` が無いか、一致しない |
| `413` | `PAYLOAD_TOO_LARGE` | リクエスト本文が 1 MiB を超えた |
| `422` | `COMPILATION_FAILED` | `uplatex` の失敗(主に TeX のコンパイルエラー)。`dvisvgm` まで成功しても、TeX のログにエラーがある場合も含む。ログの抜粋を `log` に含む |
| `500` | `INTERNAL_ERROR` | TeX のコマンドを起動できない、`dvisvgm` が失敗したなど。`dvisvgm` の失敗は、原因によらず `500`。原因はサーバーのログに出力 |
| `504` | `TIMEOUT` | 期限内にレンダリングが終わらなかった |
