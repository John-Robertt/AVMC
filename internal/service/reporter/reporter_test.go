package reporter_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/service/reporter"
)

func TestFinalizeSortingSummaryAndImmutability(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	origItems := []protocol.ReportItem{
		reporter.UnresolvedItem(protocol.UnresolvedAsset{
			Source: protocol.FileAsset{RelPath: "in/no_code.mp4"},
			Reason: protocol.UnresolvedNoMatch,
		}),
		{Code: "SNOS-052", Status: protocol.ReportSkipped},
		reporter.SyntheticFailedItem(protocol.ErrIOFailed, "scan failed"),
		{Code: "CAWD-895", Status: protocol.ReportProcessed},
		reporter.PlanFailedItem("javbus", protocol.WorkUnit{
			Code:    "JUR-566",
			Sources: []protocol.FileAsset{{RelPath: "in/JUR-566.mp4"}},
		}, protocol.Diagnostic{Code: protocol.ErrTargetConflict, Message: "conflict"}),
	}

	rr := reporter.Finalize(protocol.RunReport{
		Path:       "/data/videos",
		DryRun:     true,
		StartedAt:  time.Date(2026, 2, 9, 18, 0, 0, 0, loc),
		FinishedAt: time.Date(2026, 2, 9, 18, 1, 0, 0, loc),
		Items:      origItems,
	})

	// 原切片顺序不受影响。
	if origItems[0].Code != "" || origItems[1].Code != "SNOS-052" {
		t.Fatalf("Finalize 不应原地改写调用方切片")
	}

	// 排序：CAWD-895, JUR-566, SNOS-052，末尾依次保持两个 code=="" 条目稳定相对顺序。
	wantCodes := []string{"CAWD-895", "JUR-566", "SNOS-052", "", ""}
	for i, want := range wantCodes {
		if rr.Items[i].Code != want {
			t.Fatalf("第 %d 项 code 期望 %q，实际 %q", i, want, rr.Items[i].Code)
		}
	}
	if rr.Items[3].Status != protocol.ReportUnmatched || rr.Items[4].ErrorCode != protocol.ErrIOFailed {
		t.Fatalf("空 code 条目应保持稳定相对顺序: %#v", rr.Items[3:])
	}
	if rr.Summary != (protocol.ReportSummary{Processed: 1, Skipped: 1, Failed: 2, Unmatched: 1}) {
		t.Fatalf("Summary 计算不符: %#v", rr.Summary)
	}
	if rr.StartedAt.Location() != time.UTC || rr.FinishedAt.Location() != time.UTC {
		t.Fatalf("时间未规范化为 UTC")
	}
	if len(rr.Items[1].Files) != 1 || rr.Items[1].Files[0].Dst != "" || rr.Items[1].Files[0].Status != protocol.FileFailed {
		t.Fatalf("PlanFailedItem 文件投影不符: %#v", rr.Items[1].Files)
	}
}

func TestWriteReportFileAndEmitChannels(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 2, 9, 10, 0, 0, 0, time.UTC)
	rr := reporter.ConfigErrorReport(root, false, protocol.ErrConfigNotFound, "missing")

	if err := reporter.WriteReportFile(root, rr); err != nil {
		t.Fatalf("WriteReportFile 失败: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(root, "cache", "report.json"))
	if err != nil {
		t.Fatalf("读取 report.json 失败: %v", err)
	}
	var disk protocol.RunReport
	if err := json.Unmarshal(b, &disk); err != nil {
		t.Fatalf("反序列化 report.json 失败: %v", err)
	}
	if disk.Summary.Failed != 1 || len(disk.Items) != 1 || disk.Items[0].ErrorCode != protocol.ErrConfigNotFound {
		t.Fatalf("落盘 report.json 内容不符: %#v", disk)
	}

	// 非 TTY：stdout 严格为单个合法 JSON，stderr 为汇总行。
	var outPipe, errPipe bytes.Buffer
	if err := reporter.Emit(&outPipe, &errPipe, false, rr); err != nil {
		t.Fatalf("非 TTY Emit 失败: %v", err)
	}
	var parsed protocol.RunReport
	if err := json.Unmarshal(outPipe.Bytes(), &parsed); err != nil {
		t.Fatalf("非 TTY stdout 不是单个合法 JSON: %v\nraw=%q", err, outPipe.String())
	}
	if !strings.Contains(errPipe.String(), "完成：processed=0 skipped=0 failed=1 unmatched=0") {
		t.Fatalf("非 TTY stderr 缺少汇总行: %q", errPipe.String())
	}

	// TTY：stdout 输出汇总行，stderr 输出错误明细。
	var outTTY, errTTY bytes.Buffer
	rrMix := reporter.Finalize(protocol.RunReport{
		Path:       root,
		DryRun:     true,
		StartedAt:  now,
		FinishedAt: now,
		Items: []protocol.ReportItem{
			{Code: "CAWD-895", Status: protocol.ReportFailed, ErrorCode: protocol.ErrFetchFailed, ErrorMsg: "HTTP 403"},
			reporter.UnresolvedItem(protocol.UnresolvedAsset{
				Source:     protocol.FileAsset{RelPath: "in/a_b.mp4"},
				Reason:     protocol.UnresolvedAmbiguous,
				Candidates: []string{"AAA-001", "BBB-002"},
			}),
		},
	})
	if err := reporter.Emit(&outTTY, &errTTY, true, rrMix); err != nil {
		t.Fatalf("TTY Emit 失败: %v", err)
	}
	if !strings.Contains(outTTY.String(), "完成：processed=0 skipped=0 failed=1 unmatched=1") {
		t.Fatalf("TTY stdout 摘要不符: %q", outTTY.String())
	}
	if !strings.Contains(errTTY.String(), "CAWD-895 fetch_failed: HTTP 403") ||
		!strings.Contains(errTTY.String(), "in/a_b.mp4 unmatched_code:") {
		t.Fatalf("TTY stderr 错误明细不符: %q", errTTY.String())
	}

	// WriteReportFile 拒绝为不存在的根目录凭空建目录。
	missingRoot := filepath.Join(t.TempDir(), "typo_dir")
	if err := reporter.WriteReportFile(missingRoot, rr); err == nil {
		t.Fatalf("不存在的根目录不应允许 WriteReportFile")
	}
	if _, err := os.Stat(missingRoot); !os.IsNotExist(err) {
		t.Fatalf("WriteReportFile 绝不可凭空创建不存在的根目录")
	}
}
