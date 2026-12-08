package main

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// runServerEnv は、テストバイナリをサーバーとして起動する目印の環境変数名。
const runServerEnv = "TIKZ_TEST_RUN_SERVER"

// stopGracePeriod は、停止のシグナルから SIGKILL までの Cloud Run の猶予。
const stopGracePeriod = 10 * time.Second

// minDrainWait は、処理中のリクエストを打ち切る前に待つ時間の下限。
const minDrainWait = 6 * time.Second

// TestMain は、runServerEnv が設定されている場合に、テストの代わりにサーバーを実行する。
// 停止の挙動はシグナルとプロセスの終了を含むため、別のプロセスで確かめる。
func TestMain(m *testing.M) {
	if os.Getenv(runServerEnv) == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// hangingCommand は、子プロセスを起動したまま終わらない偽のコマンド。
// 子プロセスの ID は CHILD_PID_FILE に書く。
// サーバーはコマンドに渡す環境変数を絞るため、CHILD_PID_FILE は startServer がスクリプトの先頭で定義する。
const hangingCommand = `sleep 60 &
echo $! > "$CHILD_PID_FILE.tmp"
mv "$CHILD_PID_FILE.tmp" "$CHILD_PID_FILE"
wait
`

// slowUplatex は、子プロセスの終了を 1 秒待ってから成功する偽の uplatex。
const slowUplatex = `sleep 1 &
echo $! > "$CHILD_PID_FILE.tmp"
mv "$CHILD_PID_FILE.tmp" "$CHILD_PID_FILE"
wait
`

// fakeDvisvgm は、すぐに成功する偽の dvisvgm。
const fakeDvisvgm = "echo '<svg></svg>'\n"

// TestShutdown_CancelsRendering は、停止の待ちを過ぎてもレンダリングが終わらない場合に、
// 猶予内に取り消して後始末し、応答を返してから終了することを確かめる。
func TestShutdown_CancelsRendering(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name             string
		signal           syscall.Signal
		uplatex, dvisvgm string
	}{
		{name: "SIGTERM", signal: syscall.SIGTERM, uplatex: hangingCommand, dvisvgm: fakeDvisvgm},
		{name: "SIGINT", signal: syscall.SIGINT, uplatex: hangingCommand, dvisvgm: fakeDvisvgm},
		{name: "SIGHUP", signal: syscall.SIGHUP, uplatex: hangingCommand, dvisvgm: fakeDvisvgm},
		{name: "dvisvgm の実行中", signal: syscall.SIGTERM, uplatex: "exit 0\n", dvisvgm: hangingCommand},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.signal == syscall.SIGHUP && signal.Ignored(tc.signal) {
				t.Skip("スキップ: SIGHUP を無視する指定で実行されている。")
			}

			srv := startServer(t, tc.uplatex, tc.dvisvgm)
			status := srv.startRendering(t)
			childPID := srv.waitChildPID(t)
			// 作成先が想定と違うと残存の検査が常に成功するため、停止の前に存在を確かめる。
			if jobs := srv.workspaces(t); len(jobs) != 1 {
				t.Fatalf("実行中の一時ディレクトリが 1 件でなく失敗: %v", jobs)
			}

			elapsed, exitErr := srv.stop(t, tc.signal)

			if elapsed < minDrainWait || elapsed >= stopGracePeriod {
				t.Errorf("停止の時間が %s 以上 %s 未満でない: %s", minDrainWait, stopGracePeriod, elapsed)
			}
			assertExitCode(t, exitErr, 1)
			if got := <-status; got != http.StatusInternalServerError {
				t.Errorf("打ち切った要求の状態コードが 500 でない: %d", got)
			}
			srv.assertNoWorkspace(t)
			assertProcessGone(t, childPID)

			if t.Failed() {
				t.Logf("サーバーのログ:\n%s", srv.log(t))
			}
		})
	}
}

// TestShutdown_WaitsForRendering は、停止の待ち時間内に終わるレンダリングを打ち切らずに、
// 応答を返してから正常終了することを確かめる。
func TestShutdown_WaitsForRendering(t *testing.T) {
	t.Parallel()

	srv := startServer(t, slowUplatex, fakeDvisvgm)
	status := srv.startRendering(t)
	srv.waitChildPID(t)

	_, exitErr := srv.stop(t, syscall.SIGTERM)

	assertExitCode(t, exitErr, 0)
	if got := <-status; got != http.StatusOK {
		t.Errorf("待ち時間内に終わる要求の状態コードが 200 でない: %d\n%s", got, srv.log(t))
	}
	srv.assertNoWorkspace(t)
}

// TestShutdown_UnfinishedRequestBody は、本文の受信中のように取り消しで終わらないリクエストがあっても、
// 猶予内に終了することを確かめる。
func TestShutdown_UnfinishedRequestBody(t *testing.T) {
	t.Parallel()

	srv := startServer(t, hangingCommand, fakeDvisvgm)
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.url, "http://"))
	if err != nil {
		t.Fatalf("接続に失敗: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	header := "POST /api/v1/render/tikz HTTP/1.1\r\nHost: localhost\r\nX-API-Key: dummy-key\r\n" +
		"Content-Type: application/json\r\nContent-Length: 100\r\nExpect: 100-continue\r\n\r\n"
	if _, err := conn.Write([]byte(header)); err != nil {
		t.Fatalf("ヘッダーの送信に失敗: %v", err)
	}
	// 100 Continue は、ハンドラーが本文を読み始めた時点で返る。
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatalf("読み込みの期限の設定に失敗: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("本文の読み込み開始の確認に失敗: %q, %v", line, err)
	}

	elapsed, exitErr := srv.stop(t, syscall.SIGTERM)

	if elapsed >= stopGracePeriod {
		t.Errorf("停止が猶予 %s を超過: %s\n%s", stopGracePeriod, elapsed, srv.log(t))
	}
	assertExitCode(t, exitErr, 1)
}

// TestShutdown_IgnoredHangup は、SIGHUP を無視する指定で起動した場合に、
// SIGHUP を受けても動き続けることを確かめる。
func TestShutdown_IgnoredHangup(t *testing.T) {
	t.Parallel()

	// 無視の指定は、起動するプロセスから引き継がれる。
	srv := startServer(t, hangingCommand, fakeDvisvgm, "/bin/sh", "-c", `trap '' HUP; exec "$0"`)
	if err := srv.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatalf("シグナルの送信に失敗: %v", err)
	}

	select {
	case err := <-srv.exited:
		t.Fatalf("SIGHUP でサーバーが終了して失敗: %v\n%s", err, srv.log(t))
	case <-time.After(time.Second):
	}
	_, exitErr := srv.stop(t, syscall.SIGTERM)
	assertExitCode(t, exitErr, 0)
}

// TestShutdown_FinishedJustBeforeDeadline は、待ちの期限の直前に終わったリクエストがある場合に、
// 取り消しを行わず正常に停止することを確かめる。
//
// http.Server.Shutdown が完了を確かめる間隔は約 500 ms まで広がるため、
// 期限の 1.45 秒に対して 1.25 秒で終わるリクエストは、期限までに確かめられない。
func TestShutdown_FinishedJustBeforeDeadline(t *testing.T) {
	t.Parallel()

	srv, url, started := startInProcess(t, func(http.ResponseWriter, *http.Request) {
		time.Sleep(1300 * time.Millisecond)
	})
	done := make(chan error, 1)
	go func() {
		resp, err := http.Get(url)
		if err == nil {
			err = resp.Body.Close()
		}
		done <- err
	}()
	<-started
	time.Sleep(50 * time.Millisecond)

	canceled := false
	err := shutdown(srv, func() { canceled = true }, 1450*time.Millisecond, time.Second)

	if err != nil {
		t.Errorf("期限内に終わるリクエストでの停止に失敗: %v", err)
	}
	if canceled {
		t.Error("終わったリクエストに対する取り消しが発生")
	}
	if err := <-done; err != nil {
		t.Errorf("応答の受信に失敗: %v", err)
	}
}

// TestShutdown_ClosesUnfinishedConnection は、取り消しても戻らないハンドラーがある場合に、
// 接続を閉じてエラーを返すことを確かめる。
//
// t.Parallel は付けない。macOS では、接続の受付と並行して別のテストがプロセスを起動すると、
// ソケットが子プロセスに引き継がれ、閉じても子の終了まで切断が相手に届かないことがある。
func TestShutdown_ClosesUnfinishedConnection(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	srv, url, started := startInProcess(t, func(http.ResponseWriter, *http.Request) {
		<-release
	})
	done := make(chan error, 1)
	go func() {
		resp, err := http.Get(url)
		if err == nil {
			err = resp.Body.Close()
		}
		done <- err
	}()
	<-started

	stopped := make(chan error, 1)
	go func() {
		stopped <- shutdown(srv, func() {}, 100*time.Millisecond, 100*time.Millisecond)
	}()

	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("終了を待てない場合の停止のエラーが期限切れでない: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("停止が戻らず失敗")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("閉じた接続での応答の受信に成功")
		}
	case <-time.After(5 * time.Second):
		t.Error("接続が閉じられず失敗")
	}
}

// TestServe_ListenFailure は、待受に失敗した場合に、原因を保ったエラーを返すことを確かめる。
func TestServe_ListenFailure(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("待受に失敗: %v", err)
	}
	defer func() { _ = listener.Close() }()

	result := make(chan error, 1)
	go func() {
		result <- serve(&http.Server{Addr: listener.Addr().String()}, nil)
	}()

	select {
	case err := <-result:
		if !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("使用中のアドレスでのエラーが EADDRINUSE でない: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("待受に失敗しても戻らず失敗")
	}
}

// startInProcess は、handler で応答するサーバーをテストと同じプロセスで起動する。
// started には、handler を呼ぶたびに値が送られる。
func startInProcess(t *testing.T, handler http.HandlerFunc) (srv *http.Server, url string, started <-chan struct{}) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("待受に失敗: %v", err)
	}
	calls := make(chan struct{}, 1)
	srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls <- struct{}{}
		handler(w, r)
	})}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, "http://" + listener.Addr().String(), calls
}

// serverProcess は、別のプロセスで起動したテスト対象のサーバー。
type serverProcess struct {
	cmd     *exec.Cmd
	url     string
	tmpDir  string
	pidFile string
	logFile string
	exited  chan error
}

// startServer は、uplatex と dvisvgm を本体とする偽のコマンドを使うサーバーを起動し、応答できるまで待つ。
// wrapper を指定した場合は、テストバイナリのパスを末尾に足したコマンドで起動する。
func startServer(t *testing.T, uplatex, dvisvgm string, wrapper ...string) *serverProcess {
	t.Helper()

	binDir := t.TempDir()
	srv := &serverProcess{
		tmpDir:  t.TempDir(),
		pidFile: filepath.Join(binDir, "child.pid"),
		logFile: filepath.Join(binDir, "server.log"),
		exited:  make(chan error, 1),
	}
	commands := map[string]string{
		"uplatex": uplatex,
		"dvisvgm": dvisvgm,
	}
	for name, body := range commands {
		script := "#!/bin/sh\nCHILD_PID_FILE='" + srv.pidFile + "'\n" + body
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0700); err != nil {
			t.Fatalf("偽の %s の作成に失敗: %v", name, err)
		}
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("空きポートの確保に失敗: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("空きポートの解放に失敗: %v", err)
	}
	srv.url = "http://127.0.0.1:" + strconv.Itoa(port)

	logOutput, err := os.Create(srv.logFile)
	if err != nil {
		t.Fatalf("ログファイルの作成に失敗: %v", err)
	}
	t.Cleanup(func() { _ = logOutput.Close() })

	// シェルの本物の API_KEY などを引き継がないよう、環境変数はすべて指定する。
	command := append(wrapper, os.Args[0])
	srv.cmd = exec.Command(command[0], command[1:]...)
	srv.cmd.Env = []string{
		runServerEnv + "=1",
		// 競合検出を有効にした場合の終了前の待ちは、停止の所要時間に含めない。
		"GORACE=atexit_sleep_ms=0",
		"PATH=" + binDir + ":/usr/bin:/bin",
		"API_KEY=dummy-key",
		"PORT=" + strconv.Itoa(port),
		"FONT_DIR=" + t.TempDir(),
		"EXEC_TIMEOUT_SEC=15",
		"TMPDIR=" + srv.tmpDir,
	}
	srv.cmd.Stdout = logOutput
	srv.cmd.Stderr = logOutput
	if err := srv.cmd.Start(); err != nil {
		t.Fatalf("サーバーの起動に失敗: %v", err)
	}
	go func() { srv.exited <- srv.cmd.Wait() }()
	t.Cleanup(func() { _ = srv.cmd.Process.Kill() })

	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get(srv.url + "/health")
		if err == nil {
			_ = resp.Body.Close()
			return srv
		}
		if time.Now().After(deadline) {
			t.Fatalf("サーバーの起動待ちに失敗: %v\n%s", err, srv.log(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// startRendering はレンダリングを要求し、応答の状態コードを送るチャネルを返す。
// 応答を受け取れなかった場合は 0 を送る。
func (s *serverProcess) startRendering(t *testing.T) <-chan int {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, s.url+"/api/v1/render/tikz",
		strings.NewReader(`{"code":"x","timeout_ms":15000}`))
	if err != nil {
		t.Fatalf("リクエストの作成に失敗: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "dummy-key")

	status := make(chan int, 1)
	go func() {
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	return status
}

// waitChildPID は、偽の uplatex が起動した子プロセスの ID を待って返す。
func (s *serverProcess) waitChildPID(t *testing.T) int {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(s.pidFile)
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("子プロセスの ID の解析に失敗: %v", err)
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("子プロセスの起動待ちに失敗: %v\n%s", err, s.log(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stop はサーバーにシグナルを送って終了を待ち、終了までの時間と終了のエラーを返す。
func (s *serverProcess) stop(t *testing.T, sig syscall.Signal) (time.Duration, error) {
	t.Helper()

	start := time.Now()
	if err := s.cmd.Process.Signal(sig); err != nil {
		t.Fatalf("シグナルの送信に失敗: %v", err)
	}
	select {
	case err := <-s.exited:
		return time.Since(start), err
	case <-time.After(20 * time.Second):
		t.Fatalf("サーバーが終了せず失敗\n%s", s.log(t))
		return 0, nil
	}
}

// workspaces は、サーバーが作ったジョブの一時ディレクトリを返す。
func (s *serverProcess) workspaces(t *testing.T) []string {
	t.Helper()

	jobs, err := filepath.Glob(filepath.Join(s.tmpDir, "tikz-job-*"))
	if err != nil {
		t.Fatalf("一時ディレクトリの検索に失敗: %v", err)
	}
	return jobs
}

// assertNoWorkspace は、ジョブの一時ディレクトリが残っていないことを確かめる。
func (s *serverProcess) assertNoWorkspace(t *testing.T) {
	t.Helper()

	if jobs := s.workspaces(t); len(jobs) != 0 {
		t.Errorf("一時ディレクトリが残存: %v", jobs)
	}
}

// log はサーバーが出力したログを返す。
func (s *serverProcess) log(t *testing.T) string {
	t.Helper()

	data, err := os.ReadFile(s.logFile)
	if err != nil {
		t.Fatalf("ログの読み込みに失敗: %v", err)
	}
	return string(data)
}

// assertProcessGone は、pid のプロセスが間もなく消えることを確かめる。
func assertProcessGone(t *testing.T, pid int) {
	t.Helper()

	deadline := time.Now().Add(3 * time.Second)
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Errorf("子プロセス (PID %d) が残存", pid)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// assertExitCode は、cmd.Wait の結果が終了コード want を表すことを確かめる。
func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()

	got := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Errorf("終了状態の取得に失敗: %v", err)
			return
		}
		got = exitErr.ExitCode()
	}
	if got != want {
		t.Errorf("終了コードが %d でない: %d", want, got)
	}
}
