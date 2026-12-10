package orchestrator_test

import (
	"bytes"
	"context"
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
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/service/orchestrator"
)

func makeSampleJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				img.Set(x, y, color.RGBA{R: 200, G: 20, B: 20, A: 255})
			} else {
				img.Set(x, y, color.RGBA{R: 20, G: 40, B: 220, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

func loadJavDBFixture(t *testing.T, code string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "pipeline", "metadata", "testdata", "javdb", code+".html")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取 javdb fixture 失败: %v", err)
	}
	return b
}

func TestOrchestratorDryRunApplyAndLocalPosterCrop(t *testing.T) {
	detailHTML := loadJavDBFixture(t, "SNOS-052")
	coverBytes := makeSampleJPEG(40, 20)

	var imgHits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<div class="movie-list"><div class="item"><a class="box" href="/v/snos052"><div class="video-title"><strong>SNOS-052</strong></div></a></div></div>`))
		case "/v/snos052":
			// 将 HTML 中的远程封面地址替换为本地模拟图床地址，确保测试全程离线闭环。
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
	inDir := filepath.Join(root, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcVideo := filepath.Join(inDir, "snos_052.mp4")
	if err := os.WriteFile(srcVideo, []byte("video-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 同时放入一个无法识别编号的文件与一个有冲突目录的作品。
	unmatchedFile := filepath.Join(inDir, "random_clip.mkv")
	if err := os.WriteFile(unmatchedFile, []byte("clip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "CAWD-895.mp4"), []byte("conflict-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "out", "CAWD-895", "poster.jpg"), 0o755); err != nil {
		t.Fatal(err)
	}

	baseCfg := orchestrator.Config{
		WorkspaceRoot: root,
		ProviderChain: []string{"javdb"},
		Concurrency:   2,
		JavDBBaseURL:  srv.URL,
	}

	// 1. dry-run：不下载图片、不写缓存、不移动视频，但产出完整规划与遥测事件。
	var events []protocol.TelemetryType
	dryCfg := baseCfg
	dryCfg.Apply = false
	rrDry := orchestrator.Run(context.Background(), dryCfg, func(ev protocol.TelemetryEvent) {
		events = append(events, ev.Type)
	})

	if imgHits.Load() != 0 {
		t.Fatalf("dry-run 绝不可下载图片，实际 hits=%d", imgHits.Load())
	}
	if _, err := os.Stat(filepath.Join(root, "cache")); !os.IsNotExist(err) {
		t.Fatalf("dry-run 绝不可创建 cache 目录")
	}
	if _, err := os.Stat(srcVideo); err != nil {
		t.Fatalf("dry-run 绝不可移动源视频")
	}
	if rrDry.Summary != (protocol.ReportSummary{Processed: 1, Skipped: 0, Failed: 1, Unmatched: 1}) {
		t.Fatalf("dry-run Summary 不符: %#v", rrDry.Summary)
	}
	if len(events) == 0 || events[0] != protocol.TelemetryRunStarted || events[len(events)-1] != protocol.TelemetryRunFinished {
		t.Fatalf("遥测起止事件不符: %v", events)
	}

	// 2. apply：生成 NFO + fanart.jpg + poster.jpg、移动视频、写缓存、清理 .staging 暂存目录。
	applyCfg := baseCfg
	applyCfg.Apply = true
	rrApply := orchestrator.Run(context.Background(), applyCfg, nil)

	if imgHits.Load() != 1 {
		t.Fatalf("apply 期望下载 1 次封面图，实际 hits=%d", imgHits.Load())
	}
	if rrApply.Summary != (protocol.ReportSummary{Processed: 1, Skipped: 0, Failed: 1, Unmatched: 1}) {
		t.Fatalf("apply Summary 不符: %#v", rrApply.Summary)
	}
	outDir := filepath.Join(root, "out", "SNOS-052")
	for _, name := range []string{"SNOS-052.nfo", "fanart.jpg", "poster.jpg", "snos_052.mp4"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("apply 缺少目标产物 %s: %v", name, err)
		}
	}
	if _, err := os.Stat(srcVideo); !os.IsNotExist(err) {
		t.Fatalf("apply 后源视频应已移出原位")
	}
	if _, err := os.Stat(filepath.Join(root, "cache", ".staging")); !os.IsNotExist(err) {
		t.Fatalf("apply 完成后 .staging 目录应已清理干净")
	}
	if _, err := os.Stat(filepath.Join(root, "cache", "providers", "javdb", "SNOS-052.json")); err != nil {
		t.Fatalf("apply 后应落盘元数据 JSON 缓存: %v", err)
	}

	// 3. 再次运行（删除冲突测试文件与未匹配文件，保留已归档目录；再放入本地 fanart 仅缺 poster 的新作品验证免联网裁切）：
	_ = os.RemoveAll(filepath.Join(root, "out", "CAWD-895"))
	_ = os.Remove(filepath.Join(inDir, "CAWD-895.mp4"))
	_ = os.Remove(unmatchedFile)

	// 构造 JUR-566：已有 nfo + fanart.jpg，仅缺 poster.jpg + 有 1 个待移动视频 -> 零联网请求即可补齐并归档。
	jurOut := filepath.Join(root, "out", "JUR-566")
	if err := os.MkdirAll(jurOut, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jurOut, "JUR-566.nfo"), []byte("<movie/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jurOut, "fanart.jpg"), coverBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "JUR-566.mp4"), []byte("jur"), 0o644); err != nil {
		t.Fatal(err)
	}

	rrLocal := orchestrator.Run(context.Background(), applyCfg, nil)
	if rrLocal.Summary != (protocol.ReportSummary{Processed: 1}) {
		t.Fatalf("仅缺 poster 场景期望 processed=1，实际 %#v", rrLocal.Summary)
	}
	if imgHits.Load() != 1 {
		t.Fatalf("复用本地 fanart 裁切不应产生新的图片下载: hits=%d", imgHits.Load())
	}
	if _, err := os.Stat(filepath.Join(jurOut, "poster.jpg")); err != nil {
		t.Fatalf("应由本地 fanart 裁切生成 poster.jpg: %v", err)
	}
}

func TestOrchestratorGracefulCancelEmitsCancelledAndRunFinished(t *testing.T) {
	startedReq := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-startedReq:
		default:
			close(startedReq)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	root := t.TempDir()
	inDir := filepath.Join(root, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AAA-001.mp4", "BBB-002.mp4"} {
		if err := os.WriteFile(filepath.Join(inDir, name), []byte("v"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-startedReq:
			cancel()
		case <-time.After(2 * time.Second):
			cancel()
		}
	}()

	var sawCancelled, sawRunFinishedInterrupted bool
	rr := orchestrator.Run(ctx, orchestrator.Config{
		WorkspaceRoot: root,
		Apply:         true,
		ProviderChain: []string{"javdb"},
		Concurrency:   1,
		JavDBBaseURL:  srv.URL,
	}, func(ev protocol.TelemetryEvent) {
		if ev.Type == protocol.TelemetryUnitStageChanged && ev.UnitStageChanged != nil && ev.UnitStageChanged.Stage == protocol.UnitStageCancelled {
			sawCancelled = true
		}
		if ev.Type == protocol.TelemetryRunFinished && ev.RunFinished != nil && ev.RunFinished.Interrupted {
			sawRunFinishedInterrupted = true
		}
	})

	if !sawCancelled {
		t.Fatalf("中断在途元数据抓取时应发出 UnitStageCancelled 遥测事件")
	}
	if !sawRunFinishedInterrupted {
		t.Fatalf("中断退出时必须发出 Interrupted=true 的 RunFinished 事件")
	}
	if len(rr.Items) != 0 {
		t.Fatalf("尚未提交就被中断的作品不应记为伪造失败项: %#v", rr.Items)
	}
	if _, err := os.Stat(filepath.Join(root, "out")); !os.IsNotExist(err) {
		t.Fatalf("抓取阶段被中断不应触碰 out 目录")
	}
}

func TestOrchestratorDryRunVsApplyFailureFileStatesAndCredentialRedaction(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	root := t.TempDir()
	inDir := filepath.Join(root, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(inDir, "CAWD-895.mp4")
	if err := os.WriteFile(src, []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 畸形数字密码代理与带凭据的 javdb_base_url：遥测 RunStarted 绝不泄漏密码，且前置校验拦截。
	var (
		seenJavDBDisplay string
		seenProxy        *protocol.ProxySummary
	)
	authURL := strings.Replace(srv.URL, "http://", "http://alice:topsecret@", 1)
	rrAuth := orchestrator.Run(context.Background(), orchestrator.Config{
		WorkspaceRoot: root,
		Apply:         false,
		ProviderChain: []string{"javdb"},
		Concurrency:   1,
		ProxyURL:      "http://alice:1234?s3cr3t@127.0.0.1:8080",
		JavDBBaseURL:  authURL,
	}, func(ev protocol.TelemetryEvent) {
		if ev.Type == protocol.TelemetryRunStarted && ev.RunStarted != nil {
			seenJavDBDisplay = ev.RunStarted.JavDBBaseURL
			seenProxy = ev.RunStarted.Proxy
		}
	})
	if strings.Contains(seenJavDBDisplay, "topsecret") {
		t.Fatalf("RunStarted.JavDBBaseURL 泄漏明文密码: %q", seenJavDBDisplay)
	}
	if seenProxy != nil {
		t.Fatalf("畸形数字密码代理不应被解析进 RunStarted.Proxy: %#v", seenProxy)
	}
	if len(rrAuth.Items) != 1 || rrAuth.Items[0].ErrorCode != protocol.ErrConfigInvalid {
		t.Fatalf("带凭据 javdb_base_url 期望 ErrConfigInvalid，实际 %#v", rrAuth.Items)
	}

	// 2. dry-run 下元数据失败时 files[].status 保持 planned。
	rrDry := orchestrator.Run(context.Background(), orchestrator.Config{
		WorkspaceRoot: root,
		Apply:         false,
		ProviderChain: []string{"javdb"},
		Concurrency:   1,
		JavDBBaseURL:  srv.URL,
	}, nil)
	if len(rrDry.Items) != 1 || rrDry.Items[0].Status != protocol.ReportFailed ||
		len(rrDry.Items[0].Files) != 1 || rrDry.Items[0].Files[0].Status != protocol.FilePlanned {
		t.Fatalf("dry-run 抓取失败时 files[].status 应保持 planned: %#v", rrDry.Items)
	}

	// 3. apply 模式下元数据失败禁止移动视频并将 files[].status 标为 failed。
	rrApply := orchestrator.Run(context.Background(), orchestrator.Config{
		WorkspaceRoot: root,
		Apply:         true,
		ProviderChain: []string{"javdb"},
		Concurrency:   1,
		JavDBBaseURL:  srv.URL,
	}, nil)
	if len(rrApply.Items) != 1 || rrApply.Items[0].Status != protocol.ReportFailed ||
		len(rrApply.Items[0].Files) != 1 || rrApply.Items[0].Files[0].Status != protocol.FileFailed {
		t.Fatalf("apply 抓取失败时 files[].status 应为 failed: %#v", rrApply.Items)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("apply 抓取失败后源视频必须留在原位")
	}

	// 4. <path>/cache/.staging 若被用户普通文件占据，apply 退出时绝不可误删该文件，且报错 target_conflict。
	rootConflict := t.TempDir()
	for _, d := range []string{
		filepath.Join(rootConflict, "in"),
		filepath.Join(rootConflict, "out", "JUR-566"),
		filepath.Join(rootConflict, "cache"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(rootConflict, "in", "JUR-566.mp4"), []byte("v"), 0o644)
	_ = os.WriteFile(filepath.Join(rootConflict, "out", "JUR-566", "JUR-566.nfo"), []byte("<movie/>"), 0o644)
	_ = os.WriteFile(filepath.Join(rootConflict, "out", "JUR-566", "fanart.jpg"), makeSampleJPEG(40, 20), 0o644)
	stagingFile := filepath.Join(rootConflict, "cache", ".staging")
	if err := os.WriteFile(stagingFile, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	rrStaging := orchestrator.Run(context.Background(), orchestrator.Config{
		WorkspaceRoot: rootConflict,
		Apply:         true,
		ProviderChain: []string{"javdb"},
		Concurrency:   1,
	}, nil)
	if len(rrStaging.Items) != 1 || rrStaging.Items[0].ErrorCode != protocol.ErrTargetConflict {
		t.Fatalf(".staging 为普通文件期望 target_conflict，实际 %#v", rrStaging.Items)
	}
	if b, err := os.ReadFile(stagingFile); err != nil || string(b) != "keep-me" {
		t.Fatalf(".staging 冲突普通文件绝不可被 defer 误删: got=%q err=%v", string(b), err)
	}
}
