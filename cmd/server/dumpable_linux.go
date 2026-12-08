package main

import (
	"fmt"
	"syscall"
)

// setNonDumpable は、プロセスを非 dumpable にする。
//
// TeX のコマンドはサーバーと同じユーザーで動くため、
// そのままではサーバーの /proc/<PID>/environ から API_KEY を読める。
// 非 dumpable にすると、特権を持たないプロセスは environ や mem を読めなくなる。
// コアダンプも作られなくなる。
// この指定は execve で解除されるため、子プロセスには引き継がれない。
//
// 保護するのはこのプロセスだけである。init やシェルを介して起動すると、
// API_KEY を持つ親プロセスの環境変数は読めるままになるため、サーバーを直接起動する。
func setNonDumpable() error {
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_DUMPABLE) の実行に失敗: %w", errno)
	}
	return nil
}
