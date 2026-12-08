//go:build !linux

package main

// setNonDumpable は、Linux 以外では何もしない。
// 対象の指定は Linux の機能で、Linux 以外は開発時の実行だけを想定する。
func setNonDumpable() error {
	return nil
}
