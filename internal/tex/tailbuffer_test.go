package tex

import (
	"fmt"
	"strings"
	"testing"
)

// TestTailBuffer は保持する内容を、上限の前後とエラー行の位置ごとにテストする。
// 書き込みの区切り方が変わっても、結果が変わらないことも確かめる。
func TestTailBuffer(t *testing.T) {
	const limit = maxRetainedOutputBytes

	// filler は長さ n の、改行で終わるエラー行を含まない内容を返す。
	filler := func(n int) string {
		return strings.Repeat("x", n-1) + "\n"
	}
	last := func(s string) string {
		return s[len(s)-limit:]
	}
	// numbered は長さ n の、位置ごとに内容が異なりエラー行を含まない内容を返す。
	numbered := func(n int) string {
		var b strings.Builder
		for i := 0; b.Len() < n; i++ {
			fmt.Fprintf(&b, "line %d\n", i)
		}
		return b.String()[:n]
	}
	errorLine := "! First error.\n"
	fileLineError := "./main.tex:17: Undefined control sequence.\n"
	longErrorLine := "!" + strings.Repeat("e", MaxLogTailChars+100)

	// windowStartsAtError は、末尾の先頭がちょうど最初のエラー行になる内容。
	windowStartsAtError := filler(100) + errorLine + filler(limit-len(errorLine))
	// cutBeforeMark は、行の途中の ! が末尾の先頭になる内容。
	cutBeforeMark := strings.Repeat("a", 100) + "!" + filler(limit-1)
	inTail := filler(limit) + errorLine + "end\n"
	// startsAfterWindow は、最初のエラー行が末尾の先頭の 1 バイト後ろから始まる内容。
	startsAfterWindow := filler(100) + errorLine + filler(limit-len(errorLine)-1)
	unterminatedInTail := filler(limit) + "! Last error."

	testCases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "空", input: "", want: ""},
		{name: "上限より小さい", input: errorLine + "end", want: errorLine + "end"},
		{name: "上限ちょうど", input: filler(limit), want: filler(limit)},
		{
			name:  "上限を1バイト超える",
			input: filler(limit + 1),
			want:  "..." + last(filler(limit+1)),
		},
		{
			name:  "上限の2倍を1バイト超える",
			input: numbered(2*limit + 1),
			want:  "..." + last(numbered(2*limit+1)),
		},
		{
			name:  "上限の数倍",
			input: numbered(5*limit + 123),
			want:  "..." + last(numbered(5*limit+123)),
		},
		{
			name:  "最初のエラー行が末尾の外",
			input: errorLine + "! Second error.\n" + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "最初のエラー行が末尾の中",
			input: inTail,
			want:  "..." + last(inTail),
		},
		{
			name:  "最初のエラー行が末尾の先頭",
			input: windowStartsAtError,
			want:  errorLine + "..." + last(windowStartsAtError),
		},
		{
			name:  "先頭でない最初のエラー行が末尾の外",
			input: filler(100) + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "最初のエラー行が末尾の先頭の1バイト後ろ",
			input: startsAfterWindow,
			want:  "..." + last(startsAfterWindow),
		},
		{
			name:  "改行の無いエラー行が末尾の中",
			input: unterminatedInTail,
			want:  "..." + last(unterminatedInTail),
		},
		{
			name:  "CRで始まるエラー行",
			input: "\r" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "改ページと垂直タブで始まるエラー行",
			input: "\f\v" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "全角空白などで始まるエラー行",
			input: "\u3000\u00a0\u0085" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "長いエラー行は文字の境界で切り詰める",
			input: "!" + strings.Repeat("あ", 700) + "\n" + filler(limit),
			want:  "!" + strings.Repeat("あ", 666) + "\n..." + filler(limit),
		},
		{
			name:  "行の途中の!は読み飛ばし、次のエラー行を残す",
			input: "abc ! not an error\n" + "あ! not an error\n" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "行の途中の!だけならエラー行なし",
			input: "abc ! not an error\n" + filler(limit),
			want:  "..." + filler(limit),
		},
		{
			name:  "文字の断片だけの行の次のエラー行",
			input: "\xe3\n" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "不正なUTF-8で始まる行の次のエラー行",
			input: "\xff! not an error\n" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "空白で始まるエラー行",
			input: " \t" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
		{
			name:  "CRLFのエラー行",
			input: "! First error.\r\n" + filler(limit),
			want:  "! First error.\r\n..." + filler(limit),
		},
		{
			name:  "長いエラー行は切り詰める",
			input: longErrorLine + "\n" + filler(limit),
			want:  longErrorLine[:MaxLogTailChars] + "\n..." + filler(limit),
		},
		{
			name:  "改行の無い長いエラー行",
			input: "!" + strings.Repeat("e", limit),
			want:  "!" + strings.Repeat("e", MaxLogTailChars-1) + "\n..." + strings.Repeat("e", limit),
		},
		{
			name:  "行の途中で切れた!はエラー行にしない",
			input: cutBeforeMark,
			want:  "..." + last(cutBeforeMark),
		},
		{
			name:  "ファイル名と行番号のエラー行が末尾の外",
			input: filler(100) + fileLineError + errorLine + filler(limit),
			want:  fileLineError + "..." + filler(limit),
		},
		{
			name:  "改行の無いファイル名と行番号のエラー行",
			input: fileLineError[:len(fileLineError)-1] + strings.Repeat("e", limit),
			want: fileLineError[:len(fileLineError)-1] + strings.Repeat("e", MaxLogTailChars-len(fileLineError)+1) +
				"\n..." + strings.Repeat("e", limit),
		},
		{
			name:  "ドットとスラッシュで始まるエラーでない行は残さない",
			input: ".\\glue 1.0\n" + "/usr/share/a.sty\n" + errorLine + filler(limit),
			want:  errorLine + "..." + filler(limit),
		},
	}

	chunkSizes := []int{1, 7, 4096, limit - 1, limit, 1 << 20}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, size := range chunkSizes {
				var buf tailBuffer
				for rest := tc.input; len(rest) > 0; {
					n := min(size, len(rest))
					written, err := buf.Write([]byte(rest[:n]))
					if written != n || err != nil {
						t.Fatalf("Write() = (%d, %v), want (%d, nil)", written, err, n)
					}
					rest = rest[n:]
				}

				if got := string(buf.Bytes()); got != tc.want {
					t.Fatalf("区切り %d で内容が異なります: len=%d, want len=%d, 先頭=%.40q, want 先頭=%.40q",
						size, len(got), len(tc.want), got, tc.want)
				}
				if len(buf.tail) > 2*limit || len(buf.line) > MaxLogTailChars {
					t.Fatalf("内部の保持量が上限を超えています: tail=%d, line=%d", len(buf.tail), len(buf.line))
				}
			}
		})
	}
}

// TestParseLog_TruncatedLongLine は改行の無い長い出力を切り詰めた内容から、
// 末尾の抜粋が取れることをテストする。
func TestParseLog_TruncatedLongLine(t *testing.T) {
	var buf tailBuffer
	_, _ = buf.Write([]byte(strings.Repeat("x", 4*maxRetainedOutputBytes) + "end of line"))

	res := ParseLog(string(buf.Bytes()))
	if !strings.HasSuffix(res.Tail, "end of line") {
		t.Errorf("長い行の末尾が取れていません: len=%d", len(res.Tail))
	}
	if len(res.Tail) > MaxLogTailChars {
		t.Errorf("Tail の長さが上限を超えています: len=%d", len(res.Tail))
	}
}

// TestParseLog_TrailingSpaceInTruncatedLog は「ファイル名:行番号: 」で終わる内容の無い行が、
// 後続のエラー行を押し出さないことをテストする。
// [ParseLog] と tailBuffer で、行末の空白の扱いによる判定の差が出ないことの確認。
func TestParseLog_TrailingSpaceInTruncatedLog(t *testing.T) {
	const errorLine = "./main.tex:17: Undefined control sequence."

	var buf tailBuffer
	_, _ = buf.Write([]byte("./main.tex:1: \n" + errorLine + "\n" +
		strings.Repeat("x\n", maxRetainedOutputBytes)))

	res := ParseLog(string(buf.Bytes()))
	if res.Summary != errorLine {
		t.Errorf("後続のエラー行が取れていません: got %q", res.Summary)
	}
}

// TestTailBuffer_SkipNonErrorLine はエラー行でないと分かった行を、
// それが分かる文字の後は取り込まないことをテストする。
func TestTailBuffer_SkipNonErrorLine(t *testing.T) {
	testCases := []struct {
		name   string
		writes []string
		want   string
	}{
		{name: "エラー行でない行", writes: []string{"abc def"}, want: "a"},
		{name: "多バイト文字で始まる行", writes: []string{"  あいう"}, want: "あ"},
		{name: "書き込みをまたぐ行", writes: []string{"ab", "cd"}, want: "a"},
		{name: "前の行の後の行", writes: []string{"abc\ndef"}, want: "d"},
		{name: "エラー行は取り込む", writes: []string{"! ab", "cd"}, want: "! abcd"},
		{name: "パスでないドットの行", writes: []string{".\\glue 1.0"}, want: ".\\"},
		{name: "パスでない2つのドットの行", writes: []string{".", ".\\kern 1.0"}, want: "..\\"},
		{name: "3つのドットの行", writes: []string{".../a"}, want: "..."},
		{name: "相対パスの行は取り込む", writes: []string{".", "./a"}, want: "../a"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var buf tailBuffer
			for _, w := range tc.writes {
				_, _ = buf.Write([]byte(w))
			}
			if got := string(buf.line); got != tc.want {
				t.Errorf("取り込んだ行が異なります: got %q, want %q", got, tc.want)
			}
		})
	}
}

// BenchmarkTailBuffer_NoErrorLine はエラー行の無いログを取り込む速さを、行の長さごとに測る。
// 最初のエラー行が見つかるまで走査が続くため、エラー行の無いログを使う。
// 読み飛ばしは行が長いほど効くので、短い行でも測る。
func BenchmarkTailBuffer_NoErrorLine(b *testing.B) {
	testCases := []struct {
		name string
		line string
	}{
		{name: "長い行", line: strings.Repeat("x", 79) + "\n"},
		{name: "短い行", line: "a\n"},
		// ドットで始まる行は読み飛ばさずに取り込む。TeX のボックスの出力が当てはまる。
		{name: "ドットで始まる行", line: ".\\glue 3.33333 plus 1.66666 minus 1.11111\n"},
	}

	// 外部コマンドの出力とファイルの読み込みは、最大 32 KiB ずつ書き込まれる。
	const chunkSize, chunks = 32 << 10, 256

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			chunk := []byte(strings.Repeat(tc.line, chunkSize/len(tc.line)+1))[:chunkSize]
			b.SetBytes(chunkSize * chunks)
			for b.Loop() {
				var buf tailBuffer
				for range chunks {
					_, _ = buf.Write(chunk)
				}
			}
		})
	}
}
