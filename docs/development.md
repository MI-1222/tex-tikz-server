# 開発・運用コマンド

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
