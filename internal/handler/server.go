package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tex-tikz-server/api/gen"
)

// ServerWriteTimeout は HTTP サーバーが応答を書き終えるまでの期限。
// 超えると利用者には応答が届かないため、レンダリングの期限の最大値より長くする。
const ServerWriteTimeout = 30 * time.Second

// MaxRequestBodyBytes はレンダリングのリクエスト本文の大きさの上限 (1 MiB)。
const MaxRequestBodyBytes = 1 << 20

// NewServerInterface は ssi を、ルーターに登録できる gen.ServerInterface に変換する。
//
// リクエスト本文を受信または解析できない場合は 400 (INVALID_REQUEST)、
// 本文全体が MaxRequestBodyBytes を超える場合は内容によらず 413 (PAYLOAD_TOO_LARGE)、
// ssi がエラーを返した場合は 500 (INTERNAL_ERROR) を、
// いずれも ErrorResponse の JSON で返す。
// 応答の文言は固定で、エラーの詳細はリクエスト ID とともにログにだけ出す。
// 応答の書き出しの途中で失敗した場合もログに出すが、送信済みの状態コードは変わらない。
// ログにリクエスト ID を含めるには、ルーターに chi の middleware.RequestID が必要。
func NewServerInterface(ssi gen.StrictServerInterface) gen.ServerInterface {
	strict := gen.NewStrictHandlerWithOptions(ssi, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: respondRequestError,
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			respondError(w, r, err, http.StatusInternalServerError, "INTERNAL_ERROR",
				"サーバー内部でエラーが発生しました。")
		},
	})
	return bodyLimitedServer{strict}
}

// respondRequestError はリクエスト本文の受信と解析の失敗を応答する。
// 大きさの上限の超過は 413、それ以外は 400 にする。
func respondRequestError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		respondError(w, r, err, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE",
			"リクエストボディが大きすぎます。1 MiB (1048576 バイト) 以内にしてください。")
		return
	}
	respondError(w, r, err, http.StatusBadRequest, "INVALID_REQUEST",
		"リクエストボディの解析に失敗しました。JSON の形式と各フィールドの型を確認してください。")
}

// bodyLimitedServer は、本文を持つ操作の本文の大きさを制限する gen.ServerInterface。
type bodyLimitedServer struct {
	gen.ServerInterface
}

// RenderTikz は本文を MaxRequestBodyBytes まで読み切ってから処理する。
//
// 生成コードの解析は先頭の JSON の値で読み込みを終えるため、解析中の制限では、
// 値の後ろが長い本文を超過と判定できない。
func (s bodyLimitedServer) RenderTikz(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequestBodyBytes))
	if err != nil {
		respondRequestError(w, r, fmt.Errorf("リクエスト本文の読み込みに失敗: %w", err))
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.ServerInterface.RenderTikz(w, r)
}

// respondError は cause をログに記録し、固定の文言を持つ ErrorResponse を返却する。
func respondError(w http.ResponseWriter, r *http.Request, cause error, status int, errorCode, message string) {
	// 応答の送信後に呼ばれた場合は status が使われないため、状態コードは記録しない。
	// cause は外部コマンドの出力など改行を含みうるため、%q で 1 行に収める。
	log.Printf("[%s] %s %s の処理に失敗しました (%s): %q",
		chimiddleware.GetReqID(r.Context()), r.Method, r.URL.Path, errorCode, cause.Error())

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	// 状態コードの送信後は応答を差し替えられないため、書き込みの失敗は無視する。
	_ = json.NewEncoder(w).Encode(gen.ErrorResponse{
		Status:    "error",
		ErrorCode: errorCode,
		Message:   message,
	})
}
