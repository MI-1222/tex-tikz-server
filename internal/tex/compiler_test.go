package tex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
		return []string{"--no-fonts", "--fontmap=" + mapFileName, "--clipjoin", "--precision=2", "--stdout", "main.dvi"}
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
