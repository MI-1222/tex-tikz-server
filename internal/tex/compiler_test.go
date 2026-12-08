package tex

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestNewCompiler は Compiler の初期化をテストする。
func TestNewCompiler(t *testing.T) {
	c := NewCompiler()
	if c == nil {
		t.Fatal("NewCompiler() が nil")
	}
	if c.UplatexCmd != "uplatex" {
		t.Errorf("期待される UplatexCmd: uplatex, got: %s", c.UplatexCmd)
	}
	if c.DvisvgmCmd != "dvisvgm" {
		t.Errorf("期待される DvisvgmCmd: dvisvgm, got: %s", c.DvisvgmCmd)
	}
}

// TestBuildArgs はコマンド引数の構築をテストする。
func TestBuildArgs(t *testing.T) {
	svgArgs := func(mapFileName string) []string {
		return []string{"--no-specials=ps", "--no-fonts", "--fontmap=" + mapFileName, "--clipjoin", "--precision=2", "--stdout", "main.dvi"}
	}

	testCases := []struct {
		name string
		got  []string
		want []string
	}{
		{
			name: "uplatex",
			got:  BuildDVIArgs(),
			want: []string{"-interaction=nonstopmode", "-no-shell-escape", "-file-line-error", "main.tex"},
		},
		{name: "dvisvgm (マップ名の指定あり)", got: BuildSVGArgs("custom.map"), want: svgArgs("custom.map")},
		{name: "dvisvgm (マップ名の指定なし)", got: BuildSVGArgs(""), want: svgArgs("fontmap.map")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if !slices.Equal(tc.got, tc.want) {
				t.Errorf("引数が一致しません: got %q, want %q", tc.got, tc.want)
			}
		})
	}
}

// TestCompiler_CommandArgs は、コマンドに渡る引数が BuildDVIArgs と BuildSVGArgs に一致することをテストする。
func TestCompiler_CommandArgs(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	// 受け取った引数を 1 行に 1 つずつ出力するコマンドに置き換える。
	printArgs := writeScript(t, `printf '%s\n' "$@"`+"\n")
	c := &Compiler{UplatexCmd: printArgs, DvisvgmCmd: printArgs}
	ctx := context.Background()

	dviOutput, err := c.CompileDVI(ctx, ws)
	if err != nil {
		t.Fatalf("CompileDVI() エラー: %v", err)
	}
	svgOutput, err := c.ConvertSVG(ctx, ws)
	if err != nil {
		t.Fatalf("ConvertSVG() エラー: %v", err)
	}

	testCases := []struct {
		name   string
		output string
		want   []string
	}{
		{name: "CompileDVI", output: string(dviOutput), want: BuildDVIArgs()},
		{name: "ConvertSVG", output: svgOutput, want: BuildSVGArgs("")},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Split(strings.TrimSuffix(tc.output, "\n"), "\n")
			if !slices.Equal(got, tc.want) {
				t.Errorf("コマンドに渡った引数が一致しません: got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestCompiler_CommandEnv は、コマンドに渡る環境変数が TeX の実行に使うものに限られ、
// ファイルの読み込みを制限する openin_any=p を含むことをテストする。
func TestCompiler_CommandEnv(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	passed := map[string]string{
		"PATH":      os.Getenv("PATH"),
		"HOME":      t.TempDir(),
		"TMPDIR":    os.TempDir(),
		"TEXMFHOME": t.TempDir(),
	}
	for name, value := range passed {
		t.Setenv(name, value)
	}
	// 渡さないもの。秘密の値、読み込みの制限を緩める指定、TEXMF で始まらない TeX の指定。
	t.Setenv("API_KEY", "dummy-api-key")
	t.Setenv("OTHER_SECRET", "dummy-secret")
	t.Setenv("TEXINPUTS", t.TempDir())
	t.Setenv("TEXMFOUTPUT", "/")
	t.Setenv("TEXMF_OUTPUT_DIRECTORY", "/")
	t.Setenv("openin_any", "a")
	t.Setenv("openin_any_uplatex", "a")

	// 受け取った環境変数を出力するコマンドに置き換える。
	printEnv := writeScript(t, "env\n")
	c := &Compiler{UplatexCmd: printEnv, DvisvgmCmd: printEnv}
	ctx := context.Background()

	dviOutput, err := c.CompileDVI(ctx, ws)
	if err != nil {
		t.Fatalf("CompileDVI() エラー: %v", err)
	}
	svgOutput, err := c.ConvertSVG(ctx, ws)
	if err != nil {
		t.Fatalf("ConvertSVG() エラー: %v", err)
	}

	testCases := []struct {
		name   string
		output string
	}{
		{name: "CompileDVI", output: string(dviOutput)},
		{name: "ConvertSVG", output: svgOutput},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := make(map[string]string)
			for line := range strings.Lines(tc.output) {
				name, value, found := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
				if found {
					got[name] = value
				}
			}

			for name, want := range passed {
				if got[name] != want {
					t.Errorf("環境変数 %s が一致しません: got %q, want %q", name, got[name], want)
				}
			}
			if got["openin_any"] != "p" {
				t.Errorf("openin_any が一致しません: got %q, want %q", got["openin_any"], "p")
			}
			// sh が自分で加える名前。
			addedByShell := []string{"PWD", "OLDPWD", "SHLVL", "_"}
			for name := range got {
				_, isPassed := passed[name]
				// テストの実行環境に元からある TEXMF の指定は、渡す対象である。
				isOtherTexmf := strings.HasPrefix(name, "TEXMF") &&
					name != "TEXMFOUTPUT" && name != "TEXMF_OUTPUT_DIRECTORY"
				if !isPassed && !isOtherTexmf && name != "openin_any" && !slices.Contains(addedByShell, name) {
					t.Errorf("渡さない環境変数が子プロセスにあります: %s", name)
				}
			}
		})
	}
}

// TestCompiler_InvalidWorkspace は nil または無効なワークスペースでのエラーハンドリングをテストする。
func TestCompiler_InvalidWorkspace(t *testing.T) {
	c := NewCompiler()
	ctx := context.Background()

	if _, err := c.CompileDVI(ctx, nil); err == nil {
		t.Error("CompileDVI(nil) でエラーが発生しませんでした。")
	}

	if _, err := c.ConvertSVG(ctx, nil); err == nil {
		t.Error("ConvertSVG(nil) でエラーが発生しませんでした。")
	}

	emptyWS := &Workspace{Dir: ""}
	if _, err := c.CompileDVI(ctx, emptyWS); err == nil {
		t.Error("CompileDVI(emptyWS) でエラーが発生しませんでした。")
	}

	if _, err := c.ConvertSVG(ctx, emptyWS); err == nil {
		t.Error("ConvertSVG(emptyWS) でエラーが発生しませんでした。")
	}
}

// TestCompiler_Timeout はコンテキストのタイムアウトによるプロセス中断をテストする。
func TestCompiler_Timeout(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	// 存在しない、または即時終了しないコマンドとして sleep コマンドをモック指定
	c := &Compiler{
		UplatexCmd: "sleep",
		DvisvgmCmd: "sleep",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = c.CompileDVI(ctx, ws)
	elapsed := time.Since(start)

	if err == nil {
		t.Error("タイムアウト時にエラーが発生しませんでした。")
	}

	// タイムアウトにより概ね短時間で打ち切られていることを確認
	if elapsed > 2*time.Second {
		t.Errorf("タイムアウト処理に時間がかかりすぎています: %v", elapsed)
	}
}

// TestCompiler_MockExecution はモックコマンド(echo等)を用いた正常系レスポンス抽出をテストする。
func TestCompiler_MockExecution(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	// echo コマンドで SVG 出力を模擬
	c := &Compiler{
		UplatexCmd: "echo",
		DvisvgmCmd: "echo",
	}

	ctx := context.Background()
	svg, err := c.ConvertSVG(ctx, ws)
	if err != nil {
		t.Fatalf("ConvertSVG() エラー: %v", err)
	}

	if !strings.Contains(svg, "--stdout") {
		t.Errorf("モック echo の出力に期待される引数が含まれていません: %s", svg)
	}
}

// maxRetainedBytes は、コマンドの出力から呼び出し側に渡してよい量の上限の目安。
const maxRetainedBytes = 64 << 10

// writeScript は一時ディレクトリに実行できるシェルスクリプトを作り、そのパスを返す。
func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "command")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("スクリプトの作成に失敗しました: %v", err)
	}
	return path
}

// TestCompiler_CompileDVI_LargeOutput は uplatex の出力が大きい場合に、
// 保持する量を抑えたうえで、最初のエラー行と末尾が残ることをテストする。
func TestCompiler_CompileDVI_LargeOutput(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	c := &Compiler{UplatexCmd: writeScript(t, `echo '! First error.'
yes 'long message line' | head -c 4194304
echo
echo '! Emergency stop.'
exit 1
`)}

	output, err := c.CompileDVI(context.Background(), ws)
	if err == nil {
		t.Fatal("異常終了がエラーになりませんでした。")
	}
	if len(output) > maxRetainedBytes {
		t.Errorf("保持した出力が上限を超えています: len=%d, max=%d", len(output), maxRetainedBytes)
	}

	res := ParseLog(string(output))
	if res.Summary != "! First error." {
		t.Errorf("最初のエラー行が残っていません: got %q", res.Summary)
	}
	if !strings.HasSuffix(res.Tail, "! Emergency stop.") {
		t.Errorf("出力の末尾が残っていません: got %q", res.Tail)
	}
}

// TestCompiler_ConvertSVG_LargeStderr は dvisvgm の標準エラーが大きい場合に、
// エラー文言の長さを抑えたうえで、末尾が残ることをテストする。
func TestCompiler_ConvertSVG_LargeStderr(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	testCases := []struct {
		name string
		exit string
	}{
		{name: "異常終了", exit: "exit 1"},
		{name: "正常終了で出力が空", exit: "exit 0"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c := &Compiler{DvisvgmCmd: writeScript(t, `{
yes 'warning line' | head -c 4194304
echo
echo 'last stderr line'
} >&2
`+tc.exit+"\n")}

			_, err := c.ConvertSVG(context.Background(), ws)
			if err == nil {
				t.Fatal("変換の失敗がエラーになりませんでした。")
			}
			message := err.Error()
			if len(message) > maxRetainedBytes {
				t.Errorf("エラー文言が上限を超えています: len=%d, max=%d", len(message), maxRetainedBytes)
			}
			if !strings.Contains(message, "last stderr line") {
				t.Error("標準エラーの末尾が残っていません。")
			}
		})
	}
}

// descendantSleep は、子孫のプロセスが出力の管を握り続ける時間 (秒)。
const descendantSleep = "10"

// returnLimit は、コマンドの終了または取り消しから戻るまでの許容時間。
// descendantSleep より短く、子孫の終了を待った場合は超える。
const returnLimit = 5 * time.Second

// waitForPID は、スクリプトが path に書くプロセス ID を待って返す。
// テストの終了時には、そのプロセスを残さないように停止する。
func waitForPID(t *testing.T, path string) int {
	t.Helper()
	for deadline := time.Now().Add(returnLimit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		data, err := os.ReadFile(path)
		if err != nil || !strings.HasSuffix(string(data), "\n") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 0 {
			t.Fatalf("プロセス ID の読み取りに失敗しました: %q", data)
		}
		t.Cleanup(func() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		})
		return pid
	}
	t.Error("子孫のプロセス ID が書き出されませんでした。")
	return 0
}

// assertProcessGone は、プロセスが終了することを確かめる。
func assertProcessGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(returnLimit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
	}
	t.Errorf("子孫のプロセスが残っています: pid=%d", pid)
}

// TestCompiler_Cancel_KillsDescendants は、実行の取り消しでコマンドの子孫も停止し、
// 子孫が握る出力の管を待たずに戻ることをテストする。
func TestCompiler_Cancel_KillsDescendants(t *testing.T) {
	testCases := []struct {
		name string
		run  func(ctx context.Context, command string, ws *Workspace) error
	}{
		{name: "CompileDVI", run: func(ctx context.Context, command string, ws *Workspace) error {
			_, err := (&Compiler{UplatexCmd: command}).CompileDVI(ctx, ws)
			return err
		}},
		{name: "ConvertSVG", run: func(ctx context.Context, command string, ws *Workspace) error {
			_, err := (&Compiler{DvisvgmCmd: command}).ConvertSVG(ctx, ws)
			return err
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := NewWorkspace()
			if err != nil {
				t.Fatalf("NewWorkspace() エラー: %v", err)
			}
			defer func() {
				_ = ws.Cleanup()
			}()

			pidFile := filepath.Join(t.TempDir(), "pid")
			command := writeScript(t, "sleep "+descendantSleep+" &\necho $! > '"+pidFile+"'\nwait\n")

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- tc.run(ctx, command, ws)
			}()

			pid := waitForPID(t, pidFile)
			canceledAt := time.Now()
			cancel()
			if err := <-done; err == nil {
				t.Error("取り消した実行がエラーになりませんでした。")
			}
			if elapsed := time.Since(canceledAt); elapsed > returnLimit {
				t.Errorf("取り消しから戻るまでに時間がかかりすぎています: %v", elapsed)
			}
			assertProcessGone(t, pid)
		})
	}
}

// TestCompiler_LingeringDescendant_Success は、コマンドが正常に終了した後も子孫が出力の管を握る場合に、
// 子孫の終了を待たずに成功として出力を返し、子孫を停止することをテストする。
func TestCompiler_LingeringDescendant_Success(t *testing.T) {
	testCases := []struct {
		name string
		run  func(command string, ws *Workspace) (string, error)
	}{
		{name: "CompileDVI", run: func(command string, ws *Workspace) (string, error) {
			output, err := (&Compiler{UplatexCmd: command}).CompileDVI(context.Background(), ws)
			return string(output), err
		}},
		{name: "ConvertSVG", run: func(command string, ws *Workspace) (string, error) {
			return (&Compiler{DvisvgmCmd: command}).ConvertSVG(context.Background(), ws)
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := NewWorkspace()
			if err != nil {
				t.Fatalf("NewWorkspace() エラー: %v", err)
			}
			defer func() {
				_ = ws.Cleanup()
			}()

			pidFile := filepath.Join(t.TempDir(), "pid")
			command := writeScript(t, "sleep "+descendantSleep+" &\necho $! > '"+pidFile+"'\necho '<svg/>'\n")

			start := time.Now()
			output, err := tc.run(command, ws)
			if err != nil {
				t.Fatalf("正常終了がエラーになりました: %v", err)
			}
			if elapsed := time.Since(start); elapsed > returnLimit {
				t.Errorf("戻るまでに時間がかかりすぎています: %v", elapsed)
			}
			if output != "<svg/>\n" {
				t.Errorf("出力が一致しません: got %q", output)
			}
			assertProcessGone(t, waitForPID(t, pidFile))
		})
	}
}

// TestCompiler_LingeringDescendant_Failure は、コマンドが異常終了した後も子孫が出力の管を握る場合に、
// 子孫の終了を待たずに戻り、終了状態を持つエラーを返すことをテストする。
func TestCompiler_LingeringDescendant_Failure(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	pidFile := filepath.Join(t.TempDir(), "pid")
	command := writeScript(t, "sleep "+descendantSleep+" &\necho $! > '"+pidFile+"'\necho '! Emergency stop.'\nexit 1\n")

	start := time.Now()
	output, err := (&Compiler{UplatexCmd: command}).CompileDVI(context.Background(), ws)
	elapsed := time.Since(start)
	// 残る子孫は、waitForPID が登録する後始末で停止する。
	waitForPID(t, pidFile)

	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("終了状態を持つエラーではありません: %v", err)
	}
	if elapsed > returnLimit {
		t.Errorf("戻るまでに時間がかかりすぎています: %v", elapsed)
	}
	if string(output) != "! Emergency stop.\n" {
		t.Errorf("出力が一致しません: got %q", output)
	}
}

// TestKillProcessGroup_Empty は、グループにプロセスが残っていない場合に os.ErrProcessDone を返すことをテストする。
// os/exec は、cmd.Cancel がこの値を返した場合に、取り消しをコマンドのエラーに加えない。
func TestKillProcessGroup_Empty(t *testing.T) {
	cmd := newCommand(context.Background(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatalf("コマンドの実行に失敗しました: %v", err)
	}

	if err := killProcessGroup(cmd.Process.Pid); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("終了したグループへの停止の結果が一致しません: got %v, want %v", err, os.ErrProcessDone)
	}
}
