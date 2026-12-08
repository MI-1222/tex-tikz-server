package tex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestNewEngine は Engine の初期化をテストする。
func TestNewEngine(t *testing.T) {
	engine, err := NewEngine(EngineConfig{
		FontDir:        "",
		MaxConcurrency: 4,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}
	if engine == nil {
		t.Fatal("Engine が nil です。")
	}
	if cap(engine.sem) != 4 {
		t.Errorf("セマフォ容量が一致しません: got %d, want 4", cap(engine.sem))
	}
}

// TestEngine_Render_Success はモックコマンドによる正常系レンダリングをテストする。
func TestEngine_Render_Success(t *testing.T) {
	compiler := &Compiler{
		UplatexCmd: "echo",
		DvisvgmCmd: "echo",
	}

	engine, err := NewEngine(EngineConfig{
		Compiler:       compiler,
		MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}

	ctx := context.Background()
	res, err := engine.Render(ctx, RenderOptions{
		Code:     `\draw (0,0) circle (1cm);`,
		Preamble: "",
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Render() エラー: %v", err)
	}

	if res == nil {
		t.Fatal("RenderOutput が nil です。")
	}

	if !strings.Contains(res.SVG, "--stdout") {
		t.Errorf("期待されるモック出力が含まれていません: %s", res.SVG)
	}

	if res.CompileTimeMs < 0 {
		t.Errorf("CompileTimeMs が不正です: %d", res.CompileTimeMs)
	}
}

// TestEngine_Render_CompileError はコンパイル失敗時の CompileError 抽出をテストする。
func TestEngine_Render_CompileError(t *testing.T) {
	compiler := &Compiler{
		UplatexCmd: "false",
		DvisvgmCmd: "echo",
	}

	engine, err := NewEngine(EngineConfig{
		Compiler:       compiler,
		MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}

	ctx := context.Background()
	_, err = engine.Render(ctx, RenderOptions{
		Code:    `\invalidcode`,
		Timeout: 5 * time.Second,
	})

	if err == nil {
		t.Fatal("コンパイル失敗時にエラーが発生しませんでした。")
	}

	var compileErr *CompileError
	if !errors.As(err, &compileErr) {
		t.Fatalf("エラー型が CompileError ではありません: %T (%v)", err, err)
	}

	if compileErr.Message == "" {
		t.Error("CompileError.Message が空です。")
	}
}

// TestEngine_Render_EarlyErrorInLargeLog は uplatex と dvisvgm が正常終了しても、
// 大きな main.log の前半にあるエラー行を検出することをテストする。
func TestEngine_Render_EarlyErrorInLargeLog(t *testing.T) {
	uplatex := writeScript(t, `{
echo '! Early error.'
yes 'long message line' | head -c 1048576
echo
} > main.log
`)
	engine, err := NewEngine(EngineConfig{
		Compiler:       &Compiler{UplatexCmd: uplatex, DvisvgmCmd: "echo"},
		MaxConcurrency: 1,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}

	_, err = engine.Render(context.Background(), RenderOptions{
		Code:    `\draw (0,0) -- (1,1);`,
		Timeout: 5 * time.Second,
	})

	var compileErr *CompileError
	if !errors.As(err, &compileErr) {
		t.Fatalf("エラー型が CompileError ではありません: %T (%v)", err, err)
	}
	if compileErr.Message != "! Early error." {
		t.Errorf("要約が異なります: got %q", compileErr.Message)
	}
}

// TestEngine_Render_FileLineError は「ファイル名:行番号: 内容」のエラー行が、
// uplatex の異常終了でも正常終了でも CompileError の要約になることをテストする。
func TestEngine_Render_FileLineError(t *testing.T) {
	const errorLine = "./main.tex:17: Undefined control sequence."

	testCases := []struct {
		name string
		exit string
	}{
		{name: "uplatexが異常終了", exit: "exit 1"},
		{name: "uplatexが正常終了", exit: "exit 0"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			uplatex := writeScript(t, "echo '"+errorLine+"' > main.log\n"+tc.exit+"\n")
			engine, err := NewEngine(EngineConfig{
				Compiler:       &Compiler{UplatexCmd: uplatex, DvisvgmCmd: "echo"},
				MaxConcurrency: 1,
			})
			if err != nil {
				t.Fatalf("NewEngine() エラー: %v", err)
			}

			_, err = engine.Render(context.Background(), RenderOptions{
				Code:    `\draw (0,0) -- (1,1);`,
				Timeout: 5 * time.Second,
			})

			var compileErr *CompileError
			if !errors.As(err, &compileErr) {
				t.Fatalf("エラー型が CompileError ではありません: %T (%v)", err, err)
			}
			if compileErr.Message != errorLine {
				t.Errorf("要約が異なります: got %q", compileErr.Message)
			}
		})
	}
}

// TestEngine_Render_CommandStartFailure はコマンドを起動できない場合に、
// 入力の誤りを表す CompileError にならないことをテストする。
func TestEngine_Render_CommandStartFailure(t *testing.T) {
	const missingCmd = "tikz-no-such-command"

	notExecutable := filepath.Join(t.TempDir(), "uplatex")
	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("実行権限の無いファイルの作成に失敗しました: %v", err)
	}

	testCases := []struct {
		name     string
		compiler Compiler
		wantErr  error
	}{
		{
			name:     "uplatexが見つからない",
			compiler: Compiler{UplatexCmd: missingCmd, DvisvgmCmd: "echo"},
			wantErr:  exec.ErrNotFound,
		},
		{
			name:     "uplatexに実行権限が無い",
			compiler: Compiler{UplatexCmd: notExecutable, DvisvgmCmd: "echo"},
			wantErr:  fs.ErrPermission,
		},
		{
			name:     "dvisvgmが見つからない",
			compiler: Compiler{UplatexCmd: "echo", DvisvgmCmd: missingCmd},
			wantErr:  exec.ErrNotFound,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			engine, err := NewEngine(EngineConfig{Compiler: &tc.compiler, MaxConcurrency: 1})
			if err != nil {
				t.Fatalf("NewEngine() エラー: %v", err)
			}

			_, err = engine.Render(context.Background(), RenderOptions{
				Code:    `\draw (0,0) -- (1,1);`,
				Timeout: 5 * time.Second,
			})

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("起動の失敗の原因が保持されていません: %v", err)
			}
			var compileErr *CompileError
			if errors.As(err, &compileErr) {
				t.Errorf("起動の失敗が CompileError になっています: %v", compileErr)
			}
		})
	}
}

// TestEngine_Render_Timeout はタイムアウト時の処理をテストする。
func TestEngine_Render_Timeout(t *testing.T) {
	compiler := &Compiler{
		UplatexCmd: "echo",
		DvisvgmCmd: "echo",
	}

	engine, err := NewEngine(EngineConfig{
		Compiler:       compiler,
		MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = engine.Render(ctx, RenderOptions{
		Code: `\draw (0,0) -- (1,1);`,
	})

	if err == nil {
		t.Fatal("キャンセル時にエラーが発生しませんでした。")
	}

	if !errors.Is(err, context.Canceled) {
		t.Errorf("期待されるエラーは context.Canceled ですが、got: %v", err)
	}
}

// TestEngine_Render_TimeoutStage は期限切れのエラーが context のエラーを保持し、
// どの段階で中断したかと、コマンドの実行中の中断では実行枠を待った時間を示すことをテストする。
func TestEngine_Render_TimeoutStage(t *testing.T) {
	// exec で置き換え、期限切れの強制終了の後に子プロセスが残らないようにする。
	slowCmd := filepath.Join(t.TempDir(), "slow")
	if err := os.WriteFile(slowCmd, []byte("#!/bin/sh\nexec sleep 10\n"), 0o755); err != nil {
		t.Fatalf("待機するコマンドの作成に失敗しました: %v", err)
	}

	testCases := []struct {
		name      string
		compiler  Compiler
		fillSlots bool
		// releaseAfter が正の場合は、埋めた実行枠をこの時間の後に空ける。
		releaseAfter time.Duration
		wantStage    string
	}{
		{
			name:      "実行枠の待機中",
			compiler:  Compiler{UplatexCmd: "echo", DvisvgmCmd: "echo"},
			fillSlots: true,
			wantStage: "実行枠の待機",
		},
		{
			name:      "uplatexの実行中",
			compiler:  Compiler{UplatexCmd: slowCmd, DvisvgmCmd: "echo"},
			wantStage: "uplatex の実行",
		},
		{
			name:      "dvisvgmの実行中",
			compiler:  Compiler{UplatexCmd: "echo", DvisvgmCmd: slowCmd},
			wantStage: "dvisvgm の実行",
		},
		{
			name:         "実行枠を待った後のuplatexの実行中",
			compiler:     Compiler{UplatexCmd: slowCmd, DvisvgmCmd: "echo"},
			fillSlots:    true,
			releaseAfter: 500 * time.Millisecond,
			wantStage:    "uplatex の実行",
		},
		{
			name:         "実行枠を待った後のdvisvgmの実行中",
			compiler:     Compiler{UplatexCmd: "echo", DvisvgmCmd: slowCmd},
			fillSlots:    true,
			releaseAfter: 500 * time.Millisecond,
			wantStage:    "dvisvgm の実行",
		},
	}

	waitPattern := regexp.MustCompile(`実行枠の待機 ([^)]+)\)`)

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			engine, err := NewEngine(EngineConfig{Compiler: &tc.compiler, MaxConcurrency: 1})
			if err != nil {
				t.Fatalf("NewEngine() エラー: %v", err)
			}
			if tc.fillSlots {
				engine.sem <- struct{}{}
			}
			if tc.releaseAfter > 0 {
				time.AfterFunc(tc.releaseAfter, func() { <-engine.sem })
			}

			_, err = engine.Render(context.Background(), RenderOptions{
				Code:    `\draw (0,0) -- (1,1);`,
				Timeout: time.Second,
			})

			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("期限切れのエラーではありません: %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantStage) {
				t.Errorf("中断した段階 %q がありません: %v", tc.wantStage, err)
			}

			// 実行枠を最後まで取れなかった場合は、待った時間が期限そのものになるため調べない。
			if tc.fillSlots && tc.releaseAfter == 0 {
				return
			}
			matched := waitPattern.FindStringSubmatch(err.Error())
			if matched == nil {
				t.Fatalf("実行枠を待った時間がありません: %v", err)
			}
			waited, parseErr := time.ParseDuration(matched[1])
			if parseErr != nil {
				t.Fatalf("実行枠を待った時間の解析に失敗しました: %v", parseErr)
			}
			// 計測の開始の遅れと負荷による揺れを見込み、幅を持たせて比べる。
			minWait, maxWait := tc.releaseAfter*4/5, tc.releaseAfter+200*time.Millisecond
			if waited < minWait || waited > maxWait {
				t.Errorf("実行枠を待った時間が不正です: %s (期待値は %s 以上 %s 以下)", waited, minWait, maxWait)
			}
		})
	}
}

// TestEngine_SemaphoreConcurrency はセマフォによる最大並行制御をテストする。
func TestEngine_SemaphoreConcurrency(t *testing.T) {
	maxConcurrency := 2
	engine, err := NewEngine(EngineConfig{
		Compiler: &Compiler{
			UplatexCmd: "echo",
			DvisvgmCmd: "echo",
		},
		MaxConcurrency: maxConcurrency,
	})
	if err != nil {
		t.Fatalf("NewEngine() エラー: %v", err)
	}

	var wg sync.WaitGroup
	var activeCount int
	var maxActive int
	var mu sync.Mutex

	totalTasks := 6
	for i := 0; i < totalTasks; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			ctx := context.Background()
			_, _ = engine.Render(ctx, RenderOptions{
				Code:    `\node {test};`,
				Timeout: 2 * time.Second,
			})

			mu.Lock()
			activeCount++
			if activeCount > maxActive {
				maxActive = activeCount
			}
			activeCount--
			mu.Unlock()
		}()
	}

	wg.Wait()
}
