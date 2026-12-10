package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

func makeTestCoverJPEG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			img.Set(x, y, color.RGBA{R: 50, G: 120, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

func TestCLIHelpAndUsageErrors(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
		wantErr  string
	}{
		{name: "no args", args: nil, wantCode: 0, wantOut: "avmc run [path]"},
		{name: "help flag", args: []string{"--help"}, wantCode: 0, wantOut: "avmc run [path]"},
		{name: "run help", args: []string{"run", "--help"}, wantCode: 0, wantOut: "--provider"},
		{name: "unknown cmd", args: []string{"bogus"}, wantCode: 2, wantErr: "未知命令"},
		{name: "bad flag", args: []string{"run", "--nope"}, wantCode: 2, wantErr: "参数错误"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := runCLI(context.Background(), tc.args, cliEnv{
				cwd:    t.TempDir(),
				stdout: &out,
				stderr: &errBuf,
			})
			if code != tc.wantCode {
				t.Fatalf("退出码期望 %d，实际 %d (out=%q err=%q)", tc.wantCode, code, out.String(), errBuf.String())
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout 缺少 %q: %q", tc.wantOut, out.String())
			}
			if tc.wantErr != "" && !strings.Contains(errBuf.String(), tc.wantErr) {
				t.Fatalf("stderr 缺少 %q: %q", tc.wantErr, errBuf.String())
			}
		})
	}
}

func TestCLIConfigErrorNonTTYReportAndExit1(t *testing.T) {
	cwd := t.TempDir()
	var out, errBuf bytes.Buffer
	code := runCLI(context.Background(), []string{"run"}, cliEnv{
		cwd:    cwd,
		stdout: &out,
		stderr: &errBuf,
	})
	if code != 1 {
		t.Fatalf("缺 avmc.json 期望退出码 1，实际 %d", code)
	}
	var rr protocol.RunReport
	if err := json.Unmarshal(out.Bytes(), &rr); err != nil {
		t.Fatalf("非 TTY stdout 必须输出合法 RunReport JSON: %v\nraw=%q", err, out.String())
	}
	if rr.Summary.Failed != 1 || len(rr.Items) != 1 || rr.Items[0].ErrorCode != protocol.ErrConfigNotFound {
		t.Fatalf("配置错误报告不符: %#v", rr)
	}
	if _, err := os.Stat(filepath.Join(cwd, "cache", "report.json")); !os.IsNotExist(err) {
		t.Fatalf("配置错误时不应写出 report.json")
	}
}

func TestCLIEndToEndDryRunApplyAndTTYOutput(t *testing.T) {
	detailHTML, err := os.ReadFile(filepath.Join("..", "..", "internal", "pipeline", "metadata", "testdata", "javdb", "SNOS-052.html"))
	if err != nil {
		t.Fatalf("读取 javdb fixture 失败: %v", err)
	}
	coverBytes := makeTestCoverJPEG()

	var imgHits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<div class="movie-list"><div class="item"><a class="box" href="/v/snos052"><div class="video-title"><strong>SNOS-052</strong></div></a></div></div>`))
		case "/v/snos052":
			patched := strings.ReplaceAll(string(detailHTML), "https://c0.jdbstatic.com/covers/ve/ve39eW.jpg", srv.URL+"/cover.jpg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(patched))
		case "/cover.jpg":
			imgHits.Add(1)
			w.Header().Set("Content-Type", "image/jpeg")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(coverBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	cfgJSON := `{"provider":"javdb","javdb_base_url":"` + srv.URL + `"}`
	if err := os.WriteFile(filepath.Join(root, "avmc.json"), []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "in", "SNOS-052.mp4"), []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 非 TTY dry-run：stdout 仅单个合法 RunReport JSON，不落盘 report.json，退出码 0。
	var dryOut, dryErr bytes.Buffer
	code := runCLI(context.Background(), []string{"run", root}, cliEnv{
		cwd:    root,
		stdout: &dryOut,
		stderr: &dryErr,
	})
	if code != 0 {
		t.Fatalf("dry-run 期望退出码 0，实际 %d (stderr=%s)", code, dryErr.String())
	}
	var dryRR protocol.RunReport
	if err := json.Unmarshal(dryOut.Bytes(), &dryRR); err != nil {
		t.Fatalf("dry-run 非 TTY stdout 不是合法 JSON: %v\nraw=%q", err, dryOut.String())
	}
	if !dryRR.DryRun || dryRR.Summary.Processed != 1 {
		t.Fatalf("dry-run 报告不符: %#v", dryRR)
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "report.json")); !os.IsNotExist(err) {
		t.Fatalf("dry-run 绝不可落盘 report.json")
	}
	if imgHits.Load() != 0 {
		t.Fatalf("dry-run 不应下载图片，实际 imgHits=%d", imgHits.Load())
	}

	// 2. TTY apply：stdout 为人类汇总，stderr 包含进度与产物位置，落盘 report.json 与全套归档文件。
	var ttyOut, ttyErr bytes.Buffer
	code = runCLI(context.Background(), []string{"run", root, "--apply"}, cliEnv{
		cwd:       root,
		stdout:    &ttyOut,
		stderr:    &ttyErr,
		stdoutTTY: true,
		stderrTTY: true,
	})
	if code != 0 {
		t.Fatalf("apply 期望退出码 0，实际 %d (stderr=%s)", code, ttyErr.String())
	}
	if !strings.Contains(ttyOut.String(), "完成：processed=1 skipped=0 failed=0 unmatched=0") {
		t.Fatalf("TTY stdout 摘要不符: %q", ttyOut.String())
	}
	for _, want := range []string{"AVMC run (apply)", "report: ", "out: "} {
		if !strings.Contains(ttyErr.String(), want) {
			t.Fatalf("TTY stderr 缺少 %q:\n%s", want, ttyErr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "report.json")); err != nil {
		t.Fatalf("apply 必须落盘 report.json: %v", err)
	}
	if imgHits.Load() != 1 {
		t.Fatalf("apply 期望命中本地模拟封面 1 次，实际 imgHits=%d", imgHits.Load())
	}
	for _, name := range []string{"SNOS-052.nfo", "fanart.jpg", "poster.jpg", "SNOS-052.mp4"} {
		if _, err := os.Stat(filepath.Join(root, "out", "SNOS-052", name)); err != nil {
			t.Fatalf("apply 缺少归档产物 %s: %v", name, err)
		}
	}

	// 3. 信号预取消场景必须返回非 0 退出码。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var cOut, cErr bytes.Buffer
	if got := runCLI(canceledCtx, []string{"run", root}, cliEnv{cwd: root, stdout: &cOut, stderr: &cErr}); got != 1 {
		t.Fatalf("中断退出期望退出码 1，实际 %d", got)
	}

	// 4. apply 传入不存在的根目录时：返回退出码 1，绝不凭空创建拼错目录，且不误打 report:/out:。
	typoDir := filepath.Join(t.TempDir(), "does_not_exist")
	var typoOut, typoErr bytes.Buffer
	if got := runCLI(context.Background(), []string{"run", typoDir, "--apply"}, cliEnv{
		cwd:       root,
		stdout:    &typoOut,
		stderr:    &typoErr,
		stdoutTTY: true,
		stderrTTY: true,
	}); got != 1 {
		t.Fatalf("不存在目录 apply 期望退出码 1，实际 %d", got)
	}
	if _, err := os.Stat(typoDir); !os.IsNotExist(err) {
		t.Fatalf("不存在的根目录绝不可被 apply 凭空创建")
	}
	if strings.Contains(typoErr.String(), "\nreport: ") || strings.Contains(typoErr.String(), "\nout: ") {
		t.Fatalf("根目录不存在时不应输出末尾 report:/out: 位置行:\n%s", typoErr.String())
	}

	// 4b. apply 根目录存在但 cache/report.json 被目录占据导致写入失败：退出码 1、输出末尾 out: 但不误报末尾 report:。
	badReportRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badReportRoot, "cache", "report.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	var badRepOut, badRepErr bytes.Buffer
	if got := runCLI(context.Background(), []string{"run", badReportRoot, "--apply"}, cliEnv{
		cwd:       badReportRoot,
		stdout:    &badRepOut,
		stderr:    &badRepErr,
		stdoutTTY: true,
		stderrTTY: true,
	}); got != 1 {
		t.Fatalf("report.json 写入失败期望退出码 1，实际 %d", got)
	}
	if strings.Contains(badRepErr.String(), "\nreport: ") || !strings.Contains(badRepErr.String(), "\nout: ") {
		t.Fatalf("report.json 写入失败时应省略末尾 report: 行并保留 out: 行:\n%s", badRepErr.String())
	}

	// 5. 混合 TTY（stdout 非 TTY、stderr 是 TTY）：stdout 必须依然仅包含单个合法 RunReport JSON，进度全走 stderr。
	var pipeOut, ttyOnlyErr bytes.Buffer
	if got := runCLI(context.Background(), []string{"run", root}, cliEnv{
		cwd:       root,
		stdout:    &pipeOut,
		stderr:    &ttyOnlyErr,
		stdoutTTY: false,
		stderrTTY: true,
	}); got != 0 {
		t.Fatalf("混合 TTY dry-run 期望退出码 0，实际 %d", got)
	}
	var pipeRR protocol.RunReport
	if err := json.Unmarshal(pipeOut.Bytes(), &pipeRR); err != nil {
		t.Fatalf("混合 TTY 下 stdout 仍必须是单个合法 JSON: %v\nraw=%q", err, pipeOut.String())
	}
	if !strings.Contains(ttyOnlyErr.String(), "AVMC run (dry-run)") {
		t.Fatalf("混合 TTY 下进度应输出到 TTY stderr:\n%s", ttyOnlyErr.String())
	}
}
