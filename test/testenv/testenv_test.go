package testenv

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSkipHelpers は uplatex と SERVER_URL の有無ごとに、補助関数がテストを飛ばすかを検証する。
func TestSkipHelpers(t *testing.T) {
	const serverURL = "http://127.0.0.1:8080"

	tests := []struct {
		name      string
		skip      func(testing.TB)
		hasTeX    bool
		serverURL string
		want      bool
	}{
		{name: "SkipWithoutTeX/TeXなし_URLなし", skip: SkipWithoutTeX, want: true},
		{name: "SkipWithoutTeX/TeXなし_URLあり", skip: SkipWithoutTeX, serverURL: serverURL, want: true},
		{name: "SkipWithoutTeX/TeXあり_URLなし", skip: SkipWithoutTeX, hasTeX: true},
		{name: "SkipWithoutTeX/TeXあり_URLあり", skip: SkipWithoutTeX, hasTeX: true, serverURL: serverURL},
		{name: "SkipWithoutTeXOrServer/TeXなし_URLなし", skip: SkipWithoutTeXOrServer, want: true},
		{name: "SkipWithoutTeXOrServer/TeXなし_URLあり", skip: SkipWithoutTeXOrServer, serverURL: serverURL},
		{name: "SkipWithoutTeXOrServer/TeXあり_URLなし", skip: SkipWithoutTeXOrServer, hasTeX: true},
		{name: "SkipWithoutTeXOrServer/TeXあり_URLあり", skip: SkipWithoutTeXOrServer, hasTeX: true, serverURL: serverURL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// PATH を空のディレクトリに限り、ホストの TeX の有無に左右されないようにする。
			binDir := t.TempDir()
			if tt.hasTeX {
				// 存在の確認だけに使うため、中身は実行されない。
				if err := os.WriteFile(filepath.Join(binDir, "uplatex"), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatalf("偽の uplatex の作成に失敗しました: %v", err)
				}
			}
			t.Setenv("PATH", binDir)
			t.Setenv("SERVER_URL", tt.serverURL)

			// 飛ばす処理は呼び出したテストを終了させるため、子テストの中で呼んで結果を受け取る。
			var skipped bool
			t.Run("call", func(t *testing.T) {
				defer func() { skipped = t.Skipped() }()
				tt.skip(t)
			})

			if skipped != tt.want {
				t.Errorf("スキップの判定が不正です: 期待値=%t, 実際=%t", tt.want, skipped)
			}
		})
	}
}
