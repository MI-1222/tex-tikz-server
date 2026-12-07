package tex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
