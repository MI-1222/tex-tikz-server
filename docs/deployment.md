# 設定とデプロイ

## 環境変数

設定は環境変数で行います(`.env.example` を参照)。

| 変数名 | 必須 | デフォルト値 | 説明 |
| :--- | :---: | :--- | :--- |
| `PORT` | 任意 | `8080` | サーバー待受ポート。Docker Compose では、ホスト側で公開するポート(コンテナ内は `8080`) |
| `API_KEY` | **必須** | - | クライアント認証用 API キー |
| `CACHE_SIZE` | 任意 | `2000` | インメモリ LRU キャッシュの最大保持件数([負荷とメモリ](limitations.md#負荷とメモリ)を参照) |
| `EXEC_TIMEOUT_SEC` | 任意 | `10` | レンダリングの期限の上限(秒)。[`timeout_ms`](api.md#2-tikz-レンダリング) を省略した場合の期限。15 を超える値は 15 秒 |
| `FONT_DIR` | 任意 | `fonts` | フォントマップ(`fontmap.map`)を置くディレクトリ。相対パスはプロセスの作業ディレクトリが基準。コンテナでは `/app/fonts`。`fontmap.map` と、ここに置いた `.otf`、`.ttf`、`.ttc` はコンパイルごとに一時ディレクトリへ複製するため、大きなフォントを置くと、同時にコンパイルする数に比例して一時領域の使用量が増える |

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
- `--set-secrets` は、`/` で始まらない名前を環境変数として渡します。ファイルとしてマウントすると TeX の入力から読み取れるため([入力の扱い](limitations.md#入力の扱い)を参照)、環境変数で渡してください
- `--memory`、`--cpu`、`--concurrency` の値は例です。Cloud Run での測定はしていません
