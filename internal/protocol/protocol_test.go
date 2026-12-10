package protocol_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

func TestFixedContractEnumValues(t *testing.T) {
	wantErrCodes := map[protocol.ErrorCode]string{
		protocol.ErrUnmatchedCode:     "unmatched_code",
		protocol.ErrFetchFailed:       "fetch_failed",
		protocol.ErrParseFailed:       "parse_failed",
		protocol.ErrTargetConflict:    "target_conflict",
		protocol.ErrIOFailed:          "io_failed",
		protocol.ErrMoveFailed:        "move_failed",
		protocol.ErrConfigNotFound:    "config_not_found",
		protocol.ErrConfigInvalid:     "config_invalid",
		protocol.ErrConfigMissingPath: "config_missing_path",
	}
	for got, want := range wantErrCodes {
		if string(got) != want {
			t.Errorf("ErrorCode = %q, want %q", got, want)
		}
	}

	if string(protocol.ReportProcessed) != "processed" ||
		string(protocol.ReportSkipped) != "skipped" ||
		string(protocol.ReportFailed) != "failed" ||
		string(protocol.ReportUnmatched) != "unmatched" {
		t.Fatalf("ReportItemStatus 枚举值不符合契约")
	}

	if string(protocol.FilePlanned) != "planned" ||
		string(protocol.FileMoved) != "moved" ||
		string(protocol.FileRolledBack) != "rolled_back" ||
		string(protocol.FileFailed) != "failed" {
		t.Fatalf("FileState 枚举值不符合契约")
	}

	if string(protocol.AttemptStageFetch) != "fetch" ||
		string(protocol.AttemptStageParse) != "parse" ||
		string(protocol.AttemptStageOK) != "ok" {
		t.Fatalf("AttemptStage 枚举值不符合契约")
	}
}

func TestEnvelopeAndPipelineMessagesContract(t *testing.T) {
	asset := protocol.FileAsset{AbsPath: "/data/in/CAWD-895.MP4", RelPath: "in/CAWD-895.MP4"}

	assertRoundTrip(t, "ScanRequest", protocol.ScanRequest{RootDir: "/data", ExcludeDirs: []string{"temp"}})
	assertRoundTrip(t, "ScanResult", protocol.OK(protocol.ScanResult{Files: []protocol.FileAsset{asset}}))
	assertRoundTrip(t, "ResolveRequest", protocol.ResolveRequest{Files: []protocol.FileAsset{asset}})
	assertRoundTrip(t, "ResolveResult", protocol.OK(protocol.ResolveResult{
		Units: []protocol.WorkUnit{{Code: "CAWD-895", Sources: []protocol.FileAsset{asset}}},
		Unresolved: []protocol.UnresolvedAsset{
			{Source: asset, Reason: protocol.UnresolvedNoMatch},
			{Source: asset, Reason: protocol.UnresolvedAmbiguous, Candidates: []string{"CAWD-895", "STARS-123"}},
		},
	}))

	plan := protocol.UnitChangePlan{
		Code:      "CAWD-895",
		TargetDir: "/data/out/CAWD-895",
		Ops: []protocol.ArtifactOp{
			{Op: protocol.OpRenderNFO, TargetAbs: "/data/out/CAWD-895/CAWD-895.nfo"},
			{Op: protocol.OpDownloadFanart, TargetAbs: "/data/out/CAWD-895/fanart.jpg"},
			{Op: protocol.OpCropPosterFromStagedFanart, TargetAbs: "/data/out/CAWD-895/poster.jpg"},
			{Op: protocol.OpCropPosterFromLocalFanart, TargetAbs: "/data/out/CAWD-895/poster.jpg", ExistingFanartAbs: "/data/out/CAWD-895/fanart.jpg"},
		},
		Moves: []protocol.FileMove{{Src: asset, DstAbs: "/data/out/CAWD-895/CAWD-895.MP4", DstRel: "out/CAWD-895/CAWD-895.MP4"}},
	}
	assertRoundTrip(t, "PlanRequest", protocol.PlanRequest{WorkspaceRoot: "/data", Unit: protocol.WorkUnit{Code: "CAWD-895", Sources: []protocol.FileAsset{asset}}})
	assertRoundTrip(t, "UnitChangePlan", protocol.OK(plan))

	assertRoundTrip(t, "MetadataRequest", protocol.MetadataRequest{
		Code:          "CAWD-895",
		ProviderChain: []string{"javbus", "javdb"},
		CachePolicy:   protocol.CacheReadOnly,
	})

	meta := protocol.WorkMetadata{
		Code:           "CAWD-895",
		ProviderUsed:   "javdb",
		Website:        "https://javdb.com/v/abc",
		Title:          "Sample Title",
		Director:       "Director A",
		Studio:         "Studio A",
		Label:          "Label A",
		Series:         "Series A",
		ReleaseDate:    "2026-01-15",
		Year:           2026,
		RuntimeMinutes: 120,
		Rating:         &protocol.Rating{Value: 4.39, Votes: 1158},
		Actors:         []string{"Actor A"},
		Genres:         []string{"Genre A"},
		Tags:           []string{"Tag A"},
		CoverURL:       "https://example.com/cover.jpg",
		Fanart: &protocol.RemoteResource{
			URL:     "https://example.com/fanart.jpg",
			Headers: map[string]string{"Referer": "https://www.javbus.com/CAWD-895", "Cookie": "age=verified"},
		},
	}

	okEnv := protocol.OK(protocol.MetadataResult{
		Metadata: &meta,
		Attempts: []protocol.ProviderAttempt{{Provider: "javdb", Stage: protocol.AttemptStageOK}},
	})
	assertRoundTrip(t, "OK", okEnv)
	assertRawKeys(t, "OK Envelope", okEnv, []string{"status", "payload"})

	failEnv := protocol.Fail[protocol.UnitChangePlan](protocol.Diagnostic{
		Code:    protocol.ErrTargetConflict,
		Message: "out/CAWD-895 不是目录",
	})
	assertRoundTrip(t, "Fail", failEnv)
	assertRawKeys(t, "Fail Envelope", failEnv, []string{"status", "diagnostic"})

	partialEnv := protocol.FailWithPayload(
		protocol.Diagnostic{Code: protocol.ErrMoveFailed, Message: "跨盘移动失败"},
		protocol.CommitReceipt{
			Files: []protocol.FileResult{
				{Src: "in/a.mp4", Dst: "out/CAWD-895/a.mp4", Status: protocol.FileRolledBack},
				{Src: "in/b.mp4", Dst: "out/CAWD-895/b.mp4", Status: protocol.FileFailed},
				{Src: "in/c.mp4", Dst: "out/CAWD-895/c.mp4", Status: protocol.FilePlanned},
			},
		},
	)
	assertRoundTrip(t, "FailWithPayload", partialEnv)
	assertRawKeys(t, "FailWithPayload Envelope", partialEnv, []string{"status", "payload", "diagnostic"})

	staged := protocol.StagedArtifact{
		StagedAbs: "/data/cache/.staging/run-1/CAWD-895/CAWD-895.nfo",
		TargetAbs: "/data/out/CAWD-895/CAWD-895.nfo",
	}
	assertRoundTrip(t, "MaterializeRequest", protocol.MaterializeRequest{
		StagingDir: "/data/cache/.staging/run-1/CAWD-895",
		Ops:        plan.Ops[:1],
		Metadata:   &meta,
	})
	assertRoundTrip(t, "MaterializeResult", protocol.OK(protocol.MaterializeResult{Artifacts: []protocol.StagedArtifact{staged}}))
	assertRoundTrip(t, "CommitRequest", protocol.CommitRequest{
		TargetDir: "/data/out/CAWD-895",
		Artifacts: []protocol.StagedArtifact{staged},
		Moves:     plan.Moves,
	})
}

func TestUnitChangePlanDerivatives(t *testing.T) {
	cases := []struct {
		name        string
		plan        protocol.UnitChangePlan
		wantNoOp    bool
		wantReqMeta bool
	}{
		{
			name:        "完全齐备无操作",
			plan:        protocol.UnitChangePlan{Code: "CAWD-895"},
			wantNoOp:    true,
			wantReqMeta: false,
		},
		{
			name: "仅移动视频无需抓元数据",
			plan: protocol.UnitChangePlan{
				Code:  "CAWD-895",
				Moves: []protocol.FileMove{{DstRel: "out/CAWD-895/a.mp4"}},
			},
			wantNoOp:    false,
			wantReqMeta: false,
		},
		{
			name: "仅从本地 fanart 裁切 poster 无需抓元数据",
			plan: protocol.UnitChangePlan{
				Code: "CAWD-895",
				Ops: []protocol.ArtifactOp{{
					Op:                protocol.OpCropPosterFromLocalFanart,
					TargetAbs:         "/data/out/CAWD-895/poster.jpg",
					ExistingFanartAbs: "/data/out/CAWD-895/fanart.jpg",
				}},
			},
			wantNoOp:    false,
			wantReqMeta: false,
		},
		{
			name: "需渲染 NFO 时必须抓元数据",
			plan: protocol.UnitChangePlan{
				Code: "CAWD-895",
				Ops:  []protocol.ArtifactOp{{Op: protocol.OpRenderNFO, TargetAbs: "/data/out/CAWD-895/CAWD-895.nfo"}},
			},
			wantNoOp:    false,
			wantReqMeta: true,
		},
		{
			name: "组合下载 fanart 与暂存裁切 poster",
			plan: protocol.UnitChangePlan{
				Code: "CAWD-895",
				Ops: []protocol.ArtifactOp{
					{Op: protocol.OpDownloadFanart, TargetAbs: "/data/out/CAWD-895/fanart.jpg"},
					{Op: protocol.OpCropPosterFromStagedFanart, TargetAbs: "/data/out/CAWD-895/poster.jpg"},
				},
			},
			wantNoOp:    false,
			wantReqMeta: true,
		},
		{
			name: "组合渲染 NFO 与本地裁切 poster 且含视频移动",
			plan: protocol.UnitChangePlan{
				Code: "CAWD-895",
				Ops: []protocol.ArtifactOp{
					{Op: protocol.OpRenderNFO, TargetAbs: "/data/out/CAWD-895/CAWD-895.nfo"},
					{Op: protocol.OpCropPosterFromLocalFanart, TargetAbs: "/data/out/CAWD-895/poster.jpg", ExistingFanartAbs: "/data/out/CAWD-895/fanart.jpg"},
				},
				Moves: []protocol.FileMove{{DstRel: "out/CAWD-895/a.mp4"}},
			},
			wantNoOp:    false,
			wantReqMeta: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.plan.IsNoOp(); got != tc.wantNoOp {
				t.Errorf("IsNoOp() = %v, want %v", got, tc.wantNoOp)
			}
			if got := tc.plan.RequiresMetadata(); got != tc.wantReqMeta {
				t.Errorf("RequiresMetadata() = %v, want %v", got, tc.wantReqMeta)
			}
		})
	}
}

func TestFileAssetFilename(t *testing.T) {
	cases := []struct {
		name  string
		asset protocol.FileAsset
		want  string
	}{
		{"正常子目录相对路径", protocol.FileAsset{AbsPath: "/data/in/CAWD-895.MP4", RelPath: "in/CAWD-895.MP4"}, "CAWD-895.MP4"},
		{"根目录文件", protocol.FileAsset{RelPath: "cawd-895.mkv"}, "cawd-895.mkv"},
		{"多层嵌套与多点中文名", protocol.FileAsset{RelPath: "a/b/c/中文.CAWD.895.mp4"}, "中文.CAWD.895.mp4"},
		{"RelPath 为空时回退 AbsPath", protocol.FileAsset{AbsPath: "/data/in/CAWD-895.avi"}, "CAWD-895.avi"},
		{"Windows 反斜杠路径", protocol.FileAsset{RelPath: `in\sub\CAWD-895.mp4`}, "CAWD-895.mp4"},
		{"双空返回空串", protocol.FileAsset{}, ""},
		{"点目录返回空串", protocol.FileAsset{RelPath: "."}, ""},
		{"父目录返回空串", protocol.FileAsset{RelPath: ".."}, ""},
		{"尾斜杠目录返回空串", protocol.FileAsset{RelPath: "in/dir/"}, ""},
		{"根路径返回空串", protocol.FileAsset{AbsPath: "/"}, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.asset.Filename(); got != tc.want {
				t.Errorf("Filename() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTelemetryEventContract(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	tsLocal := time.Date(2026, 12, 11, 10, 0, 0, 0, loc)
	tsUTC := tsLocal.UTC()

	events := []protocol.TelemetryEvent{
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryRunStarted,
			RunStarted: &protocol.RunStartedData{
				Path:          "/data/videos",
				DryRun:        true,
				ProviderChain: []string{"javbus", "javdb"},
				Concurrency:   4,
				Proxy:         &protocol.ProxySummary{Scheme: "http", Host: "127.0.0.1:8080", HasAuth: true},
				ExcludeDirs:   []string{"temp"},
			},
		},
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryCatalogBuilt,
			CatalogBuilt: &protocol.CatalogBuiltData{
				TotalFiles:      12,
				MatchedUnits:    5,
				UnmatchedFiles:  2,
				ScanDurationMS:  15,
				GroupDurationMS: 4,
			},
		},
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryPlansCompiled,
			PlansCompiled: &protocol.PlansCompiledData{
				TotalUnits:   4,
				FailedUnits:  1,
				NeedMetadata: 3,
				NeedNFO:      3,
				NeedFanart:   2,
				NeedPoster:   4,
				TotalMoves:   8,
				Workers:      4,
				DurationMS:   6,
			},
		},
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryUnitStageChanged,
			UnitStageChanged: &protocol.UnitStageChangedData{
				Code:     "CAWD-895",
				Stage:    protocol.UnitStageMetadata,
				Provider: "javbus",
			},
		},
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryUnitFinished,
			UnitFinished: &protocol.UnitFinishedData{
				Index: 1,
				Total: 4,
				Item: protocol.ReportItem{
					Code:      "CAWD-895",
					Status:    protocol.ReportFailed,
					ErrorCode: protocol.ErrFetchFailed,
					ErrorMsg:  "抓取失败",
				},
				DurationMS: 420,
			},
		},
		{
			TimestampUTC: tsLocal,
			Type:         protocol.TelemetryRunFinished,
			RunFinished: &protocol.RunFinishedData{
				Summary:     protocol.ReportSummary{Processed: 2, Failed: 1},
				Interrupted: true,
				DurationMS:  5300,
			},
		},
	}

	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("%s marshal 失败: %v", ev.Type, err)
		}
		rawStr := string(b)
		if !strings.Contains(rawStr, `"timestamp_utc":"2026-12-11T02:00:00Z"`) {
			t.Fatalf("%s 未强制转换为 UTC Z: %s", ev.Type, rawStr)
		}

		// 验证 type 值与对应 JSON 载荷键名严格 1:1 一致。
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s unmarshal map 失败: %v", ev.Type, err)
		}
		if _, ok := m[string(ev.Type)]; !ok {
			t.Fatalf("事件类型 %q 与 JSON 载荷键名不一致: %s", ev.Type, rawStr)
		}

		// 验证嵌套在 UnitFinished 里的 ReportItem 空数组也编码为 [] 而非 null。
		if ev.Type == protocol.TelemetryUnitFinished {
			if strings.Contains(rawStr, "null") {
				t.Fatalf("UnitFinished 内嵌 ReportItem 存在 null 数组: %s", rawStr)
			}
			if ev.UnitFinished.Item.Attempts != nil {
				t.Fatalf("MarshalJSON 不应篡改内嵌 ReportItem 原切片")
			}
		}

		// 验证反序列化往返（比较 UTC 时间）。
		var got protocol.TelemetryEvent
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("%s 反序列化失败: %v", ev.Type, err)
		}
		if !got.TimestampUTC.Equal(tsUTC) {
			t.Fatalf("%s TimestampUTC 不一致: got=%v want=%v", ev.Type, got.TimestampUTC, tsUTC)
		}
	}
}

func TestRunReportJSONContract(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	started := time.Date(2026, 12, 11, 10, 0, 0, 123456789, loc)
	finished := time.Date(2026, 12, 11, 10, 5, 0, 0, loc)

	// 1. 零值结构体与空指针安全序列化。
	zeroBytes, err := json.Marshal(protocol.RunReport{})
	if err != nil {
		t.Fatalf("marshal zero RunReport 失败: %v", err)
	}
	if strings.Contains(string(zeroBytes), "null") || !strings.Contains(string(zeroBytes), `"items":[]`) {
		t.Fatalf("零值 RunReport 序列化不符合契约: %s", string(zeroBytes))
	}
	var nilPtr *protocol.RunReport
	if b, err := json.Marshal(nilPtr); err != nil || string(b) != "null" {
		t.Fatalf("nil *RunReport 期望为 null, got=(%s, %v)", string(b), err)
	}

	// 2. 完整报告（含 processed、unmatched、failed 合成条目与纳秒 UTC 时间）。
	orig := protocol.RunReport{
		Path:       "/data/videos",
		DryRun:     false,
		StartedAt:  started,
		FinishedAt: finished,
		Summary:    protocol.ReportSummary{Processed: 1, Unmatched: 1, Failed: 1},
		Items: []protocol.ReportItem{
			{
				Code:              "CAWD-895",
				ProviderRequested: "javbus",
				ProviderUsed:      "javdb",
				Website:           "https://javdb.com/v/abc",
				Status:            protocol.ReportProcessed,
				Attempts: []protocol.ProviderAttempt{
					{Provider: "javbus", Stage: protocol.AttemptStageFetch, ErrorCode: protocol.ErrFetchFailed, ErrorMsg: "HTTP 403"},
					{Provider: "javdb", Stage: protocol.AttemptStageOK},
				},
				Files: []protocol.FileResult{
					{Src: "in/CAWD-895.mp4", Dst: "out/CAWD-895/CAWD-895.mp4", Status: protocol.FileMoved},
				},
			},
			{
				Code:       "",
				Status:     protocol.ReportUnmatched,
				ErrorCode:  protocol.ErrUnmatchedCode,
				ErrorMsg:   "解析到多个不同 CODE",
				Candidates: []string{"CAWD-895", "STARS-123"},
				Files: []protocol.FileResult{
					{Src: "in/dup.mp4", Dst: "", Status: protocol.FileFailed},
				},
			},
			{
				Code:      "",
				Status:    protocol.ReportFailed,
				ErrorCode: protocol.ErrConfigInvalid,
				ErrorMsg:  "配置文件无效",
			},
		},
	}

	b, err := json.Marshal(&orig)
	if err != nil {
		t.Fatalf("marshal *RunReport 失败: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, `"started_at":"2026-12-11T02:00:00.123456789Z"`) {
		t.Fatalf("started_at 未保留精度并规范为 UTC Z: %s", s)
	}
	if !strings.Contains(s, `"finished_at":"2026-12-11T02:05:00Z"`) {
		t.Fatalf("finished_at 未规范为 UTC Z: %s", s)
	}

	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("unmarshal raw map 失败: %v", err)
	}
	assertExactKeys(t, "RunReport", raw, []string{"path", "dry_run", "started_at", "finished_at", "summary", "items"})
	assertExactKeys(t, "Summary", raw["summary"].(map[string]any), []string{"processed", "skipped", "failed", "unmatched"})

	items := raw["items"].([]any)
	first := items[0].(map[string]any)
	assertExactKeys(t, "ReportItem", first, []string{
		"code", "provider_requested", "provider_used", "website",
		"status", "error_code", "error_msg", "attempts", "candidates", "files",
	})
	assertExactKeys(t, "ProviderAttempt", first["attempts"].([]any)[0].(map[string]any), []string{
		"provider", "stage", "error_code", "error_msg",
	})
	assertExactKeys(t, "FileResult", first["files"].([]any)[0].(map[string]any), []string{
		"src", "dst", "status",
	})

	// 合成配置错误条目的三个切片均输出空数组，且不修改原对象。
	third := items[2].(map[string]any)
	for _, field := range []string{"attempts", "candidates", "files"} {
		arr, ok := third[field].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("字段 %s 必须编码为空数组 [], got=%#v", field, third[field])
		}
	}
	if orig.Items[2].Attempts != nil || orig.Items[2].Candidates != nil || orig.Items[2].Files != nil {
		t.Fatalf("MarshalJSON 不应篡改原结构体内部切片")
	}

	// 反序列化往返一致性检查。
	var decoded protocol.RunReport
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal RunReport 失败: %v", err)
	}
	if decoded.Path != orig.Path || decoded.Summary != orig.Summary || len(decoded.Items) != 3 {
		t.Fatalf("RunReport 往返字段不一致: %#v", decoded)
	}
}

func TestParseCode(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"CAWD-895", "CAWD-895", true},
		{"  AB-12 ", "AB-12", true},
		{"ABCDEF-12345", "ABCDEF-12345", true},
		{"cawd-895", "", false},
		{"Cawd-895", "", false},
		{"A-123", "", false},
		{"ABCDEFG-123", "", false},
		{"CAWD-1", "", false},
		{"CAWD-123456", "", false},
		{"CAWD895", "", false},
		{"CAWD_895", "", false},
		{"CAWD.895", "", false},
		{"../CAWD-895", "", false},
		{"CAWD-895\nSTARS-123", "", false},
		{"ＣＡＷＤ-８９５", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := protocol.ParseCode(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseCode(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func assertRoundTrip[T any](t *testing.T, name string, in T) {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("%s: marshal 失败: %v", name, err)
	}
	var got T
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("%s: unmarshal 失败: %v", name, err)
	}
	if !reflect.DeepEqual(in, got) {
		t.Fatalf("%s: JSON 往返不一致\nwant=%#v\ngot =%#v", name, in, got)
	}
}

func assertRawKeys(t *testing.T, name string, v any, want []string) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("%s marshal 失败: %v", name, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s unmarshal map 失败: %v", name, err)
	}
	assertExactKeys(t, name, m, want)
}

func assertExactKeys(t *testing.T, name string, m map[string]any, want []string) {
	t.Helper()
	if len(m) != len(want) {
		t.Fatalf("%s 键数量不匹配: got=%v want=%v", name, m, want)
	}
	for _, k := range want {
		if _, ok := m[k]; !ok {
			t.Fatalf("%s 缺少键 %q: got=%v", name, k, m)
		}
	}
}
