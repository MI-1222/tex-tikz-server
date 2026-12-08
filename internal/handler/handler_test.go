// Package handler_test は internal/handler パッケージの単体テストを提供する。
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tex-tikz-server/api/gen"
	"tex-tikz-server/internal/cache"
	"tex-tikz-server/internal/handler"
	"tex-tikz-server/internal/tex"
)

// mockTeXEngine は TeXRenderer インターフェースのモック構造体。
type mockTeXEngine struct {
	renderFunc func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error)
}

func (m *mockTeXEngine) Render(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
	if m.renderFunc != nil {
		return m.renderFunc(ctx, opts)
	}
	return &tex.RenderOutput{
		SVG:           "<svg>mock-svg</svg>",
		CompileTimeMs: 150,
	}, nil
}

// setupTestServer はテスト用の chi.Mux ルーターを構築する。
func setupTestServer(engine handler.TeXRenderer, c handler.ResultCacher) *chi.Mux {
	h := handler.NewHandler(engine, c, 5*time.Second)
	strictHandler := handler.NewServerInterface(h)

	r := chi.NewRouter()
	handler.RegisterDocsHandlers(r)
	gen.HandlerFromMux(strictHandler, r)

	return r
}

// TestCheckHealth は CheckHealth エンドポイントのレスポンスを検証する。
func TestCheckHealth(t *testing.T) {
	c := cache.New(10)
	engine := &mockTeXEngine{}
	r := setupTestServer(engine, c)

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d", http.StatusOK, rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `"status":"ok"`) || !strings.Contains(body, `"version":"1.0.0"`) {
		t.Errorf("レスポンスボディが不正です: %s", body)
	}
}

// TestRenderTikz_Success_CacheMiss は初回レンダリング (キャッシュミス) の正常系を検証する。
func TestRenderTikz_Success_CacheMiss(t *testing.T) {
	c := cache.New(10)
	called := false
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			called = true
			if opts.Code != "\\draw (0,0) circle (1cm);" {
				t.Errorf("渡された Code が不正です: %s", opts.Code)
			}
			return &tex.RenderOutput{
				SVG:           "<svg>circle</svg>",
				CompileTimeMs: 250,
			}, nil
		},
	}
	r := setupTestServer(engine, c)

	reqBody := `{"code":"\\draw (0,0) circle (1cm);","format":"svg"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", http.StatusOK, rec.Code, rec.Body.String())
	}
	if !called {
		t.Errorf("TeX エンジンの Render が呼び出されませんでした")
	}

	var resp gen.RenderTikzResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("JSON パースに失敗しました: %v", err)
	}

	if resp.Status != "success" || resp.Cached || resp.Svg != "<svg>circle</svg>" || resp.CompileTimeMs != 250 {
		t.Errorf("レスポンス内容が不正です: %+v", resp)
	}
}

// TestRenderTikz_Success_CacheHit はキャッシュヒット時の高速応答を検証する。
func TestRenderTikz_Success_CacheHit(t *testing.T) {
	c := cache.New(10)
	callCount := 0
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			callCount++
			return &tex.RenderOutput{
				SVG:           "<svg>cached-circle</svg>",
				CompileTimeMs: 300,
			}, nil
		},
	}
	r := setupTestServer(engine, c)

	reqBody := `{"code":"\\draw (0,0) circle (2cm);"}`

	// 1回目のリクエスト (キャッシュミス)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("1回目のリクエストが失敗しました: %s", rec1.Body.String())
	}
	if callCount != 1 {
		t.Fatalf("1回目の呼び出し回数が不正です: %d", callCount)
	}

	// 2回目のリクエスト (キャッシュヒット)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("2回目のステータスコードが不正です: %d", rec2.Code)
	}
	if callCount != 1 {
		t.Errorf("キャッシュヒットにもかかわらず TeX エンジンが再実行されました: callCount=%d", callCount)
	}

	var resp2 gen.RenderTikzResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("JSON パースに失敗しました: %v", err)
	}

	if resp2.Status != "success" || !resp2.Cached || resp2.Svg != "<svg>cached-circle</svg>" {
		t.Errorf("キャッシュヒットレスポンスが不正です: %+v", resp2)
	}
}

// TestRenderTikz_ValidationErrors は無効なリクエストボディや空コードでの 400 応答を検証する。
func TestRenderTikz_ValidationErrors(t *testing.T) {
	c := cache.New(10)
	engine := &mockTeXEngine{}
	r := setupTestServer(engine, c)

	testCases := []struct {
		name string
		body string
	}{
		{name: "空ボディ", body: `{}`},
		{name: "空文字コード", body: `{"code":""}`},
		{name: "空白文字のみ", body: `{"code":"   \n\t  "}`},
		{name: "不正なJSON", body: `{"code":`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("ステータスコードが 400 ではありません: code=%d, body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestRenderTikz_NilBody は Body が nil の直接呼び出しが、
// エンジンを呼ばずに 400 (INVALID_REQUEST) になることを検証する。
// HTTP 経由では Body が nil にならないため、ハンドラーを直接呼び出す。
func TestRenderTikz_NilBody(t *testing.T) {
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			t.Error("Body が nil なのに TeX エンジンが呼ばれました。")
			return nil, errors.New("呼ばれない想定")
		},
	}
	h := handler.NewHandler(engine, cache.New(10), 5*time.Second)

	resp, err := h.RenderTikz(context.Background(), gen.RenderTikzRequestObject{})
	if err != nil {
		t.Fatalf("エラーが返されました: %v", err)
	}

	badRequest, ok := resp.(gen.RenderTikz400JSONResponse)
	if !ok {
		t.Fatalf("400 応答ではありません: %T", resp)
	}
	if badRequest.Status != "error" || badRequest.ErrorCode != "INVALID_REQUEST" {
		t.Errorf("400 応答の内容が不正です: %+v", badRequest)
	}
}

// TestRenderTikz_Format は format が省略か svg の場合だけレンダリングし、
// それ以外の値はエンジンを呼ばずに 400 (INVALID_REQUEST) にすることを検証する。
// null は省略と同じに扱い、同じ code がキャッシュ済みでも不正な値は 400 とする。
func TestRenderTikz_Format(t *testing.T) {
	testCases := []struct {
		name       string
		body       string
		primed     bool // 事前に同じ code を描画してキャッシュに入れるか。
		wantStatus int
	}{
		{name: "省略", body: `{"code":"x"}`, wantStatus: http.StatusOK},
		{name: "svg", body: `{"code":"x","format":"svg"}`, wantStatus: http.StatusOK},
		{name: "null", body: `{"code":"x","format":null}`, wantStatus: http.StatusOK},
		{name: "空文字", body: `{"code":"x","format":""}`, wantStatus: http.StatusBadRequest},
		{name: "png", body: `{"code":"x","format":"png"}`, wantStatus: http.StatusBadRequest},
		{name: "大文字の SVG", body: `{"code":"x","format":"SVG"}`, wantStatus: http.StatusBadRequest},
		{name: "タグの文字列", body: `{"code":"x","format":"<script>"}`, wantStatus: http.StatusBadRequest},
		{name: "キャッシュ済みの code に png", body: `{"code":"x","format":"png"}`, primed: true, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			engine := &mockTeXEngine{
				renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
					called = true
					return &tex.RenderOutput{SVG: "<svg>x</svg>"}, nil
				},
			}
			r := setupTestServer(engine, cache.New(10))

			if tc.primed {
				primeReq := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(`{"code":"x"}`))
				primeReq.Header.Set("Content-Type", "application/json")
				primeRec := httptest.NewRecorder()
				r.ServeHTTP(primeRec, primeReq)
				if primeRec.Code != http.StatusOK || !called {
					t.Fatalf("事前の描画に失敗しました: %d, body=%s", primeRec.Code, primeRec.Body.String())
				}
				called = false
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", tc.wantStatus, rec.Code, rec.Body.String())
			}
			if wantCalled := tc.wantStatus == http.StatusOK; called != wantCalled {
				t.Errorf("エンジンの呼び出しの有無が不正です: 期待値=%t, 実際=%t", wantCalled, called)
			}

			if tc.wantStatus == http.StatusOK {
				var resp gen.RenderTikzResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatalf("JSON パースに失敗しました: %v", err)
				}
				if resp.Format != "svg" {
					t.Errorf("応答の format が不正です: %q", resp.Format)
				}
				return
			}

			var resp gen.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON パースに失敗しました: %v, body=%s", err, rec.Body.String())
			}
			if resp.Status != "error" || resp.ErrorCode != "INVALID_REQUEST" || resp.Message != "format フィールドは svg のみ指定できます。" {
				t.Errorf("エラー応答の内容が不正です: %+v", resp)
			}
		})
	}
}

// TestRenderTikz_TimeoutMs は timeout_ms の範囲の検査と、エンジンに渡す期限を検証する。
func TestRenderTikz_TimeoutMs(t *testing.T) {
	const invalidMessage = "timeout_ms フィールドは 1000 以上 15000 以下で指定してください。"

	testCases := []struct {
		name        string
		execTimeout time.Duration // NewHandler に渡す期限の上限。
		body        string
		primed      bool // 事前に同じ code を描画してキャッシュに入れるか。
		wantStatus  int
		wantTimeout time.Duration // エンジンに渡る期限 (200 の場合のみ)。
	}{
		{name: "省略", execTimeout: 10 * time.Second, body: `{"code":"x"}`, wantStatus: http.StatusOK, wantTimeout: 10 * time.Second},
		{name: "null", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":null}`, wantStatus: http.StatusOK, wantTimeout: 10 * time.Second},
		{name: "下限", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":1000}`, wantStatus: http.StatusOK, wantTimeout: time.Second},
		{name: "上限", execTimeout: 15 * time.Second, body: `{"code":"x","timeout_ms":15000}`, wantStatus: http.StatusOK, wantTimeout: 15 * time.Second},
		{name: "指定がサーバーの上限を超過", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":15000}`, wantStatus: http.StatusOK, wantTimeout: 10 * time.Second},
		{name: "省略でサーバーの上限が短い", execTimeout: 5 * time.Second, body: `{"code":"x"}`, wantStatus: http.StatusOK, wantTimeout: 5 * time.Second},
		{name: "省略でサーバーの上限が長い", execTimeout: time.Hour, body: `{"code":"x"}`, wantStatus: http.StatusOK, wantTimeout: 15 * time.Second},
		{name: "指定ありでサーバーの上限が長い", execTimeout: time.Hour, body: `{"code":"x","timeout_ms":2000}`, wantStatus: http.StatusOK, wantTimeout: 2 * time.Second},
		{name: "サーバーの上限が未設定", execTimeout: 0, body: `{"code":"x"}`, wantStatus: http.StatusOK, wantTimeout: 10 * time.Second},
		{name: "負の値", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":-1}`, wantStatus: http.StatusBadRequest},
		{name: "ゼロ", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":0}`, wantStatus: http.StatusBadRequest},
		{name: "下限未満", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":999}`, wantStatus: http.StatusBadRequest},
		{name: "上限超過", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":15001}`, wantStatus: http.StatusBadRequest},
		{name: "乗算が桁あふれする値", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":9223372036855}`, wantStatus: http.StatusBadRequest},
		{name: "int64 の最大値", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":9223372036854775807}`, wantStatus: http.StatusBadRequest},
		// 2^58 + 2000。ミリ秒から time.Duration への乗算が桁あふれして 2 秒になるため、変換後の検査では弾けない。
		{name: "乗算が範囲内に回り込む値", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":288230376151713744}`, wantStatus: http.StatusBadRequest},
		{name: "キャッシュ済みの code に範囲外", execTimeout: 10 * time.Second, body: `{"code":"x","timeout_ms":60000}`, primed: true, wantStatus: http.StatusBadRequest},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			var gotTimeout time.Duration
			engine := &mockTeXEngine{
				renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
					called = true
					gotTimeout = opts.Timeout
					return &tex.RenderOutput{SVG: "<svg>x</svg>"}, nil
				},
			}
			r := chi.NewRouter()
			h := handler.NewHandler(engine, cache.New(10), tc.execTimeout)
			gen.HandlerFromMux(handler.NewServerInterface(h), r)

			post := func(body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				return rec
			}

			if tc.primed {
				if rec := post(`{"code":"x"}`); rec.Code != http.StatusOK || !called {
					t.Fatalf("事前の描画に失敗しました: %d, body=%s", rec.Code, rec.Body.String())
				}
				called = false
			}

			rec := post(tc.body)

			if rec.Code != tc.wantStatus {
				t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", tc.wantStatus, rec.Code, rec.Body.String())
			}
			if wantCalled := tc.wantStatus == http.StatusOK; called != wantCalled {
				t.Errorf("エンジンの呼び出しの有無が不正です: 期待値=%t, 実際=%t", wantCalled, called)
			}

			if tc.wantStatus == http.StatusOK {
				if gotTimeout != tc.wantTimeout {
					t.Errorf("エンジンに渡る期限が不正です: 期待値=%s, 実際=%s", tc.wantTimeout, gotTimeout)
				}
				if gotTimeout >= handler.ServerWriteTimeout {
					t.Errorf("期限が応答の書き出し期限以上です: 期限=%s, 書き出し期限=%s", gotTimeout, handler.ServerWriteTimeout)
				}
				return
			}

			var resp gen.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON パースに失敗しました: %v, body=%s", err, rec.Body.String())
			}
			if resp.Status != "error" || resp.ErrorCode != "INVALID_REQUEST" || resp.Message != invalidMessage {
				t.Errorf("エラー応答の内容が不正です: %+v", resp)
			}
		})
	}
}

// TestRenderTikz_BodyLimit はリクエスト本文が 1 MiB を超えると 413 になり、
// レンダリングを実行しないことを検証する。
func TestRenderTikz_BodyLimit(t *testing.T) {
	const requestID = "test-request-id"
	const limit = 1 << 20
	const prefix, suffix = `{"code":"`, `"}`

	// bodyOfSize は全体が size バイトになる、JSON として正しい本文を返す。
	bodyOfSize := func(size int) string {
		return prefix + strings.Repeat("a", size-len(prefix)-len(suffix)) + suffix
	}

	testCases := []struct {
		name          string
		body          string
		unknownLength bool // Content-Length が分からない状態にする。
		wantStatus    int
	}{
		{name: "上限ちょうど", body: bodyOfSize(limit), wantStatus: http.StatusOK},
		{name: "上限を 1 バイト超過", body: bodyOfSize(limit + 1), wantStatus: http.StatusRequestEntityTooLarge},
		{name: "長さが不明で超過", body: bodyOfSize(2 * limit), unknownLength: true, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "JSON の後ろの改行で超過", body: bodyOfSize(limit) + "\n", wantStatus: http.StatusRequestEntityTooLarge},
		{name: "小さい JSON の後ろの空白で超過", body: bodyOfSize(32) + strings.Repeat(" ", limit), wantStatus: http.StatusRequestEntityTooLarge},
		{name: "JSON でない内容で超過", body: strings.Repeat("x", 2*limit), wantStatus: http.StatusRequestEntityTooLarge},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			originalOutput := log.Writer()
			log.SetOutput(&logBuf)
			t.Cleanup(func() { log.SetOutput(originalOutput) })

			called := false
			engine := &mockTeXEngine{
				renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
					called = true
					return &tex.RenderOutput{SVG: "<svg></svg>"}, nil
				},
			}
			r := chimiddleware.RequestID(setupTestServer(engine, cache.New(10)))

			req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(chimiddleware.RequestIDHeader, requestID)
			if tc.unknownLength {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d", tc.wantStatus, rec.Code)
			}
			if wantCalled := tc.wantStatus == http.StatusOK; called != wantCalled {
				t.Errorf("エンジンの実行の有無が不正です: 期待値=%t, 実際=%t", wantCalled, called)
			}
			if tc.wantStatus == http.StatusOK {
				return
			}

			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type が不正です: %q", got)
			}
			var resp gen.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON パースに失敗しました: %v, body=%s", err, rec.Body.String())
			}
			const wantMsg = "リクエストボディが大きすぎます。1 MiB (1048576 バイト) 以内にしてください。"
			if resp.Status != "error" || resp.ErrorCode != "PAYLOAD_TOO_LARGE" || resp.Message != wantMsg {
				t.Errorf("エラー応答の内容が不正です: %+v", resp)
			}
			if got := logBuf.String(); !strings.Contains(got, requestID) || !strings.Contains(got, "PAYLOAD_TOO_LARGE") {
				t.Errorf("ログの内容が不正です: %s", got)
			}
		})
	}
}

// TestRenderTikz_BodyReadError は本文の受信が途中で失敗した場合に、
// 受信できた部分が JSON として完結していても 400 になり、レンダリングを実行しないことを検証する。
func TestRenderTikz_BodyReadError(t *testing.T) {
	called := false
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			called = true
			return &tex.RenderOutput{SVG: "<svg></svg>"}, nil
		},
	}
	r := setupTestServer(engine, cache.New(10))

	body := io.MultiReader(strings.NewReader(`{"code":"x"}`), iotest.ErrReader(io.ErrUnexpectedEOF))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error_code":"INVALID_REQUEST"`) {
		t.Errorf("応答が不正です: status=%d, body=%s", rec.Code, rec.Body.String())
	}
	if called {
		t.Error("本文の受信に失敗した要求でレンダリングを実行しました。")
	}
}

// TestRenderTikz_CompileError は TeX コンパイルエラー時の 422 応答を検証する。
func TestRenderTikz_CompileError(t *testing.T) {
	c := cache.New(10)
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			return nil, &tex.CompileError{
				Message: "uplatex compilation failed",
				Log:     "! Undefined control sequence: \\invalidcmd",
				Cause:   errors.New("exit status 1"),
			}
		},
	}
	r := setupTestServer(engine, c)

	reqBody := `{"code":"\\invalidcmd"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ステータスコードが 422 ではありません: %d, body=%s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if !strings.Contains(body, "COMPILATION_FAILED") || !strings.Contains(body, "Undefined control sequence") {
		t.Errorf("422 レスポンスの内容が不正です: %s", body)
	}
}

// TestRenderTikz_Timeout はコンパイルタイムアウト時の 504 応答を検証する。
func TestRenderTikz_Timeout(t *testing.T) {
	c := cache.New(10)
	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			return nil, context.DeadlineExceeded
		},
	}
	r := setupTestServer(engine, c)

	reqBody := `{"code":"\\draw (0,0) -- (1,1);","timeout_ms":2000}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("ステータスコードが 504 ではありません: %d, body=%s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if !strings.Contains(body, "TIMEOUT") {
		t.Errorf("504 レスポンスの内容が不正です: %s", body)
	}
}

// TestErrorResponses は 400 と 500 の応答が ErrorResponse の JSON であり、
// エラーの詳細が応答に含まれずログにだけ出ることを検証する。
func TestErrorResponses(t *testing.T) {
	const requestID = "test-request-id"
	const invalidMessage = "リクエストボディの解析に失敗しました。JSON の形式と各フィールドの型を確認してください。"
	const internalDetail = "dvisvgm 実行エラー: exit status 1 (stderr: ERROR: path=/tmp/tikz-job-123\nsecond line)"

	engine := &mockTeXEngine{
		renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
			return nil, errors.New(internalDetail)
		},
	}
	r := chimiddleware.RequestID(setupTestServer(engine, cache.New(10)))

	testCases := []struct {
		name       string
		body       string
		wantStatus int
		wantCode   string
		wantMsg    string
		wantLog    string
		hidden     []string
	}{
		{
			name:       "不正なJSON",
			body:       `{"code":`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
			wantMsg:    invalidMessage,
			wantLog:    "unexpected EOF",
			hidden:     []string{"unexpected EOF", "decode"},
		},
		{
			name:       "空の本文",
			body:       ``,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
			wantMsg:    invalidMessage,
			wantLog:    "EOF",
			hidden:     []string{"EOF", "decode"},
		},
		{
			name:       "型の違う値",
			body:       `{"code":123}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   "INVALID_REQUEST",
			wantMsg:    invalidMessage,
			wantLog:    "cannot unmarshal number",
			hidden:     []string{"unmarshal", "RenderTikzRequest"},
		},
		{
			name:       "エンジンの内部エラー",
			body:       `{"code":"\\draw (0,0) -- (1,1);"}`,
			wantStatus: http.StatusInternalServerError,
			wantCode:   "INTERNAL_ERROR",
			wantMsg:    "サーバー内部でエラーが発生しました。",
			wantLog:    `path=/tmp/tikz-job-123\nsecond line`,
			hidden:     []string{"dvisvgm", "/tmp/", "stderr"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			originalOutput := log.Writer()
			log.SetOutput(&logBuf)
			t.Cleanup(func() { log.SetOutput(originalOutput) })

			req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(chimiddleware.RequestIDHeader, requestID)
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", tc.wantStatus, rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type が不正です: %q", got)
			}

			var resp gen.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("JSON パースに失敗しました: %v, body=%s", err, rec.Body.String())
			}
			if resp.Status != "error" || resp.ErrorCode != tc.wantCode || resp.Message != tc.wantMsg {
				t.Errorf("エラー応答の内容が不正です: %+v", resp)
			}
			for _, s := range tc.hidden {
				if strings.Contains(rec.Body.String(), s) {
					t.Errorf("応答に内部の詳細 %q が含まれています: %s", s, rec.Body.String())
				}
			}

			logged := logBuf.String()
			if !strings.Contains(logged, requestID) || !strings.Contains(logged, tc.wantLog) {
				t.Errorf("ログにリクエスト ID か詳細がありません: %q", logged)
			}
			if strings.Count(logged, "\n") != 1 {
				t.Errorf("ログが 1 行ではありません: %q", logged)
			}
		})
	}
}

// TestRenderTikz_FailureLog は 422 と 504 を返すときに、
// 要約がリクエスト ID とともに 1 行でログに出て、利用者の入力と TeX のログは出ないことを検証する。
func TestRenderTikz_FailureLog(t *testing.T) {
	const requestID = "test-request-id"
	const userCode = "USER-CODE-MARKER"
	const userPreamble = "USER-PREAMBLE-MARKER"
	const texLog = "TEX-LOG-MARKER"

	testCases := []struct {
		name       string
		renderErr  error
		wantStatus int
		wantLog    []string
		hidden     []string
	}{
		{
			name: "コンパイルエラー",
			renderErr: &tex.CompileError{
				Message: "! Undefined control sequence.\nsecond line",
				Log:     texLog,
				Cause:   errors.New("exit status 1"),
			},
			wantStatus: http.StatusUnprocessableEntity,
			wantLog:    []string{"COMPILATION_FAILED", `! Undefined control sequence.\nsecond line`, "exit status 1"},
		},
		{
			name: "長い要約の切り詰め",
			renderErr: &tex.CompileError{
				Message: "! " + strings.Repeat("あ", 198) + "OVERFLOW",
				Log:     texLog,
				Cause:   errors.New("exit status 1"),
			},
			wantStatus: http.StatusUnprocessableEntity,
			wantLog:    []string{"! " + strings.Repeat("あ", 198) + `"`},
			hidden:     []string{"OVERFLOW"},
		},
		{
			name:       "タイムアウト",
			renderErr:  fmt.Errorf("uplatex の実行を中断: %w", context.DeadlineExceeded),
			wantStatus: http.StatusGatewayTimeout,
			wantLog:    []string{"TIMEOUT", "期限 2s", "uplatex の実行を中断: context deadline exceeded"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			engine := &mockTeXEngine{
				renderFunc: func(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error) {
					return nil, tc.renderErr
				},
			}
			r := chimiddleware.RequestID(setupTestServer(engine, cache.New(10)))

			var logBuf bytes.Buffer
			originalOutput := log.Writer()
			log.SetOutput(&logBuf)
			t.Cleanup(func() { log.SetOutput(originalOutput) })

			reqBody := `{"code":"` + userCode + `","preamble":"` + userPreamble + `","timeout_ms":2000}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(chimiddleware.RequestIDHeader, requestID)
			rec := httptest.NewRecorder()

			r.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", tc.wantStatus, rec.Code, rec.Body.String())
			}

			logged := logBuf.String()
			for _, s := range append([]string{requestID}, tc.wantLog...) {
				if !strings.Contains(logged, s) {
					t.Errorf("ログに %q がありません: %q", s, logged)
				}
			}
			for _, s := range append([]string{userCode, userPreamble, texLog}, tc.hidden...) {
				if strings.Contains(logged, s) {
					t.Errorf("ログに記録しない内容 %q が含まれています: %q", s, logged)
				}
			}
			if strings.Count(logged, "\n") != 1 {
				t.Errorf("ログが 1 行ではありません: %q", logged)
			}
		})
	}
}

// TestRenderTikz_CompileErrorLog は実際の tex.Engine が main.log から要約を取り出す場合に、
// ログには要約にしたエラー行だけが出て、main.log の残りと利用者の入力は出ないことを検証する。
func TestRenderTikz_CompileErrorLog(t *testing.T) {
	// 入力を含む main.tex を main.log に写し、ログ全体が記録されれば分かるようにする。
	fakeUplatex := filepath.Join(t.TempDir(), "uplatex")
	script := "#!/bin/sh\n" +
		"printf 'This is e-upTeX\\n! Undefined control sequence.\\n' > main.log\n" +
		"cat main.tex >> main.log\n" +
		"exit 1\n"
	if err := os.WriteFile(fakeUplatex, []byte(script), 0o755); err != nil {
		t.Fatalf("偽の uplatex の作成に失敗しました: %v", err)
	}
	engine, err := tex.NewEngine(tex.EngineConfig{
		Compiler: &tex.Compiler{UplatexCmd: fakeUplatex},
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}
	r := setupTestServer(engine, cache.New(10))

	var logBuf bytes.Buffer
	originalOutput := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(originalOutput) })

	reqBody := `{"code":"USER-CODE-MARKER","preamble":"% USER-PREAMBLE-MARKER"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
	}
	// 応答の log には入力が含まれる。含まれなければ、下の検査は何も確かめていない。
	for _, s := range []string{"USER-CODE-MARKER", "USER-PREAMBLE-MARKER"} {
		if !strings.Contains(rec.Body.String(), s) {
			t.Fatalf("応答の log に %q がありません: %s", s, rec.Body.String())
		}
	}

	logged := logBuf.String()
	if !strings.Contains(logged, `"! Undefined control sequence."`) || !strings.Contains(logged, "exit status 1") {
		t.Errorf("ログに要約か原因がありません: %q", logged)
	}
	for _, s := range []string{"USER-CODE-MARKER", "USER-PREAMBLE-MARKER", "This is e-upTeX"} {
		if strings.Contains(logged, s) {
			t.Errorf("ログに記録しない内容 %q が含まれています: %q", s, logged)
		}
	}
}

// TestRenderTikz_CommandStartFailure は実際の tex.Engine が uplatex を起動できない場合に、
// 500 (INTERNAL_ERROR) になることを検証する。
func TestRenderTikz_CommandStartFailure(t *testing.T) {
	engine, err := tex.NewEngine(tex.EngineConfig{
		Compiler: &tex.Compiler{UplatexCmd: "tikz-no-such-command"},
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}
	r := setupTestServer(engine, cache.New(10))

	var logBuf bytes.Buffer
	originalOutput := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(originalOutput) })

	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(`{"code":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("ステータスコードが不正です: 期待値=%d, 実際=%d, body=%s", http.StatusInternalServerError, rec.Code, rec.Body.String())
	}
	var resp gen.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("JSON パースに失敗しました: %v, body=%s", err, rec.Body.String())
	}
	if resp.ErrorCode != "INTERNAL_ERROR" {
		t.Errorf("エラーコードが不正です: %+v", resp)
	}
	if strings.Contains(rec.Body.String(), "tikz-no-such-command") {
		t.Errorf("応答に内部の詳細が含まれています: %s", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "tikz-no-such-command") {
		t.Errorf("ログに起動の失敗の原因がありません: %q", logBuf.String())
	}
}

// failingWriter は本文の書き込みに必ず失敗する http.ResponseWriter。
type failingWriter struct {
	*httptest.ResponseRecorder
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("connection reset by peer")
}

// TestErrorLog_ResponseWriteFailure は状態コードの送信後に本文の書き出しが失敗した場合、
// 送っていない状態コードをログに記録しないことを検証する。
func TestErrorLog_ResponseWriteFailure(t *testing.T) {
	const requestID = "test-request-id"
	r := chimiddleware.RequestID(setupTestServer(&mockTeXEngine{}, cache.New(10)))

	var logBuf bytes.Buffer
	originalOutput := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(originalOutput) })

	req := httptest.NewRequest(http.MethodPost, "/api/v1/render/tikz", strings.NewReader(`{"code":"x"}`))
	req.Header.Set(chimiddleware.RequestIDHeader, requestID)
	rec := httptest.NewRecorder()

	r.ServeHTTP(failingWriter{rec}, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("送信済みのステータスコードが不正です: 期待値=%d, 実際=%d", http.StatusOK, rec.Code)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, requestID) || !strings.Contains(logged, "connection reset by peer") {
		t.Errorf("ログにリクエスト ID か詳細がありません: %q", logged)
	}
	if strings.Contains(logged, "status=500") {
		t.Errorf("送信していないステータスコードがログに記録されています: %q", logged)
	}
}

// TestDocsEndpoints は Swagger UI および OpenAPI 定義ファイルの配信を検証する。
func TestDocsEndpoints(t *testing.T) {
	c := cache.New(10)
	engine := &mockTeXEngine{}
	r := setupTestServer(engine, c)

	// GET /openapi.yaml
	reqSpec := httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil)
	recSpec := httptest.NewRecorder()
	r.ServeHTTP(recSpec, reqSpec)

	if recSpec.Code != http.StatusOK {
		t.Errorf("/openapi.yaml のステータスコードが不正です: %d", recSpec.Code)
	}
	if !strings.Contains(recSpec.Body.String(), "openapi: 3.1.0") {
		t.Errorf("/openapi.yaml の内容が不正です: %s", recSpec.Body.String())
	}

	// GET /docs
	reqDocs := httptest.NewRequest(http.MethodGet, "/docs", nil)
	recDocs := httptest.NewRecorder()
	r.ServeHTTP(recDocs, reqDocs)

	if recDocs.Code != http.StatusOK {
		t.Errorf("/docs のステータスコードが不正です: %d", recDocs.Code)
	}
	if !strings.Contains(recDocs.Body.String(), "SwaggerUIBundle") {
		t.Errorf("/docs の HTML 内容が不正です: %s", recDocs.Body.String())
	}
}

// TestDocsExternalAssets は /docs が外部から読み込む資産について、版の固定と SRI を検証する。
//
// 期待値は指定した版の配布物から求めた値。版を上げる場合は、URL とハッシュをともに更新する。
func TestDocsExternalAssets(t *testing.T) {
	const base = "https://unpkg.com/swagger-ui-dist@5.36.0/"
	// 値は integrity 属性の期待値。アイコンはブラウザーが SRI を検査しないため空。
	want := map[string]string{
		base + "swagger-ui.css":                  "sha384-z/AtSaOHGn5MJ5auAHXUypohywlIWLBZo1jeGmhdpVIbCnFhxAH92cwdV41oyINc",
		base + "favicon-32x32.png":               "",
		base + "swagger-ui-bundle.js":            "sha384-fUpRgC19yPykTqzdrUbdAg8NTiu16NEKf9U12J+IJWCg8/1mEI8f2+PEIz60Wyd+",
		base + "swagger-ui-standalone-preset.js": "sha384-My2aDM4r2Mbm3ybHcubKm9O9U8FEjvF/O5nGvE9YK5dzqOTbWEKa79RPJ1krdMaF",
	}

	rec := httptest.NewRecorder()
	handler.ServeSwaggerUI(rec, httptest.NewRequest(http.MethodGet, "/docs", nil))

	tagPattern := regexp.MustCompile(`(?i)<(?:script|link)\b[^>]*>`)
	refPattern := regexp.MustCompile(`(?i)\b(?:src|href)\b`)
	urlPattern := regexp.MustCompile(`\s(?:src|href)="([^"]*)"`)
	found := map[string]bool{}
	for _, tag := range tagPattern.FindAllString(rec.Body.String(), -1) {
		match := urlPattern.FindStringSubmatch(tag)
		if match == nil {
			// 引用符や大文字などの書き方の違いで、検査をすり抜けさせない。
			if refPattern.MatchString(tag) {
				t.Errorf("読み込み先を取り出せない書き方です: %s", tag)
			}
			continue // 読み込み先の無いインラインのスクリプト。
		}
		integrity, ok := want[match[1]]
		if !ok {
			t.Errorf("想定しない読み込み先です: %s", tag)
			continue
		}
		found[match[1]] = true
		if integrity == "" {
			continue
		}
		if !strings.Contains(tag, ` integrity="`+integrity+`"`) {
			t.Errorf("integrity が無いか不正です: %s", tag)
		}
		if !strings.Contains(tag, ` crossorigin="anonymous"`) {
			t.Errorf("crossorigin が無いか不正です: %s", tag)
		}
	}
	for url := range want {
		if !found[url] {
			t.Errorf("読み込みがありません: %s", url)
		}
	}
}
