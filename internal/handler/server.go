package handler

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tex-tikz-server/api/gen"
)

// ServerWriteTimeout は HTTP サーバーが応答を書き終えるまでの期限。
// 超えると利用者には応答が届かないため、レンダリングの期限の最大値より長くする。
const ServerWriteTimeout = 30 * time.Second

// NewServerInterface は ssi を、ルーターに登録できる gen.ServerInterface に変換する。
//
// リクエスト本文を解析できない場合は 400 (INVALID_REQUEST)、
// ssi がエラーを返した場合は 500 (INTERNAL_ERROR) を、
// いずれも ErrorResponse の JSON で返す。
// 応答の文言は固定で、エラーの詳細はリクエスト ID とともにログにだけ出す。
// 応答の書き出しの途中で失敗した場合もログに出すが、送信済みの状態コードは変わらない。
// ログにリクエスト ID を含めるには、ルーターに chi の middleware.RequestID が必要。
func NewServerInterface(ssi gen.StrictServerInterface) gen.ServerInterface {
	return gen.NewStrictHandlerWithOptions(ssi, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			respondError(w, r, err, http.StatusBadRequest, "INVALID_REQUEST",
				"リクエストボディの解析に失敗しました。JSON の形式と各フィールドの型を確認してください。")
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			respondError(w, r, err, http.StatusInternalServerError, "INTERNAL_ERROR",
				"サーバー内部でエラーが発生しました。")
		},
	})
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
