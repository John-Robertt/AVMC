package presenter

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestUILifecycleKeepaliveAndInterruptShutdown(t *testing.T) {
	var out syncBuffer
	ui := New(&out)
	ui.keepaliveThreshold = 15 * time.Millisecond
	ui.tickerInterval = 10 * time.Millisecond
	defer ui.Close()

	now := time.Now().UTC()
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryRunStarted,
		RunStarted: &protocol.RunStartedData{
			Path:          "/data/videos",
			DryRun:        false,
			ProviderChain: []string{"javbus", "javdb"},
			Concurrency:   4,
			Proxy:         &protocol.ProxySummary{Scheme: "http", Host: "127.0.0.1:8080", HasAuth: true},
			ImageProxy:    true,
			JavDBBaseURL:  "https://javdb565.com",
			ExcludeDirs:   []string{"tmp"},
		},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryCatalogBuilt,
		CatalogBuilt: &protocol.CatalogBuiltData{
			TotalFiles:      5,
			MatchedUnits:    3,
			UnmatchedFiles:  1,
			ScanDurationMS:  120,
			GroupDurationMS: 30,
		},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryPlansCompiled,
		PlansCompiled: &protocol.PlansCompiledData{
			TotalUnits:   2,
			FailedUnits:  1,
			NeedMetadata: 2,
			NeedNFO:      2,
			NeedFanart:   2,
			NeedPoster:   2,
			TotalMoves:   3,
			Workers:      2,
			DurationMS:   50,
		},
	})

	// 两个活跃作品：一个在抓取，一个在物化；等待心跳触发并检查活跃作品展示。
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryUnitStageChanged,
		UnitStageChanged: &protocol.UnitStageChangedData{
			Code:     "CAWD-895",
			Stage:    protocol.UnitStageMetadata,
			Provider: "javbus",
		},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryUnitStageChanged,
		UnitStageChanged: &protocol.UnitStageChangedData{
			Code:  "JUR-566",
			Stage: protocol.UnitStageMaterialize,
		},
	})

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "进度: done=0/2") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "CAWD-895:metadata_fetch(javbus)") ||
		!strings.Contains(out.String(), "JUR-566:materialize") {
		t.Fatalf("心跳未展示真实活跃作品与子阶段: %s", out.String())
	}

	// 完成第 1 条（带降级提示），取消第 2 条，并触发中断收口。
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryUnitFinished,
		UnitFinished: &protocol.UnitFinishedData{
			Index:      1,
			Total:      2,
			DurationMS: 400,
			Item: protocol.ReportItem{
				Code:              "CAWD-895",
				ProviderRequested: "javbus",
				ProviderUsed:      "javdb",
				Status:            protocol.ReportProcessed,
				Attempts: []protocol.ProviderAttempt{
					{Provider: "javbus", Stage: protocol.AttemptStageFetch, ErrorCode: protocol.ErrFetchFailed, ErrorMsg: "HTTP 403"},
					{Provider: "javdb", Stage: protocol.AttemptStageOK},
				},
				Files: []protocol.FileResult{{Src: "a.mp4", Dst: "out/CAWD-895/a.mp4", Status: protocol.FileMoved}},
			},
		},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryUnitStageChanged,
		UnitStageChanged: &protocol.UnitStageChangedData{
			Code:  "JUR-566",
			Stage: protocol.UnitStageCancelled,
		},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryRunFinished,
		RunFinished: &protocol.RunFinishedData{
			Summary:     protocol.ReportSummary{Processed: 1, Failed: 1, Unmatched: 1},
			Interrupted: true,
			DurationMS:  800,
		},
	})

	// RunFinished 后心跳必须已经彻底停止，不再产生新的输出。
	snapLen := len(out.String())
	time.Sleep(50 * time.Millisecond)
	if len(out.String()) != snapLen {
		t.Fatalf("RunFinished 后心跳协程仍在写入输出")
	}

	// PrintLocations 复用 RunStarted 收到的路径，并按 reportWritten 决定是否输出 report 行。
	ui.PrintLocations(true)

	text := out.String()
	for _, want := range []string{
		"AVMC run (apply)",
		"proxy: on (http://127.0.0.1:8080, auth=on)",
		"plan_failed=1",
		"[1/2] CAWD-895 OK provider=javdb move=1 fallback(javbus fetch_failed: HTTP 403)",
		"已中断：完成当前排空",
		"report: /data/videos/cache/report.json",
		"out: /data/videos/out",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("终端输出缺少期望片段 %q\n实际输出:\n%s", want, text)
		}
	}
}

func TestUIConcurrentStopCloseAndTruncateGuards(t *testing.T) {
	var out syncBuffer
	ui := New(&out)
	ui.keepaliveThreshold = 5 * time.Millisecond
	ui.tickerInterval = 5 * time.Millisecond

	now := time.Now().UTC()
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryRunStarted,
		RunStarted:   &protocol.RunStartedData{Path: "/data", DryRun: true, ProviderChain: []string{"javbus"}},
	})
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryPlansCompiled,
		PlansCompiled: &protocol.PlansCompiledData{
			TotalUnits: 1,
			Workers:    1,
		},
	})

	// 多协程同时并发触发 Handle、RunFinished、PrintLocations 与多次 Close，-race 下必须零竞态且无重启泄漏。
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ui.Handle(protocol.TelemetryEvent{
				TimestampUTC: now,
				Type:         protocol.TelemetryRunFinished,
				RunFinished:  &protocol.RunFinishedData{},
			})
			ui.PrintLocations(false)
			ui.Close()
		}()
	}
	wg.Wait()

	// Close 之后再投入 PlansCompiled 绝不可重启心跳或继续写入。
	snap := len(out.String())
	ui.Handle(protocol.TelemetryEvent{
		TimestampUTC: now,
		Type:         protocol.TelemetryPlansCompiled,
		PlansCompiled: &protocol.PlansCompiledData{
			TotalUnits: 2,
			Workers:    2,
		},
	})
	time.Sleep(30 * time.Millisecond)
	if len(out.String()) != snap {
		t.Fatalf("Close 之后仍发生了输出写入")
	}

	// truncateRunes 边界：零值、小于 3、多字节中文不 panic 且保持有效 UTF-8。
	if got := truncateRunes("你好世界", 0); got != "" {
		t.Fatalf("max=0 期望空串，实际 %q", got)
	}
	if got := truncateRunes("你好世界", 2); got != "你好" {
		t.Fatalf("max=2 期望 \"你好\"，实际 %q", got)
	}
	if got := truncateRunes("你好世界测试", 5); got != "你好..." {
		t.Fatalf("max=5 期望 \"你好...\"，实际 %q", got)
	}
}
