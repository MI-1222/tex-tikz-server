# tex-tikz-server

TikZ / LaTeX コードを高速に SVG 形式へレンダリングする API サーバーです。  
GCP Cloud Run や Docker コンテナ上での動作に最適化されており、Obsidian プラグインや外部クライアントからマルチプラットフォーム(PC / モバイル)で利用できます。

---

## 主な特徴

- **高速 SVG レンダリング**: `uplatex` + `dvisvgm` により TikZ コードをベクター形式(SVG)へダイレクトに変換。
- **完全な日本語対応**: コンテナの TeX Live に含まれる原ノ味フォント(HaranoAji)で、日本語テキストを含む図形も美しく出力。
- **SHA-256 LRU インメモリキャッシュ**: 同一コードの再レンダリングをミリ秒単位(< 10ms)で即時返却。
- **スキーマ駆動開発 (OpenAPI 3.1)**: 単一の OpenAPI 定義から Go サーバーコードおよび TypeScript 型定義を自動生成。
- **実行の制限**: シェルエスケープの禁止(`-no-shell-escape`)、ジョブごとの一時ディレクトリ、タイムアウト、同時実行数の制限。主な注意点は[制限事項と注意](#制限事項と注意)を参照。

---

## アーキテクチャ

```mermaid
flowchart TD
    Client["Client (Obsidian PC / Mobile / API)"]
    
    subgraph Server ["tex-tikz-server (Cloud Run / Docker)"]
        Auth["Auth Middleware (X-API-Key)"]
        Cache{"LRU Cache<br>(SHA-256 Key)"}
        Worker["TeX Worker Engine"]
        
        subgraph TeXEnv ["TeX Live Environment"]
            uplatex["uplatex (LaTeX Compiler)"]
            dvisvgm["dvisvgm (SVG Converter)"]
            Fonts[("HaranoAji Fonts")]
        end
    end

    Client -->|POST /api/v1/render/tikz| Auth
    Auth --> Cache
    Cache -->|Cache Hit: < 10ms| Client
    Cache -->|Cache Miss| Worker
    Worker --> uplatex
    uplatex -->|DVI| dvisvgm
    Fonts -.->|fontmap| dvisvgm
    dvisvgm -->|SVG Output| Cache
    Worker -->|SVG Response| Client
```

---

## クイックスタート

### Docker Compose で起動

`API_KEY` の設定が必須です。未設定か空の場合、`logs` や `down` を含む `docker compose` のコマンドは失敗します。

```bash
# サーバーの起動 (ポート 8080)
API_KEY=your_secret_key docker compose up -d
```

コマンドごとの指定を省くには、`.env.example` を `.env` にコピーして `API_KEY` を書き換えます。

### Docker コマンドで起動

```bash
# イメージのビルド
docker build -t tex-tikz-server .

# コンテナの実行 (API_KEY を設定)
docker run -d -p 8080:8080 -e API_KEY=your_secret_key tex-tikz-server
```

---

## API 仕様

サーバー起動後、ブラウザで `http://localhost:8080/docs` にアクセスすると、対話型 API ドキュメント(Swagger UI)を確認・検証できます。画面の表示に使うファイルは `unpkg.com` から読み込むため、ブラウザがインターネットに接続できる必要があります。OpenAPI 定義は `/openapi.yaml` で取得できます。

### 1. ヘルスチェック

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

### 2. TikZ レンダリング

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

`your_secret_key` は、サーバーの `API_KEY` に設定した値に置き換えてください。

**リクエストパラメータ:**

| フィールド | 型 | 必須 | デフォルト | 説明 |
| :--- | :---: | :---: | :---: | :--- |
| `code` | string | **必須** | - | TikZ コード(`\begin{tikzpicture}...\end{tikzpicture}`) |
| `format` | string | 任意 | `svg` | 出力フォーマット。`svg` 以外は `400` |
| `preamble` | string | 任意 | - | 追加の LaTeX パッケージや TikZ ライブラリ指定 |
| `timeout_ms` | integer | 任意 | サーバーの上限 | レンダリングの期限(ミリ秒)。`1000`〜`15000` の範囲外は `400` |

- サーバーの上限は `EXEC_TIMEOUT_SEC` の値(既定は 10 秒、最大 15 秒)です。上限を超える `timeout_ms` は、上限に切り詰めます
- 期限には、同時実行の空きを待つ時間も含まれます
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

### 3. エラー応答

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
| `422` | `COMPILATION_FAILED` | `uplatex` の失敗(主に TeX のコンパイルエラー)。ログの抜粋を `log` に含む |
| `500` | `INTERNAL_ERROR` | TeX のコマンドを起動できないなど、サーバー側の失敗。原因はサーバーのログに出力 |
| `504` | `TIMEOUT` | 期限内にレンダリングが終わらなかった |

---

## 環境変数

設定は環境変数で行います(`.env.example` を参照)。

| 変数名 | 必須 | デフォルト値 | 説明 |
| :--- | :---: | :--- | :--- |
| `PORT` | 任意 | `8080` | サーバー待受ポート |
| `API_KEY` | **必須** | - | クライアント認証用 API キー |
| `CACHE_SIZE` | 任意 | `2000` | インメモリ LRU キャッシュの最大保持件数 |
| `EXEC_TIMEOUT_SEC` | 任意 | `10` | レンダリングの期限の上限(秒)。`timeout_ms` を省略した場合の期限。15 を超える値は 15 秒 |
| `FONT_DIR` | 任意 | `fonts` | フォントマップ(`fontmap.map`)を置くディレクトリ。相対パスはプロセスの作業ディレクトリが基準。コンテナでは `/app/fonts` |

---

## 制限事項と注意

### 入力の扱い

`code` と `preamble` は TeX のソースとして実行します。API キーは、信頼できる利用者にだけ渡してください。他人が書いた TikZ を描画する場合も、以下の注意が当てはまります。

- ジョブの外のファイルの読み込みは防いでいません。コンテナ内のファイルや、ファイルとしてマウントした秘密の値は、TeX の入力から読み取れます
- 絶対パスや親ディレクトリを直接書いた読み込みは拒否します(`openin_any=p`)。書き方を変えると回避できるため、ファイルの保護にはなりません
- TeX のプロセスには `API_KEY` を渡しません。Linux では、サーバーのプロセスの環境変数も読めないようにしています。この保護はサーバーがコンテナの PID 1 で動くことが前提のため、`docker run --init` などは使わないでください(Cloud Run では未確認です)
- TeX と `dvisvgm` がサーバーから引き継ぐ環境変数は、`PATH`、`HOME`、`TMPDIR` と、名前が `TEXMF` で始まるもの(`TEXMFOUTPUT` と `TEXMF_OUTPUT_DIRECTORY` を除く)だけです。`TEXINPUTS` などは反映されません
- PostScript の special は無効です。PostScript に頼る描画は、SVG に反映されません
- TeX の入力から、全リクエストが共有するフォントマップを書き換えられます。書き換えられると、ほかのリクエストの日本語が別のフォントで描かれたり、`200` のまま字形が欠けたりします。崩れた SVG はキャッシュにも保存され、影響はコンテナを作り直すまで残ることがあります

### 出力する SVG

応答の SVG は無害化していません。`dvisvgm:raw` などの special で、`<script>` を含む任意の要素や、ファイルを指す参照を入れられます。信頼できない入力から作った SVG は、`<img>` で表示するか、無害化してから DOM に挿入してください。

### 負荷とメモリ

- 同時にコンパイルする数は、サーバーが認識する CPU 数の 2 倍(最小 2)で、変更できません。空きが無い状態が期限まで続くと、すぐ終わる入力でも `504` になります
- キャッシュの上限は件数だけで、合計の大きさは制限しません。大きな SVG を多く描くとメモリの使用量が増えるため、`CACHE_SIZE` とメモリの割り当てを合わせて調整してください

### 停止

停止シグナル(`SIGTERM` など)を受けると、新しい接続の受付を止め、処理中のリクエストを最大 7 秒待ちます。終わらないリクエストは取り消すため、`500` になることがあります。

---

## 開発・運用コマンド

`Makefile` に各種タスクが定義されています。

```bash
# OpenAPI スキーマから Go サーバーコードを自動生成
make gen

# OpenAPI スキーマから TypeScript クライアント型定義を生成
make gen-ts

# 単体テストの実行 (TeX は不要)
make test

# test/ 配下のテストの実行 (E2E、負荷テストなど)
make test-integration

# E2E テストだけの実行
make test-e2e

# ベンチマークの実行
make bench

# Docker イメージのビルド (以下の 2 つの前に実行)
make docker-build

# コンテナに対する E2E テストの実行
make test-e2e-docker

# コンテナ起動からレンダリングまでの自動検証
make test-container
```

`make test-integration` と `make test-e2e` の描画を伴うテストは、ホストの TeX か、接続先のサーバー(環境変数 `SERVER_URL` と `API_KEY`)を使います。どちらも無い場合はスキップします。`API_KEY` の保護のテストは `SERVER_URL` を指定した場合だけ、負荷テストはホストの TeX がある場合だけ実行します。このほか、実行環境の条件でスキップするテストがあります。

`make test` と、`SERVER_URL` を指定しないテストは、環境変数 `API_KEY` を設定せずに実行してください。設定すると失敗するテストがあり、値が出力に表示されることがあります。

---

## GCP Cloud Run へのデプロイ

API キーは Secret Manager に保存し、環境変数として渡します。

```bash
# API キーを生成して Secret Manager に保存 (初回のみ)
openssl rand -hex 32 | tr -d '\n' | gcloud secrets create tex-tikz-api-key --data-file=-

# Cloud Run のサービスアカウントに読み取りを許可 (初回のみ)
gcloud secrets add-iam-policy-binding tex-tikz-api-key \
  --member="serviceAccount:SERVICE_ACCOUNT_EMAIL" \
  --role="roles/secretmanager.secretAccessor"

# デプロイ
gcloud run deploy tex-tikz-server \
  --source . \
  --platform managed \
  --region asia-northeast1 \
  --allow-unauthenticated \
  --set-secrets API_KEY=tex-tikz-api-key:latest \
  --memory 1Gi \
  --cpu 1 \
  --concurrency 10
```

- `SERVICE_ACCOUNT_EMAIL` は、サービスを実行するサービスアカウントです。指定せずにデプロイする場合は、Compute Engine のデフォルトのサービスアカウントです。独自のアカウントを使う場合は、デプロイのコマンドにも `--service-account` で指定します
- クライアントに設定するキーは、`gcloud secrets versions access latest --secret=tex-tikz-api-key` で確認できます
- `--set-secrets` は、`/` で始まらない名前を環境変数として渡します。ファイルとしてマウントすると TeX の入力から読み取れるため、環境変数で渡してください
- `--memory`、`--cpu`、`--concurrency` の値は例です。Cloud Run での測定はしていません
