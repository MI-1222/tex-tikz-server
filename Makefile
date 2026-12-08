.PHONY: all gen gen-ts build test test-integration test-e2e test-e2e-docker bench clean run vet docker-build docker-buildx docker-size docker-run docker-stop test-container help

# デフォルトターゲット。
all: gen gen-ts build

# OpenAPI スキーマからの Go コード自動生成。
gen:
	go generate ./...

# OpenAPI スキーマからの TypeScript 型定義自動生成 (Obsidian プラグイン / クライアント向け)。
# default を持つ項目が必須の型にならないよう、--default-non-nullable=false を付ける。
gen-ts:
	npx -y openapi-typescript api/openapi.yaml -o api/gen/types.ts --default-non-nullable=false
	@echo "TypeScript 型定義を生成しました: api/gen/types.ts"

# Go サーバーバイナリのビルド。
build:
	@mkdir -p bin
	go build -v -o bin/server ./cmd/server

# 単体テスト実行。
test:
	go test -v -race -cover ./cmd/... ./internal/...

# test/ 配下のテスト実行 (描画の確認には TeX か SERVER_URL が必要)。
# TeX の有無や接続先の中身の変化はテストキャッシュの判定に含まれないため、-count=1 を付ける。
test-integration:
	go test -v -race -count=1 ./test/...

# E2E シナリオテスト実行。
test-e2e:
	go test -v -race -count=1 ./test/e2e/...

# Docker コンテナに対する E2E シナリオテスト実行。
test-e2e-docker: docker-run
	@echo "コンテナに対する E2E テストを実行します..."
	@sleep 2
	SERVER_URL=http://localhost:$(PORT) API_KEY=$(API_KEY) go test -v -count=1 ./test/e2e/...
	@$(MAKE) docker-stop

# ベンチマーク実行。
bench:
	go test -run '^$$' -bench=. -benchmem ./test/benchmark/...

# 静的解析・整合性チェック。
vet:
	go vet ./...

# ローカルサーバー起動。
run:
	go run ./cmd/server

# Docker 関連設定
IMAGE_NAME ?= tex-tikz-server
IMAGE_TAG ?= latest
PORT ?= 8080
API_KEY ?= test_dev_key_12345
CONTAINER_NAME ?= tex-tikz-server-local

# Docker イメージのビルド。
docker-build:
	docker build -t $(IMAGE_NAME):$(IMAGE_TAG) .
	@echo "ビルド完了: $(IMAGE_NAME):$(IMAGE_TAG)"
	@docker images $(IMAGE_NAME):$(IMAGE_TAG) --format "Image Size: {{.Size}}"

# マルチプラットフォーム Docker イメージのビルド (linux/amd64, linux/arm64)。
docker-buildx:
	docker buildx build --platform linux/amd64,linux/arm64 -t $(IMAGE_NAME):$(IMAGE_TAG) .

# Docker イメージサイズの確認。
docker-size:
	docker images $(IMAGE_NAME):$(IMAGE_TAG)

# Docker コンテナのローカル起動。
docker-run: docker-stop
	docker run -d --name $(CONTAINER_NAME) -p $(PORT):8080 -e API_KEY=$(API_KEY) $(IMAGE_NAME):$(IMAGE_TAG)
	@echo "コンテナを起動しました (http://localhost:$(PORT))"

# Docker コンテナの停止・削除。
docker-stop:
	@docker stop $(CONTAINER_NAME) >/dev/null 2>&1 || true
	@docker rm $(CONTAINER_NAME) >/dev/null 2>&1 || true

# test-container で字形の有無を確かめる文字のコードポイント (重複なし)。
# 前半は明朝の「コンテナテスト」、後半はゴシックの「ゴシック」。
# 片方の書体の欠けを見逃さないように、2 つの書体では同じ文字を使わない。
CONTAINER_GLYPHS = 12467 12531 12486 12490 12473 12488 12468 12471 12483 12463

# コンテナ起動からテスト・停止までの自動検証。
# フォントを読めなくても描画は成功するため、応答の SVG に各文字の字形の定義があることも確かめる。
# 字形の定義の ID は「g<書体の番号>-<文字のコードポイント>」の形を前提とする。
test-container: docker-run
	@echo "コンテナの起動待機中..."
	@sleep 2
	@echo "1. ヘルスチェックテスト:"
	@curl -sf http://localhost:$(PORT)/health | grep '"status":"ok"' && echo " [PASS] /health 応答確認"
	@echo "2. TikZ レンダリングテスト (日本語含む):"
	@response=$$(curl -sf -X POST http://localhost:$(PORT)/api/v1/render/tikz \
		-H "Content-Type: application/json" \
		-H "X-API-Key: $(API_KEY)" \
		-d '{"code":"\\begin{tikzpicture}\n\\draw (0,0) circle (1cm);\n\\node at (0,0) {コンテナテスト};\n\\node at (0,2) {\\textsf{ゴシック}};\n\\end{tikzpicture}"}') && \
		printf '%s\n' "$$response" | grep '"status":"success"' && echo " [PASS] TikZ レンダリング成功" && \
		for codepoint in $(CONTAINER_GLYPHS); do \
			printf '%s\n' "$$response" | grep -q "id='g[0-9]*-$$codepoint'" || \
				{ echo " [FAIL] 日本語の字形の描画に失敗。コードポイント=$$codepoint"; exit 1; }; \
		done && echo " [PASS] 日本語の字形の描画に成功。"
	@$(MAKE) docker-stop
	@echo "=== コンテナテスト完了: 全テスト正常終了 ==="

# 一時ファイルやビルド成果物のクリーンアップ。
clean:
	rm -rf bin/ tmp/

# コマンド一覧のヘルプ表示。
help:
	@echo "利用可能な make コマンド:"
	@echo "\tmake gen              - OpenAPI スキーマから Go コードを自動生成"
	@echo "\tmake gen-ts           - OpenAPI スキーマから TypeScript 型定義を自動生成"
	@echo "\tmake build            - サーバーバイナリ (bin/server) をビルド"
	@echo "\tmake test             - 単体テストを実行"
	@echo "\tmake test-integration - test/ 配下のテストを実行"
	@echo "\tmake test-e2e         - E2E シナリオテストを実行"
	@echo "\tmake test-e2e-docker  - Docker コンテナに対して E2E テストを実行"
	@echo "\tmake bench            - ベンチマークを実行"
	@echo "\tmake vet              - go vet による静的解析を実行"
	@echo "\tmake run              - ローカルでサーバーを起動"
	@echo "\tmake docker-build     - Docker イメージをビルドしてサイズを表示"
	@echo "\tmake docker-buildx    - マルチプラットフォーム (amd64/arm64) で Docker ビルド"
	@echo "\tmake docker-run       - Docker コンテナをバックグラウンドで起動"
	@echo "\tmake docker-stop      - 起動中の Docker コンテナを停止・削除"
	@echo "\tmake test-container   - コンテナ起動・ヘルスチェック・TikZ レンダリングの自動検証"
	@echo "\tmake clean            - ビルド成果物および一時ファイルを削除"
