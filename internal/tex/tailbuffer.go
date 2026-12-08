package tex

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxRetainedOutputBytes は、コマンドの出力とログから保持する末尾のバイト数。
// [ParseLog] が 1 行として読める長さ ([bufio.MaxScanTokenSize]) より小さくする。
const maxRetainedOutputBytes = 32 << 10

// truncationMark は、前半を捨てた末尾の先頭に付ける目印。
// 行の途中で切れた内容が、エラー行に見えることも防ぐ。
const truncationMark = "..."

// tailBuffer は、書き込まれた内容の末尾と最初のエラー行だけを保持する [io.Writer]。
// 大きな出力を受けても、使うメモリは一定の量を超えない。
// エラー行の定義は isErrorLine にある。
// ゼロ値をそのまま使える。複数の goroutine から同時には使えない。
type tailBuffer struct {
	// tail は末尾の内容。詰め直しの回数を抑えるため、上限の 2 倍まで伸びる。
	tail []byte

	// total は書き込まれた総バイト数。
	total int64

	// line は走査中の行を、先頭の空白を除いて [MaxLogTailChars] バイトまで保持する。
	// エラー行にならないと分かった行は、それが分かる文字 (3 文字目まで) で打ち切る。
	line []byte

	// lineStart は走査中の行が始まる位置 (総バイト数の中の位置)。
	lineStart int64

	// firstError は最初のエラー行。まだ見つかっていなければ空。
	firstError []byte

	// firstErrorStart は最初のエラー行が始まる位置。
	firstErrorStart int64
}

// Write は p を取り込む。常に len(p) と nil を返す。
func (b *tailBuffer) Write(p []byte) (int, error) {
	b.scanFirstError(p)
	b.appendTail(p)
	b.total += int64(len(p))
	return len(p), nil
}

// Bytes は保持している内容を返す。
// 前半を捨てた場合は、末尾の前に目印を付ける。
// 最初のエラー行が末尾に残っていなければ、
// その行 ([MaxLogTailChars] バイト以内で、文字の境界まで) をさらに前に置く。
// 返すスライスは呼び出し側が保持してよい。
func (b *tailBuffer) Bytes() []byte {
	tail := b.tail[max(0, len(b.tail)-maxRetainedOutputBytes):]
	start := b.total - int64(len(tail))
	if start == 0 {
		return append([]byte(nil), tail...)
	}

	// 改行で終わらない最後の行がエラー行の場合もある。
	firstError, firstErrorStart := b.firstError, b.firstErrorStart
	if len(firstError) == 0 && isErrorLine(b.line) {
		firstError, firstErrorStart = b.line, b.lineStart
	}

	var out []byte
	// 末尾の先頭から始まる行は、目印が付くとエラー行と読めなくなるため、同じ位置も含める。
	if len(firstError) > 0 && firstErrorStart <= start {
		out = append(append(out, trimPartialRune(firstError)...), '\n')
	}
	return append(append(out, truncationMark...), tail...)
}

// scanFirstError は p を行ごとに走査し、最初のエラー行を控える。
func (b *tailBuffer) scanFirstError(p []byte) {
	for i := 0; i < len(p) && len(b.firstError) == 0; i++ {
		// 行頭の内容でエラー行にならないと分かる行は、改行まで読み飛ばす。
		// 次が改行の場合は、短い行が続くログで遅くならないように探索を省く。
		if p[i] != '\n' && len(b.line) > 0 && !canStartErrorLine(b.line) && utf8.FullRune(b.line) {
			next := bytes.IndexByte(p[i:], '\n')
			if next < 0 {
				return
			}
			i += next
		}

		switch c := p[i]; {
		case c == '\n':
			// 短い行が続くログで遅くならないように、呼び出しの前に行頭を確かめる。
			if len(b.line) > 0 && canStartErrorLine(b.line) && isErrorLine(b.line) {
				b.firstError = append([]byte(nil), b.line...)
				b.firstErrorStart = b.lineStart
			}
			b.line = b.line[:0]
			b.lineStart = b.total + int64(i) + 1
		case len(b.line) < MaxLogTailChars:
			b.line = append(b.line, c)
			// 先頭の空白は、1 文字がそろった時点で捨てる。
			// 空白の範囲は、[ParseLog] が使う `strings.TrimSpace` と同じ。
			if utf8.FullRune(b.line) {
				if r, _ := utf8.DecodeRune(b.line); unicode.IsSpace(r) {
					b.line = b.line[:0]
				}
			}
		}
	}
}

// appendTail は p を末尾に加え、上限を超える古い内容を捨てる。
func (b *tailBuffer) appendTail(p []byte) {
	if len(p) >= maxRetainedOutputBytes {
		b.tail = append(b.tail[:0], p[len(p)-maxRetainedOutputBytes:]...)
		return
	}
	if len(b.tail)+len(p) > 2*maxRetainedOutputBytes {
		keep := maxRetainedOutputBytes - len(p)
		b.tail = b.tail[:copy(b.tail, b.tail[len(b.tail)-keep:])]
	}
	b.tail = append(b.tail, p...)
}

// trimPartialRune は、切り詰めで line の末尾に残った文字の断片を除く。
func trimPartialRune(line []byte) []byte {
	for i := len(line) - 1; i >= 0 && i >= len(line)-utf8.UTFMax; i-- {
		if !utf8.RuneStart(line[i]) {
			continue
		}
		if !utf8.FullRune(line[i:]) {
			return line[:i]
		}
		break
	}
	return line
}

// fileLineErrorPattern は、uplatex の -file-line-error が出す
// 「ファイル名:行番号: 内容」の行に一致する。
// ファイル名は ./、../、/ のいずれかで始まり、拡張子を持つものに限る。
var fileLineErrorPattern = regexp.MustCompile(`^\.{0,2}/[^:]*\.[A-Za-z]+:[0-9]+: `)

// isErrorLine は、先頭の空白を除いた行がエラー行かを判定する。
// エラー行は、! で始まる行と、fileLineErrorPattern に一致する行を指す。
// [ParseLog] と `tailBuffer` が同じ行を残すように、判定はここにまとめる。
func isErrorLine[T string | []byte](line T) bool {
	if len(line) == 0 || !canStartErrorLine(line) {
		return false
	}
	// [ParseLog] は両端、`tailBuffer` は先頭の空白だけを除いて渡すため、末尾をそろえて照合する。
	return line[0] == '!' || fileLineErrorPattern.MatchString(strings.TrimRightFunc(string(line), unicode.IsSpace))
}

// canStartErrorLine は、line で始まる行がエラー行になりうるかを返す。
// line は空でない行頭の内容で、行の途中まででもよい。
// ドットで始まる行は、fileLineErrorPattern と同じく ./ か ../ に続きうるものに限る。
func canStartErrorLine[T string | []byte](line T) bool {
	switch line[0] {
	case '!', '/':
		return true
	case '.':
		slash := 1
		if len(line) > 1 && line[1] == '.' {
			slash = 2
		}
		return len(line) <= slash || line[slash] == '/'
	}
	return false
}
