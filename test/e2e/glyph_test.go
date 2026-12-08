package e2e

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// glyphDefPattern は ID を持つ path (字形の定義) に一致する。
	glyphDefPattern = regexp.MustCompile(`<path\b[^>]*?\sid=['"]([^'"]+)['"]`)

	// glyphUsePattern は字形を配置する use に一致する。
	glyphUsePattern = regexp.MustCompile(`<use\b[^>]*?\sxlink:href=['"]#([^'"]+)['"]`)
)

// findMissingGlyphs は、dvisvgm の --no-fonts が出力した SVG から、欠けた字形を探す。
//
// unresolved は use が参照しているのに定義の無い ID (出現順で重複なし)、
// missing は text の文字のうち、定義された字形を配置する use が無いもの。
// フォントを読めない場合も描画は成功し、use だけが残るため、use の有無や数では欠けを検出できない。
//
// 字形の ID は「g<書体の番号>-<文字のコードポイント>」の形を前提とする。
func findMissingGlyphs(svg, text string) (unresolved []string, missing string) {
	defined := make(map[string]bool)
	for _, m := range glyphDefPattern.FindAllStringSubmatch(svg, -1) {
		defined[m[1]] = true
	}

	var drawn []string
	for _, m := range glyphUsePattern.FindAllStringSubmatch(svg, -1) {
		switch id := m[1]; {
		case defined[id]:
			drawn = append(drawn, id)
		case !slices.Contains(unresolved, id):
			unresolved = append(unresolved, id)
		}
	}

	var absent strings.Builder
	for _, r := range text {
		suffix := fmt.Sprintf("-%d", r)
		if !slices.ContainsFunc(drawn, func(id string) bool { return strings.HasSuffix(id, suffix) }) {
			absent.WriteRune(r)
		}
	}
	return unresolved, absent.String()
}

// TestFindMissingGlyphs は、字形の欠けた SVG を検出できることを検証する。
// 入力は dvisvgm の --no-fonts の出力を縮めたもので、字形の ID の末尾は文字のコードポイント (10 進数)。
// 「明」は 26126、「朝」は 26397。
func TestFindMissingGlyphs(t *testing.T) {
	const (
		defMei  = `<path id='g1-26126' d='M1 1Z'/>`
		defAsa  = `<path id='g1-26397' d='M2 2Z'/>`
		useMei  = `<use x='0' y='0' xlink:href='#g1-26126'/>`
		useAsa  = `<use x='9' y='0' xlink:href='#g1-26397'/>`
		useMei2 = `<use x='0' y='9' xlink:href='#g2-26126'/>`
		outline = `<path d='M0 0H9' stroke='#000'/>`
	)

	tests := []struct {
		name           string
		svg            string
		wantUnresolved []string
		wantMissing    string
	}{
		{name: "全文字の字形あり", svg: defMei + defAsa + useMei + useAsa},
		{name: "定義が参照より後", svg: useMei + useAsa + defMei + defAsa},
		{name: "参照のみで定義なし", svg: outline + useMei + useAsa, wantUnresolved: []string{"g1-26126", "g1-26397"}, wantMissing: "明朝"},
		{name: "一部の文字の参照なし", svg: defMei + useMei, wantMissing: "朝"},
		{name: "定義のみで参照なし", svg: defMei + defAsa, wantMissing: "明朝"},
		{name: "定義の無い同じ字形を繰り返し参照", svg: useMei + useMei + defAsa + useAsa, wantUnresolved: []string{"g1-26126"}, wantMissing: "明"},
		{name: "別の書体の字形だけ欠落", svg: defMei + defAsa + useMei + useAsa + useMei2, wantUnresolved: []string{"g2-26126"}},
		{name: "図形のパスのみ", svg: outline, wantMissing: "明朝"},
		{name: "コードポイントの末尾だけが一致", svg: `<path id='g1-126126' d='M1 1Z'/><use xlink:href='#g1-126126'/>` + defAsa + useAsa, wantMissing: "明"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unresolved, missing := findMissingGlyphs(tt.svg, "明朝")

			if !slices.Equal(unresolved, tt.wantUnresolved) {
				t.Errorf("定義の無い参照の検出に失敗。期待値=%v, 実際=%v", tt.wantUnresolved, unresolved)
			}
			if missing != tt.wantMissing {
				t.Errorf("字形の無い文字の検出に失敗。期待値=%q, 実際=%q", tt.wantMissing, missing)
			}
		})
	}
}
