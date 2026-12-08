package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

// TestServer_EnvironNotReadable は、起動したサーバーの環境変数を、
// 同じユーザーの別のプロセスが /proc から読めないことを確かめる。
//
// TeX のコマンドはサーバーと同じユーザーで動くため、読めると API_KEY が漏れる。
func TestServer_EnvironNotReadable(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("スキップ: root は読み取りの制限を受けない場合がある。")
	}

	// 保護の有無に関係なく読めない環境では結果に意味が無いため、通常のプロセスは読めることを先に確かめる。
	control := exec.Command("sleep", "60")
	if err := control.Start(); err != nil {
		t.Fatalf("対照のプロセスの起動に失敗: %v", err)
	}
	t.Cleanup(func() {
		_ = control.Process.Kill()
		_ = control.Wait()
	})
	if err := readEnviron(control.Process.Pid); err != nil {
		t.Fatalf("対照のプロセスの環境変数の読み取りに失敗: %v", err)
	}

	srv := startServer(t, hangingCommand, fakeDvisvgm)

	if err := readEnviron(srv.cmd.Process.Pid); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("サーバーの環境変数の読み取りが権限エラーでなく失敗: %v", err)
	}
}

// readEnviron は、pid のプロセスの環境変数を読み、読み取りのエラーを返す。
// 内容は秘密の値を含みうるため、返さない。
func readEnviron(pid int) error {
	_, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	return err
}
