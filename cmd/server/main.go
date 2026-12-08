// Package main は TikZ / TeX レンダリングサーバーのエントリポイント。
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"

	"tex-tikz-server/api/gen"
	"tex-tikz-server/internal/auth"
	"tex-tikz-server/internal/cache"
	"tex-tikz-server/internal/config"
	"tex-tikz-server/internal/handler"
	"tex-tikz-server/internal/tex"
)

// 停止にかける時間の上限。合計は、Cloud Run が SIGKILL を送るまでの猶予 (10 秒) より短くする。
const (
	// shutdownDrainTimeout は、処理中のリクエストが自然に終わるのを待つ時間。
	shutdownDrainTimeout = 7 * time.Second

	// shutdownCancelTimeout は、取り消したリクエストの後始末を待つ時間。
	// TeX のコマンドの出力の管を閉じるまでの待ち (1 秒) より長くする。
	shutdownCancelTimeout = 2 * time.Second
)

func main() {
	log.Println("TikZ / TeX レンダリングサーバーを初期化しています...")

	// 子プロセスから環境変数を読まれないようにする。保護できない状態では起動しない。
	if err := setNonDumpable(); err != nil {
		log.Fatalf("プロセスの保護に失敗しました: %v", err)
	}

	// 1. 設定の読み込み
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("設定の読み込みに失敗しました: %v", err)
	}

	// 2. キャッシュの初期化
	lruCache := cache.New(cfg.CacheSize)
	log.Printf("LRU キャッシュを初期化しました (容量: %d 件)", cfg.CacheSize)

	// 3. TeX エンジンの初期化
	engine, err := tex.NewEngine(tex.EngineConfig{
		FontDir: cfg.FontDir,
	})
	if err != nil {
		log.Fatalf("TeX エンジンの初期化に失敗しました: %v", err)
	}
	log.Printf("TeX エンジンを初期化しました (フォントディレクトリ: %s)", cfg.FontDir)

	// 4. ハンドラーおよび StrictHandler の生成
	h := handler.NewHandler(engine, lruCache, cfg.ExecTimeout())
	strictHandler := handler.NewServerInterface(h)

	// 5. HTTP ルーターの構築
	r := chi.NewRouter()

	// 標準ミドルウェアの適用
	r.Use(chimiddleware.RequestID)
	r.Use(chimiddleware.RealIP)
	r.Use(chimiddleware.Logger)
	r.Use(chimiddleware.Recoverer)

	// API キー認証ミドルウェアの適用 (/health, /docs, /openapi.yaml はホワイトリスト除外)
	r.Use(auth.NewMiddleware(cfg.APIKey))

	// ドキュメント配信エンドポイントの登録 (/docs, /openapi.yaml)
	handler.RegisterDocsHandlers(r)

	// OpenAPI 自動生成ルーティングの登録 (/health, /api/v1/render/tikz)
	gen.HandlerFromMux(strictHandler, r)

	// 6. HTTP サーバーの作成
	srv := &http.Server{
		Addr:         cfg.Addr(),
		Handler:      r,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: handler.ServerWriteTimeout,
		IdleTimeout:  120 * time.Second,
	}

	// 7. 停止シグナルの登録
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	// TeX は別のプロセスグループで動き、端末を閉じた際の SIGHUP が届かないため、サーバーが受けて停止する。
	// nohup などで無視を指定して起動された場合は、その指定を保つ。
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(quit, syscall.SIGHUP)
	}

	// 8. サーバーの起動と、シグナル受信による停止
	log.Printf("サーバーを起動しました (アドレス: %s)", cfg.Addr())
	if err := serve(srv, quit); err != nil {
		log.Fatalf("サーバーが異常終了しました: %v", err)
	}

	log.Println("サーバーが正常に終了しました。")
}

// serve は srv を起動し、quit がシグナルを受けるか、待受に失敗するまで実行して停止する。
//
// 停止では、処理中のリクエストを shutdownDrainTimeout まで待つ。
// 過ぎた場合はリクエストの context を取り消し、
// ハンドラーが後始末を終えて戻るのを shutdownCancelTimeout まで待つ。
// 取り消しが起きた場合と、待受に失敗した場合はエラーを返す。
//
// 取り消しに使うため、srv.BaseContext は上書きする。
func serve(srv *http.Server, quit <-chan os.Signal) error {
	baseCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	srv.BaseContext = func(net.Listener) context.Context { return baseCtx }

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- srv.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		// 受け付け済みのリクエストが残りうるため、同じ手順で停止する。
		return errors.Join(fmt.Errorf("HTTP サーバーの実行に失敗: %w", err), shutdown(srv, cancelRequests, shutdownDrainTimeout, shutdownCancelTimeout))
	case sig := <-quit:
		log.Printf("シャットダウンシグナルを受信しました: %v", sig)
		return shutdown(srv, cancelRequests, shutdownDrainTimeout, shutdownCancelTimeout)
	}
}

// shutdown は新しい接続の受付を止め、処理中のリクエストが終わるのを drainTimeout まで待つ。
// 過ぎた場合は cancelRequests で取り消し、終わるのを cancelTimeout まで改めて待つ。
func shutdown(srv *http.Server, cancelRequests context.CancelFunc, drainTimeout, cancelTimeout time.Duration) error {
	drainCtx, stopDrain := context.WithTimeout(context.Background(), drainTimeout)
	defer stopDrain()

	drainErr := srv.Shutdown(drainCtx)
	if drainErr != nil {
		// Shutdown は間隔を空けて完了を確かめるため、期限の直前に終わったリクエストを見落とす。
		// 呼び直すと、期限切れの context でも完了を 1 回確かめる。
		drainErr = srv.Shutdown(drainCtx)
	}
	if drainErr == nil {
		return nil
	}

	log.Printf("処理中のリクエストを取り消します: %v", drainErr)
	cancelRequests()

	cancelCtx, stopWait := context.WithTimeout(context.Background(), cancelTimeout)
	defer stopWait()

	if err := srv.Shutdown(cancelCtx); err != nil {
		// 本文の受信中など、取り消しで終わらないリクエストは接続を閉じる。
		_ = srv.Close()
		return fmt.Errorf("取り消したリクエストの終了を待てずに停止: %w", err)
	}
	return fmt.Errorf("処理中のリクエストを取り消して停止: %w", drainErr)
}
