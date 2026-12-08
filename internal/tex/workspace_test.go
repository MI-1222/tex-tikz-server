package tex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestNewWorkspace は一時作業ディレクトリの作成と削除をテストする。
func TestNewWorkspace(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() の作成エラー: %v", err)
	}

	if ws.Dir == "" {
		t.Fatal("Workspace.Dir が空文字列である。")
	}

	// ディレクトリが存在することを確認
	info, err := os.Stat(ws.Dir)
	if err != nil {
		t.Fatalf("作成されたディレクトリにアクセスできない: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("%s はディレクトリではない。", ws.Dir)
	}

	// Cleanup を実行
	if err := ws.Cleanup(); err != nil {
		t.Fatalf("Cleanup() エラー: %v", err)
	}

	// ディレクトリが削除されたことを確認
	if _, err := os.Stat(ws.Dir); !os.IsNotExist(err) {
		t.Fatalf("Cleanup() 後もディレクトリが存在している: %s", ws.Dir)
	}
}

// TestWorkspace_WriteFile は一時ディレクトリへのファイル書き込みをテストする。
func TestWorkspace_WriteFile(t *testing.T) {
	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() の作成エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	content := []byte("\\documentclass{article}\n\\begin{document}\nHello\n\\end{document}")
	if err := ws.WriteFile("main.tex", content); err != nil {
		t.Fatalf("WriteFile() エラー: %v", err)
	}

	readData, err := os.ReadFile(filepath.Join(ws.Dir, "main.tex"))
	if err != nil {
		t.Fatalf("書き込んだファイルの読み取りエラー: %v", err)
	}
	if string(readData) != string(content) {
		t.Fatalf("期待される内容と異なる: got %s, want %s", string(readData), string(content))
	}
}

// TestWorkspace_PrepareFontmap はフォントマップおよびフォントファイルの配置をテストする。
func TestWorkspace_PrepareFontmap(t *testing.T) {
	// テスト用のダミーフォントディレクトリを作成
	dummyFontDir, err := os.MkdirTemp("", "test-fonts-*")
	if err != nil {
		t.Fatalf("ダミーフォントディレクトリの作成エラー: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(dummyFontDir)
	}()

	// ダミーファイル作成
	_ = os.WriteFile(filepath.Join(dummyFontDir, "fontmap.map"), []byte("dummy map"), 0600)
	_ = os.WriteFile(filepath.Join(dummyFontDir, "font.otf"), []byte("dummy otf"), 0600)
	_ = os.WriteFile(filepath.Join(dummyFontDir, "readme.txt"), []byte("ignore me"), 0600)

	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() の作成エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	if err := ws.PrepareFontmap(dummyFontDir); err != nil {
		t.Fatalf("PrepareFontmap() エラー: %v", err)
	}

	// fontmap.map と font.otf が配置されていることを確認
	if _, err := os.Stat(filepath.Join(ws.Dir, "fontmap.map")); err != nil {
		t.Errorf("fontmap.map が配置されていない: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.Dir, "font.otf")); err != nil {
		t.Errorf("font.otf が配置されていない: %v", err)
	}
	// txt ファイルはコピー/リンク対象外であることを確認
	if _, err := os.Stat(filepath.Join(ws.Dir, "readme.txt")); !os.IsNotExist(err) {
		t.Errorf("対象外の readme.txt が配置されている。")
	}
}

// TestWorkspace_PrepareFontmap_RelativeDir は、相対パスのフォントディレクトリを指定しても、
// 配置したファイルを一時作業ディレクトリから読めることをテストする。
func TestWorkspace_PrepareFontmap_RelativeDir(t *testing.T) {
	const fontDir = "fonts"
	files := map[string]string{
		"fontmap.map": "dummy map",
		"font.otf":    "dummy otf",
	}

	t.Chdir(t.TempDir())
	if err := os.Mkdir(fontDir, 0700); err != nil {
		t.Fatalf("ダミーフォントディレクトリの作成エラー: %v", err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(fontDir, name), []byte(content), 0600); err != nil {
			t.Fatalf("ダミーファイル %s の作成エラー: %v", name, err)
		}
	}

	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() の作成エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	if err := ws.PrepareFontmap(fontDir); err != nil {
		t.Fatalf("PrepareFontmap() エラー: %v", err)
	}

	// os.ReadFile はリンクをたどるため、リンク切れなら失敗する。
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(ws.Dir, name))
		if err != nil {
			t.Errorf("%s の読み取りに失敗: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s の内容が不一致: got %q, want %q", name, got, want)
		}
	}
}

// TestWorkspace_PrepareFontmap_DotDotAfterSymlink は、シンボリックリンクの後に .. が続く相対パスを、
// OS と同じ順序 (リンクをたどってから親へ戻る) で解決することをテストする。
func TestWorkspace_PrepareFontmap_DotDotAfterSymlink(t *testing.T) {
	tests := []struct {
		name    string
		workDir string // 一時ディレクトリを基準にした作業ディレクトリ。
		fontDir string
	}{
		{name: "作業ディレクトリがシンボリックリンク", workDir: "link", fontDir: "../fonts"},
		{name: "FONT_DIR の途中がシンボリックリンク", workDir: ".", fontDir: "link/../fonts"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// link は real/deep/cwd を指すため、link/.. は real/deep になる。
			// 直下の fonts は、.. を文字列として畳んだ場合に読まれる別のディレクトリ。
			base := t.TempDir()
			dirs := map[string]string{
				filepath.Join(base, "real", "deep", "fonts"): "expected",
				filepath.Join(base, "fonts"):                 "wrong",
			}
			names := []string{"fontmap.map", "font.otf"}
			for dir, content := range dirs {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatalf("ディレクトリの作成エラー: %v", err)
				}
				for _, name := range names {
					if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
						t.Fatalf("ダミーファイル %s の作成エラー: %v", name, err)
					}
				}
			}
			cwd := filepath.Join(base, "real", "deep", "cwd")
			if err := os.Mkdir(cwd, 0700); err != nil {
				t.Fatalf("ディレクトリの作成エラー: %v", err)
			}
			if err := os.Symlink(cwd, filepath.Join(base, "link")); err != nil {
				t.Fatalf("シンボリックリンクの作成エラー: %v", err)
			}
			// t.Chdir は環境変数 PWD も、リンクを含むままの絶対パスに設定する。
			t.Chdir(filepath.Join(base, tt.workDir))

			ws, err := NewWorkspace()
			if err != nil {
				t.Fatalf("NewWorkspace() の作成エラー: %v", err)
			}
			defer func() {
				_ = ws.Cleanup()
			}()

			if err := ws.PrepareFontmap(tt.fontDir); err != nil {
				t.Fatalf("PrepareFontmap() エラー: %v", err)
			}

			for _, name := range names {
				got, err := os.ReadFile(filepath.Join(ws.Dir, name))
				if err != nil {
					t.Errorf("%s の読み取りに失敗: %v", name, err)
					continue
				}
				if string(got) != "expected" {
					t.Errorf("%s の内容が不一致: got %q, want %q", name, got, "expected")
				}
			}
		})
	}
}

// TestWorkspace_PrepareFontmap_MissingRelativeDir は、存在しない相対パスを指定した場合に、
// 原因を判別できるエラーを返すことをテストする。
func TestWorkspace_PrepareFontmap_MissingRelativeDir(t *testing.T) {
	t.Chdir(t.TempDir())

	ws, err := NewWorkspace()
	if err != nil {
		t.Fatalf("NewWorkspace() の作成エラー: %v", err)
	}
	defer func() {
		_ = ws.Cleanup()
	}()

	if err := ws.PrepareFontmap("missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("PrepareFontmap() のエラーが不一致: got %v, want %v", err, fs.ErrNotExist)
	}
}
