// Package testenv は test 配下のテストが共有する、実行環境の確認用の補助関数を提供する。
package testenv

import (
	"os"
	"os/exec"
	"testing"
)

// SkipWithoutTeX は、ホストに uplatex が無ければテストを飛ばす。
//
// テストのプロセス内でサーバーを立て、ホストの TeX を呼ぶテストで使う。
// SERVER_URL を参照しないテストは、外部のサーバーが指定されていてもホストの TeX を必要とする。
func SkipWithoutTeX(tb testing.TB) {
	tb.Helper()

	if _, err := exec.LookPath("uplatex"); err != nil {
		tb.Skipf("スキップ: ホストの uplatex を利用できないため (%v)。", err)
	}
}

// SkipWithoutTeXOrServer は、環境変数 SERVER_URL が未設定で、ホストに uplatex も無ければテストを飛ばす。
//
// SERVER_URL があれば外部のサーバーに接続し、無ければホストの TeX を使うテストで使う。
func SkipWithoutTeXOrServer(tb testing.TB) {
	tb.Helper()

	if os.Getenv("SERVER_URL") != "" {
		return
	}
	SkipWithoutTeX(tb)
}
