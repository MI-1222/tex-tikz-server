# tex-tikz-server

TikZ / LaTeX コードを高速に SVG 形式へレンダリングする API サーバーです。  
GCP Cloud Run や Docker コンテナ上での動作が想定されており、Obsidian プラグインや外部クライアントからマルチプラットフォーム(PC / モバイル)で利用できます。

---

## 主な特徴

- **高速 SVG レンダリング**: `uplatex` + `dvisvgm` により TikZ コードをベクター形式(SVG)へダイレクトに変換。
- **完全な日本語対応**: コンテナの TeX Live に含まれる原ノ味フォント(HaranoAji)で、日本語テキストを含む図形も美しく出力。
- **SHA-256 LRU インメモリキャッシュ**: 同一コードの再レンダリングは、TeX を実行せずにキャッシュから返却。
- **スキーマ駆動開発 (OpenAPI 3.1)**: 単一の OpenAPI 定義から Go サーバーコードおよび TypeScript 型定義を自動生成。
- **実行の制限**: シェルエスケープの禁止(`-no-shell-escape`)、ジョブごとの一時ディレクトリ、タイムアウト、同時実行数の制限。主な注意点は[安全に関する注意](#安全に関する注意)を参照。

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
    Cache -->|Cache Hit| Client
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

`docker compose up` は、作成済みのイメージがあればそれを使い、ソースを更新してもビルドし直しません。ソースを更新した後は、`--build` を付けて作り直してください。

```bash
# 更新したソースでイメージを作り直して起動
API_KEY=your_secret_key docker compose up -d --build
```

### Docker コマンドで起動

```bash
# イメージのビルド
docker build -t tex-tikz-server .

# コンテナの実行 (API_KEY を設定)
docker run -d -p 8080:8080 -e API_KEY=your_secret_key tex-tikz-server
```

### 動作確認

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

---

## 安全に関する注意

`code` と `preamble` は TeX のソースとして実行します。他人が書いた TikZ を描画する場合も、次の注意が当てはまります。詳しくは[制限事項と注意](docs/limitations.md)を参照してください。

- コンテナ内のファイルや、ファイルとしてマウントした秘密の値は、TeX の入力から読み取れます。API キーは、信頼できる利用者にだけ渡してください
- 応答の SVG は無害化していません。信頼できない入力から作った SVG は、`<img>` で表示するか、無害化してから DOM に挿入してください
- TeX の入力から、全リクエストが共有するフォントマップを書き換えられます。ほかのリクエストの日本語の描画が崩れることがあります

---

## ドキュメント

| 文書 | 内容 |
| :--- | :--- |
| [API 仕様](docs/api.md) | エンドポイント、リクエスト、応答、エラー |
| [設定とデプロイ](docs/deployment.md) | 環境変数、GCP Cloud Run へのデプロイ |
| [制限事項と注意](docs/limitations.md) | 入力の扱い、使えない書き方、出力する SVG、負荷とメモリ、停止 |
| [開発・運用コマンド](docs/development.md) | `make` のコマンド、テストの条件、コード生成、対応 OS |

---

## ライセンス

[MIT License](LICENSE) です。

コンテナのイメージに導入する Debian のパッケージ(TeX Live、原ノ味フォント、`dvisvgm` など)は、このリポジトリに含まれず、それぞれのライセンスに従います。
