// Package tex は TeX / TikZ コンパイル処理およびテンプレート管理を提供するパッケージ。
package tex

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Workspace は TeX コンパイルを実行するための隔離された一時作業領域。
type Workspace struct {
	// Dir は作成された一時作業ディレクトリの絶対パス。
	Dir string
}

// NewWorkspace は新しいジョブ用の一時作業ディレクトリを作成して返却する。
func NewWorkspace() (*Workspace, error) {
	tempDir, err := os.MkdirTemp("", "tikz-job-*")
	if err != nil {
		return nil, fmt.Errorf("一時作業ディレクトリの作成に失敗した: %w", err)
	}
	return &Workspace{Dir: tempDir}, nil
}

// WriteFile は一時作業ディレクトリ内に指定されたファイル名とデータでファイルを書き込む。
func (w *Workspace) WriteFile(filename string, data []byte) error {
	filePath := filepath.Join(w.Dir, filename)
	if err := os.WriteFile(filePath, data, 0600); err != nil {
		return fmt.Errorf("ファイル %s の書き込みに失敗した: %w", filename, err)
	}
	return nil
}

// PrepareFontmap は、指定されたフォントディレクトリのフォントマップとフォントファイルを、
// 一時作業ディレクトリ内に複製する。
//
// リンクを置くと、TeX の \openout がリンク先をたどり、全ジョブが共有するファイルを書き換えられる。
// そのため、シンボリックリンクもハードリンクも使わない。
//
// fontDir が相対パスの場合は、プロセスの作業ディレクトリを基準に、OS と同じ順序で解決する。
// 空文字列の場合は何も配置しない。
func (w *Workspace) PrepareFontmap(fontDir string) error {
	if fontDir == "" {
		return nil
	}

	fontDir, err := resolveFontDir(fontDir)
	if err != nil {
		return err
	}

	mapSrc := filepath.Join(fontDir, "fontmap.map")
	if _, err := os.Stat(mapSrc); err == nil {
		mapDst := filepath.Join(w.Dir, "fontmap.map")
		if err := copyFile(mapSrc, mapDst); err != nil {
			return fmt.Errorf("フォントマップの配置に失敗した: %w", err)
		}
	}

	// フォントファイル (.otf, .ttf, .ttc) の複製。
	entries, err := os.ReadDir(fontDir)
	if err != nil {
		return fmt.Errorf("フォントディレクトリの読み取りに失敗した: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext == ".otf" || ext == ".ttf" || ext == ".ttc" {
			src := filepath.Join(fontDir, entry.Name())
			dst := filepath.Join(w.Dir, entry.Name())
			if err := copyFile(src, dst); err != nil {
				return fmt.Errorf("フォントファイル %s の配置に失敗した: %w", entry.Name(), err)
			}
		}
	}

	return nil
}

// resolveFontDir は相対パスのフォントディレクトリを絶対パスにする。絶対パスはそのまま返す。
//
// filepath.Abs と filepath.Join は .. を文字列として畳むため、シンボリックリンクを経由すると、
// 別のディレクトリを指す。そこで、連結した結果をそのまま filepath.EvalSymlinks で解決する。
// 相対パスのディレクトリが存在しない場合はエラーを返す。
func resolveFontDir(fontDir string) (string, error) {
	if filepath.IsAbs(fontDir) {
		return fontDir, nil
	}

	workDir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("作業ディレクトリの取得に失敗した: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(workDir + string(filepath.Separator) + fontDir)
	if err != nil {
		return "", fmt.Errorf("フォントディレクトリ %s の解決に失敗した: %w", fontDir, err)
	}
	return resolved, nil
}

// Cleanup は一時作業ディレクトリとその配下の全ファイルを削除する。
func (w *Workspace) Cleanup() error {
	if w.Dir == "" {
		return nil
	}
	if err := os.RemoveAll(w.Dir); err != nil {
		return fmt.Errorf("一時作業ディレクトリの削除に失敗した (%s): %w", w.Dir, err)
	}
	return nil
}

// copyFile は src の内容を、新しいファイル dst に複製する。
// src がシンボリックリンクの場合は、リンク先の内容を複製する。
// dst がすでに存在する場合は、上書きせずにエラーを返す。
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		_ = in.Close()
	}()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}()

	_, err = io.Copy(out, in)
	return err
}
