// Package handler は OpenAPI 定義に基づく HTTP リクエストハンドラーを提供するパッケージ。
package handler

import (
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"tex-tikz-server/api"
)

// swaggerUIHTML は Swagger UI を CDN 経由で読み込む HTML テンプレート。
//
// 読み込むスクリプトは API と同じオリジンで動くため、版を固定し、SRI (integrity) で内容を検証する。
// 版を上げる場合は、すべての URL の版と integrity の値をともに更新する。
// 値は、配布物の各ファイルを次のコマンドに渡して求め、先頭に "sha384-" を付けたもの。
//
//	openssl dgst -sha384 -binary <ファイル> | openssl base64 -A
//
// アイコンは、ブラウザーが SRI を検査しないため、版の固定だけを行う。
const swaggerUIHTML = `<!DOCTYPE html>
<html lang="ja">
<head>
  <meta charset="UTF-8">
  <title>TikZ Rendering Service - API ドキュメント</title>
  <link rel="stylesheet" type="text/css" href="https://unpkg.com/swagger-ui-dist@5.36.0/swagger-ui.css" integrity="sha384-z/AtSaOHGn5MJ5auAHXUypohywlIWLBZo1jeGmhdpVIbCnFhxAH92cwdV41oyINc" crossorigin="anonymous">
  <link rel="icon" type="image/png" href="https://unpkg.com/swagger-ui-dist@5.36.0/favicon-32x32.png" sizes="32x32" />
  <style>
    html {
      box-sizing: border-box;
      overflow: -moz-scrollbars-vertical;
      overflow-y: scroll;
    }
    *, *:before, *:after {
      box-sizing: inherit;
    }
    body {
      margin: 0;
      background: #fafafa;
    }
    .topbar {
      display: none;
    }
  </style>
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5.36.0/swagger-ui-bundle.js" integrity="sha384-fUpRgC19yPykTqzdrUbdAg8NTiu16NEKf9U12J+IJWCg8/1mEI8f2+PEIz60Wyd+" crossorigin="anonymous" charset="UTF-8"></script>
  <script src="https://unpkg.com/swagger-ui-dist@5.36.0/swagger-ui-standalone-preset.js" integrity="sha384-My2aDM4r2Mbm3ybHcubKm9O9U8FEjvF/O5nGvE9YK5dzqOTbWEKa79RPJ1krdMaF" crossorigin="anonymous" charset="UTF-8"></script>
  <script>
    window.onload = function() {
      const ui = SwaggerUIBundle({
        url: "/openapi.yaml",
        dom_id: '#swagger-ui',
        deepLinking: true,
        presets: [
          SwaggerUIBundle.presets.apis,
          SwaggerUIStandalonePreset
        ],
        plugins: [
          SwaggerUIBundle.plugins.DownloadUrl
        ],
        layout: "BaseLayout"
      });
      window.ui = ui;
    };
  </script>
</body>
</html>`

// RegisterDocsHandlers は Swagger UI および OpenAPI 定義ファイルの配信エンドポイントを登録する。
func RegisterDocsHandlers(r chi.Router) {
	// OpenAPI 仕様ファイルの配信
	r.Get("/openapi.yaml", ServeOpenAPISpec)

	// Swagger UI ドキュメント画面の配信
	r.Get("/docs", ServeSwaggerUI)
	r.Get("/docs/", ServeSwaggerUI)
	r.Get("/docs/*", ServeSwaggerUI)
}

// ServeOpenAPISpec は埋め込まれた openapi.yaml を Content-Type: application/yaml で返却する。
func ServeOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(api.OpenAPISpec)
}

// ServeSwaggerUI は Swagger UI HTML を返却する。
func ServeSwaggerUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, swaggerUIHTML)
}
