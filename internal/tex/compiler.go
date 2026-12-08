// Package tex は TeX / TikZ コンパイル処理およびテンプレート管理を提供するパッケージ。
package tex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// pipeWaitDelay は、コマンドの終了または取り消しの後に、出力の管が閉じるのを待つ時間。
// 過ぎた場合は、管を握る子孫のプロセスが残っていても、管を閉じて戻る。
const pipeWaitDelay = time.Second

// Compiler は uplatex および dvisvgm 外部コマンドを実行して
// TikZ コードを SVG に変換するラッパー構造体。
type Compiler struct {
	// UplatexCmd は uplatex コマンドのパス(デフォルト: "uplatex")。
	UplatexCmd string

	// DvisvgmCmd は dvisvgm コマンドのパス(デフォルト: "dvisvgm")。
	DvisvgmCmd string
}

// NewCompiler は新しい Compiler インスタンスを生成する。
func NewCompiler() *Compiler {
	return &Compiler{
		UplatexCmd: "uplatex",
		DvisvgmCmd: "dvisvgm",
	}
}

// CompileDVI はワークスペース内の main.tex に対し uplatex を実行して main.dvi を生成する。
// 安全のため -no-shell-escape を強制し、非対話モード (-interaction=nonstopmode) で実行する。
// 環境変数は childEnv で絞る。
//
// 返すのは標準出力と標準エラーをまとめた内容で、失敗した場合も返す。
// 大きな出力は末尾だけを保持し、最初の ! 行が末尾に残らない場合はその行を前に置く。
//
// ctx が終了した場合は、uplatex とその子孫のプロセスを停止する。
func (c *Compiler) CompileDVI(ctx context.Context, ws *Workspace) ([]byte, error) {
	if ws == nil || ws.Dir == "" {
		return nil, fmt.Errorf("無効なワークスペースが指定されました。")
	}

	cmdName := c.UplatexCmd
	if cmdName == "" {
		cmdName = "uplatex"
	}

	cmd := newCommand(ctx, cmdName, BuildDVIArgs()...)
	cmd.Dir = ws.Dir

	var outputBuf tailBuffer
	cmd.Stdout = &outputBuf
	cmd.Stderr = &outputBuf

	err := runCommand(cmd)
	output := outputBuf.Bytes()

	if err != nil {
		return output, fmt.Errorf("uplatex 実行エラー: %w", err)
	}

	return output, nil
}

// ConvertSVG はワークスペース内の main.dvi に対し、
// dvisvgm を実行し、SVG 文字列を生成して返却する。
// --fontmap=fontmap.map を適用し、--stdout で標準出力から SVG XML を取得する。
// 失敗した場合のエラーには、標準エラーを含める。大きな場合は末尾だけになる。
// ctx が終了した場合は、dvisvgm とその子孫のプロセスを停止する。
func (c *Compiler) ConvertSVG(ctx context.Context, ws *Workspace) (string, error) {
	if ws == nil || ws.Dir == "" {
		return "", fmt.Errorf("無効なワークスペースが指定されました。")
	}

	cmdName := c.DvisvgmCmd
	if cmdName == "" {
		cmdName = "dvisvgm"
	}

	cmd := newCommand(ctx, cmdName, BuildSVGArgs("")...)
	cmd.Dir = ws.Dir

	var stdoutBuf bytes.Buffer
	var stderrBuf tailBuffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	if err := runCommand(cmd); err != nil {
		return "", fmt.Errorf("dvisvgm 実行エラー: %w (stderr: %s)", err, stderrBuf.Bytes())
	}

	svgData := stdoutBuf.String()
	if svgData == "" {
		return "", fmt.Errorf("dvisvgm からの出力が空です (stderr: %s)", stderrBuf.Bytes())
	}

	return svgData, nil
}

// newCommand は、専用のプロセスグループで動くコマンドを作る。
// 環境変数は、サーバーの環境変数を childEnv で絞ったものを渡す。
// ctx が終了した場合は、子孫を含むグループ全体を停止する。
func newCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = childEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return killProcessGroup(cmd.Process.Pid)
	}
	cmd.WaitDelay = pipeWaitDelay
	return cmd
}

// childEnv は、"名前=値" の並び environ から、子プロセスに渡す環境変数を作る。
//
// 子プロセスに API_KEY などの秘密を引き継がないため、
// PATH、HOME、TMPDIR と、名前が TEXMF で始まるものだけを残す。
// TEXMFOUTPUT は、指すディレクトリの下を絶対パスで読めるようになるため除く。
// TEXMF_OUTPUT_DIRECTORY もこのサーバーでは使わず、TeX の版によっては同じ働きをするため除く。
//
// openin_any=p を加え、絶対パス、親ディレクトリ、ドットで始まる名前を直接書いた読み込みを拒否させる。
// これは補助的な制限で、任意のファイルの読み込みを防ぐ境界ではない。
func childEnv(environ []string) []string {
	env := []string{"openin_any=p"}
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		switch {
		case name == "TEXMFOUTPUT", name == "TEXMF_OUTPUT_DIRECTORY":
		case name == "PATH", name == "HOME", name == "TMPDIR", strings.HasPrefix(name, "TEXMF"):
			env = append(env, entry)
		}
	}
	return env
}

// runCommand は、newCommand で作ったコマンドを実行する。
//
// コマンドが正常に終了した後も子孫が出力の管を握っていた場合は、
// 残った子孫を停止し、成功とする。
func runCommand(cmd *exec.Cmd) error {
	err := cmd.Run()
	// ErrWaitDelay が返るのは、コマンド自体に失敗が無い場合だけである。
	if errors.Is(err, exec.ErrWaitDelay) {
		// 成功の扱いは変えないため、停止の失敗は無視する。
		_ = killProcessGroup(cmd.Process.Pid)
		return nil
	}
	return err
}

// killProcessGroup は、pid を ID とするプロセスグループ全体に SIGKILL を送る。
// グループにプロセスが残っていない場合は os.ErrProcessDone を返す。
func killProcessGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// BuildDVIArgs は CompileDVI が uplatex に渡す引数を返す。
// 利用者の入力から外部コマンドを実行させないため、-no-shell-escape を必ず含める。
func BuildDVIArgs() []string {
	return []string{
		"-interaction=nonstopmode",
		"-no-shell-escape",
		"-file-line-error",
		"main.tex",
	}
}

// BuildSVGArgs は ConvertSVG が dvisvgm に渡す引数を返す。
// mapFileName が空の場合は、ワークスペースに置く fontmap.map を指定する。
//
// 利用者の入力の PostScript を実行させないため、--no-specials=ps を必ず含める。
// PostScript の special はコマンドの実行やファイルの読み書きができ、uplatex の -no-shell-escape は及ばない。
// この指定により、PostScript の special に頼る描画は SVG に反映されない。
func BuildSVGArgs(mapFileName string) []string {
	if mapFileName == "" {
		mapFileName = "fontmap.map"
	}
	return []string{
		"--no-specials=ps",
		"--no-fonts",
		"--fontmap=" + mapFileName,
		"--clipjoin",
		"--precision=2",
		"--stdout",
		"main.dvi",
	}
}
