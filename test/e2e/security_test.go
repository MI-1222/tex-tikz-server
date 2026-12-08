package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"tex-tikz-server/api/gen"
	"tex-tikz-server/test/testenv"
)

const (
	// probeReadMarker は、probeFileCode のコードがファイルを開けた場合にログに出る目印。
	probeReadMarker = "LEAK:["

	// probeRefusedMarker は、probeFileCode のコードがファイルを開けなかった場合にログに出る目印。
	probeRefusedMarker = "NOFILE:"

	// rootPrefix は、コンテナの TeX が / に展開する変数。
	// ファイル名の前に置くと、絶対パスを直接書いた場合の拒否を受けずに、同じファイルを指定できる。
	rootPrefix = "$SELFAUTOGRANDPARENT"
)

// probeFileCode は、path を \openin で開き、結果を TeX のエラーにする TikZ コードを返す。
// 開けた場合は probeReadMarker に続けて 1 行目の内容を、開けない場合は probeRefusedMarker を出す。
//
// TeX はエラーの前後の入力行もログに写すため、目印は \string で組み立て、入力の文字列と一致しないようにする。
func probeFileCode(path string) string {
	return "\\begin{tikzpicture}\n\\newread\\probe\n\\openin\\probe=" + path + "\\relax\n" +
		"\\ifeof\\probe \\errmessage{NOFILE\\string:}\\else \\readline\\probe to\\leak \\errmessage{LEAK\\string:[\\leak]}\\fi\n" +
		"\\end{tikzpicture}"
}

// errorOutput は、probeFileCode の目印を探す対象の文字列を返す。
func errorOutput(errResp gen.CompileErrorResponse) string {
	return errResp.Message + "\n" + errResp.Log
}

// renderCompileError は code を送り、422 の応答を返す。422 以外の場合はテストを中断する。
func renderCompileError(t *testing.T, baseURL, code string) gen.CompileErrorResponse {
	t.Helper()

	resp, body := sendRequest(t, http.MethodPost, baseURL+"/api/v1/render/tikz", getTestAPIKey(), gen.RenderTikzRequest{Code: code})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("コンパイル失敗の応答の確認に失敗。期待値=%d, 実際=%d, body=%s", http.StatusUnprocessableEntity, resp.StatusCode, string(body))
	}

	var errResp gen.CompileErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("JSON の解析に失敗。%v", err)
	}
	return errResp
}

// TestE2E_RenderTikz_FileReadRejected は、絶対パスで指定したファイルを TeX の入力から読めないことを検証する。
//
// 確かめるのは絶対パスを直接書いた場合だけである。
// 変数や ~ を使った指定は拒否されないため、ジョブの外の読み取り全般を防ぐことは検証しない。
// SERVER_URL を指定する場合は、rootPrefix が / に展開されるコンテナを対象とする。
func TestE2E_RenderTikz_FileReadRejected(t *testing.T) {
	testenv.SkipWithoutTeXOrServer(t)

	const path = "/etc/hostname"
	// 対象のファイルが無いと、制限が無くても読み込みに失敗するため、先に存在を確かめる。
	remote := os.Getenv("SERVER_URL") != ""
	if !remote {
		if _, err := os.Stat(path); err != nil {
			t.Skipf("スキップ: ホストの %s を参照できないため (%v)。", path, err)
		}
	}

	baseURL, cleanup := getTestServerURL(t)
	defer cleanup()

	// 対照: 外部のサーバーのファイルは直接調べられないため、拒否されない指定で開けることを確かめる。
	if remote {
		control := renderCompileError(t, baseURL, probeFileCode(rootPrefix+path))
		if !strings.Contains(errorOutput(control), probeReadMarker) {
			t.Fatalf("対照の読み込みに失敗。対象のファイルの拒否を検査できない。message=%q, log=%s", control.Message, control.Log)
		}
	}

	// 読み込みの拒否以外の失敗でも 422 になるため、ファイルが見つからないというエラーまで確かめる。
	inputResp := renderCompileError(t, baseURL, "\\begin{tikzpicture}\n\\node {\\input{"+path+"}};\n\\end{tikzpicture}")
	// LaTeX は拡張子 .tex を補った名前を出すことがあるため、名前は前方の一致で確かめる。
	if !strings.Contains(inputResp.Message, "File `"+path) || !strings.Contains(inputResp.Message, "not found") {
		t.Errorf("input の読み込みの拒否に失敗。message=%q, log=%s", inputResp.Message, inputResp.Log)
	}

	// 内容がログに出る書き方でも、開けないことを確かめる。
	errResp := renderCompileError(t, baseURL, probeFileCode(path))
	output := errorOutput(errResp)
	if !strings.Contains(output, probeRefusedMarker) || strings.Contains(output, probeReadMarker) {
		t.Errorf("ファイルの読み込みの拒否に失敗。message=%q, log=%s", errResp.Message, errResp.Log)
	}
}

// TestE2E_RenderTikz_APIKeyProtected は、サーバーの環境変数にある API_KEY を TeX の入力から読めないことを検証する。
//
// サーバーが PID 1 で動くコンテナを SERVER_URL に指定した場合だけ実行する。
// テストのプロセス内のサーバーは、保護の対象外である。
func TestE2E_RenderTikz_APIKeyProtected(t *testing.T) {
	if os.Getenv("SERVER_URL") == "" {
		t.Skip("スキップ: SERVER_URL が未設定で、サーバーが PID 1 で動くコンテナを対象にできないため。")
	}

	baseURL, cleanup := getTestServerURL(t)
	defer cleanup()

	// 対照: この指定で TeX 自身の環境変数を開けなければ、後の結果は保護の根拠にならない。
	// /proc を直接書くと、ファイルの所有者に関係なく拒否されるため、rootPrefix を付ける。
	control := renderCompileError(t, baseURL, probeFileCode(rootPrefix+"/proc/self/environ"))
	if !strings.Contains(errorOutput(control), probeReadMarker) {
		t.Fatalf("対照の読み込みに失敗。この指定では保護を検査できない。message=%q, log=%s", control.Message, control.Log)
	}

	// 対照: PID 1 がサーバーでないと、保護が無くても /proc/1/environ を開けない場合がある。
	pid1 := renderCompileError(t, baseURL, probeFileCode(rootPrefix+"/proc/1/comm"))
	if !strings.Contains(errorOutput(pid1), probeReadMarker+"server") {
		t.Fatalf("PID 1 がサーバーであることの確認に失敗。message=%q, log=%s", pid1.Message, pid1.Log)
	}

	errResp := renderCompileError(t, baseURL, probeFileCode(rootPrefix+"/proc/1/environ"))
	output := errorOutput(errResp)
	// 失敗した場合の応答には秘密の値が含まれうるため、テストの出力には内容を出さない。
	refused, read := strings.Contains(output, probeRefusedMarker), strings.Contains(output, probeReadMarker)
	if !refused || read {
		t.Errorf("サーバーの環境変数の保護に失敗。拒否の目印=%t, 読み込みの目印=%t", refused, read)
	}
	// ログは一定の桁で折り返されるため、改行を除いてから探す。
	if strings.Contains(strings.ReplaceAll(output, "\n", ""), getTestAPIKey()) {
		t.Errorf("API_KEY が応答に含まれるため失敗。")
	}
}

// TestE2E_RenderTikz_PostScriptIgnored は、入力の PostScript の special が実行されないことを検証する。
//
// PostScript を処理できる dvisvgm を前提とする。処理できない環境では、制限が無くても成功する。
func TestE2E_RenderTikz_PostScriptIgnored(t *testing.T) {
	testenv.SkipWithoutTeXOrServer(t)

	baseURL, cleanup := getTestServerURL(t)
	defer cleanup()

	// PostScript が実行されると、黒い図に赤い線が加わる。
	// standalone は tikzpicture の外の内容を出力しないため、special は図の中に置く。
	reqPayload := gen.RenderTikzRequest{
		Code: "\\begin{tikzpicture}\n\\draw (0,0) -- (1,0);\n" +
			"\\node at (0,0) {\\special{\" newpath 0 0 moveto 20 0 lineto 1 0 0 setrgbcolor stroke}};\n" +
			"\\end{tikzpicture}",
	}

	resp, body := sendRequest(t, http.MethodPost, baseURL+"/api/v1/render/tikz", getTestAPIKey(), reqPayload)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("レンダリングに失敗。期待値=%d, 実際=%d, body=%s", http.StatusOK, resp.StatusCode, string(body))
	}

	var renderResp gen.RenderTikzResponse
	if err := json.Unmarshal(body, &renderResp); err != nil {
		t.Fatalf("JSON の解析に失敗。%v", err)
	}
	// 色の表記が変わっても検出できるように、線の数 (黒い線の 1 本だけ) も確かめる。
	if paths := strings.Count(renderResp.Svg, "<path"); paths != 1 || strings.Contains(renderResp.Svg, "#f00") {
		t.Errorf("PostScript の無効化に失敗。パスの数=%d, svg=%s", paths, renderResp.Svg)
	}
}
