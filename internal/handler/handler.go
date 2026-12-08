// Package handler は OpenAPI 定義に基づく HTTP リクエストハンドラーを提供するパッケージ。
package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tex-tikz-server/api/gen"
	"tex-tikz-server/internal/cache"
	"tex-tikz-server/internal/tex"
)

// ServerVersion は API サーバーのバージョン情報。
const ServerVersion = "1.1.0"

// timeout_ms に指定できる範囲 (ミリ秒)。api/openapi.yaml の minimum と maximum に合わせる。
const (
	minTimeoutMs = 1000
	maxTimeoutMs = 15000
)

// TeXRenderer は TeX コンパイル実行を行うインターフェース。
// テスト時のモック化を容易にするために定義。
type TeXRenderer interface {
	Render(ctx context.Context, opts tex.RenderOptions) (*tex.RenderOutput, error)
}

// ResultCacher はキャッシュ操作を行うインターフェース。
type ResultCacher interface {
	Get(key string) (string, bool)
	Set(key, value string)
}

// Handler は StrictServerInterface を実装するハンドラー構造体。
type Handler struct {
	engine     TeXRenderer
	cache      ResultCacher
	maxTimeout time.Duration // レンダリングの期限の上限。timeout_ms を省略した場合の期限でもある。
}

// NewHandler は新しい Handler インスタンスを生成する。
//
// execTimeout は 1 リクエストあたりのレンダリングの期限の上限。
// 0 以下の場合は 10 秒、timeout_ms の最大値 (15 秒) を超える場合は 15 秒にする。
func NewHandler(engine TeXRenderer, cache ResultCacher, execTimeout time.Duration) *Handler {
	if execTimeout <= 0 {
		execTimeout = 10 * time.Second
	}

	return &Handler{
		engine:     engine,
		cache:      cache,
		maxTimeout: min(execTimeout, maxTimeoutMs*time.Millisecond),
	}
}

// CheckHealth はヘルスチェックエンドポイント (GET /health) のハンドラー。
func (h *Handler) CheckHealth(ctx context.Context, request gen.CheckHealthRequestObject) (gen.CheckHealthResponseObject, error) {
	return gen.CheckHealth200JSONResponse{
		Status:  "ok",
		Version: ServerVersion,
	}, nil
}

// RenderTikz は TikZ レンダリングエンドポイント (POST /api/v1/render/tikz) のハンドラー。
//
// request.Body が nil の場合は 400 を返す。
// 生成コードは本文の解析に成功した場合にだけ、Body を設定してこのメソッドを呼ぶため、
// HTTP 経由ではこの分岐に到達しない。直接呼び出した場合に備えた防御である。
//
// timeout_ms が 1000〜15000 の外の場合は 400 を返す。
// レンダリングの期限は timeout_ms と NewHandler に渡した上限の短いほうで、省略した場合は上限を使う。
//
// 422 と 504 を返す場合は、要約を 1 行でログに出す。
// 422 はエラーの要約 (先頭の 200 文字まで) と原因、504 は期限と中断の理由 (段階と、実行枠を待った時間) を記録し、
// リクエストの code と preamble の全体や TeX のログは記録しない。
// ログにリクエスト ID を含めるには、ルーターに chi の middleware.RequestID が必要。
func (h *Handler) RenderTikz(ctx context.Context, request gen.RenderTikzRequestObject) (gen.RenderTikzResponseObject, error) {
	startTime := time.Now()

	// 1. リクエストボディの存在確認
	if request.Body == nil {
		return gen.RenderTikz400JSONResponse{
			Status:    "error",
			ErrorCode: "INVALID_REQUEST",
			Message:   "リクエストボディが空です。",
		}, nil
	}

	code := strings.TrimSpace(request.Body.Code)
	if code == "" {
		return gen.RenderTikz400JSONResponse{
			Status:    "error",
			ErrorCode: "INVALID_REQUEST",
			Message:   "code フィールドは必須であり、空文字は許可されません。",
		}, nil
	}

	// 省略は許すが、指定した値はスキーマの enum に限る (空文字も不可)。
	if request.Body.Format != nil && !request.Body.Format.Valid() {
		return gen.RenderTikz400JSONResponse{
			Status:    "error",
			ErrorCode: "INVALID_REQUEST",
			Message:   "format フィールドは svg のみ指定できます。",
		}, nil
	}

	// 乗算の桁あふれを防ぐため、time.Duration に変換する前に範囲を検査する。
	if ms := request.Body.TimeoutMs; ms != nil && (*ms < minTimeoutMs || *ms > maxTimeoutMs) {
		return gen.RenderTikz400JSONResponse{
			Status:    "error",
			ErrorCode: "INVALID_REQUEST",
			Message:   fmt.Sprintf("timeout_ms フィールドは %d 以上 %d 以下で指定してください。", minTimeoutMs, maxTimeoutMs),
		}, nil
	}

	// 2. パラメータの抽出とデフォルト値の適用
	// 出力形式は svg だけのため、指定の有無によらず固定する。
	format := string(gen.Svg)

	preamble := ""
	if request.Body.Preamble != nil {
		preamble = *request.Body.Preamble
	}

	timeout := h.maxTimeout
	if request.Body.TimeoutMs != nil {
		timeout = min(timeout, time.Duration(*request.Body.TimeoutMs)*time.Millisecond)
	}

	// 3. キャッシュキーの計算
	hashKey := cache.ComputeKey(code, preamble, format)

	// 4. キャッシュの検索
	if cachedSVG, ok := h.cache.Get(hashKey); ok {
		elapsedMs := int(time.Since(startTime).Milliseconds())
		return gen.RenderTikz200JSONResponse{
			Status:        "success",
			Format:        format,
			Svg:           cachedSVG,
			Cached:        true,
			Hash:          hashKey,
			CompileTimeMs: elapsedMs,
		}, nil
	}

	// 5. TeX エンジンの実行 (コンパイル)
	renderOpts := tex.RenderOptions{
		Code:     code,
		Preamble: preamble,
		Timeout:  timeout,
	}

	output, err := h.engine.Render(ctx, renderOpts)
	if err != nil {
		// コンパイルエラーのハンドリング
		var compileErr *tex.CompileError
		if errors.As(err, &compileErr) {
			// 要約は利用者の入力に由来する文字列を含みうるため、長さを制限し、%q で 1 行に収める。
			log.Printf("[%s] TikZ のレンダリングに失敗しました (COMPILATION_FAILED): %.200q (原因: %v)",
				chimiddleware.GetReqID(ctx), compileErr.Message, compileErr.Cause)
			return gen.RenderTikz422JSONResponse{
				Status:    "error",
				ErrorCode: "COMPILATION_FAILED",
				Message:   compileErr.Message,
				Log:       compileErr.Log,
			}, nil
		}

		// タイムアウトエラーのハンドリング
		if errors.Is(err, context.DeadlineExceeded) {
			log.Printf("[%s] TikZ のレンダリングに失敗しました (TIMEOUT): 期限 %s: %q",
				chimiddleware.GetReqID(ctx), timeout, err.Error())
			return gen.RenderTikz504JSONResponse{
				Status:    "error",
				ErrorCode: "TIMEOUT",
				Message:   "TikZ のレンダリング処理がタイムアウトしました。",
			}, nil
		}

		// その他の予期しないエラー
		return nil, err
	}

	// 6. 成功結果をキャッシュに保存
	h.cache.Set(hashKey, output.SVG)

	return gen.RenderTikz200JSONResponse{
		Status:        "success",
		Format:        format,
		Svg:           output.SVG,
		Cached:        false,
		Hash:          hashKey,
		CompileTimeMs: output.CompileTimeMs,
	}, nil
}
