package orchestrator

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/John-Robertt/AVMC/internal/pipeline/committer"
	"github.com/John-Robertt/AVMC/internal/pipeline/materializer"
	"github.com/John-Robertt/AVMC/internal/pipeline/metadata"
	"github.com/John-Robertt/AVMC/internal/pipeline/planner"
	"github.com/John-Robertt/AVMC/internal/pipeline/resolver"
	"github.com/John-Robertt/AVMC/internal/pipeline/scanner"
	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/service/reporter"
)

// Config 是 orchestrator 装配整条管道所需的最小无冗余运行配置。
type Config struct {
	WorkspaceRoot string
	Apply         bool
	ProviderChain []string
	Concurrency   int
	ExcludeDirs   []string
	ProxyURL      string
	ImageProxy    bool
	JavDBBaseURL  string
}

// EmitFunc 是单向遥测事件接收回调；为 nil 时静默运行。
type EmitFunc func(protocol.TelemetryEvent)

// Run 串联 scanner -> resolver -> planner -> [metadata -> (dry-run合拢 / materializer -> committer)] -> reporter，
// 管理并发池、暂存目录生命周期清理与上下文取消排空，并返回稳定排序后的 RunReport。
func Run(ctx context.Context, cfg Config, emit EmitFunc) protocol.RunReport {
	if ctx == nil {
		ctx = context.Background()
	}

	startedAt := time.Now().UTC()
	runStartMono := time.Now()
	cfg.WorkspaceRoot = strings.TrimSpace(cfg.WorkspaceRoot)
	var rootAbsErr error
	if cfg.WorkspaceRoot != "" {
		if abs, err := filepath.Abs(cfg.WorkspaceRoot); err == nil {
			cfg.WorkspaceRoot = abs
		} else {
			rootAbsErr = err
		}
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 1
	}
	providerRequested := ""
	if len(cfg.ProviderChain) > 0 {
		providerRequested = strings.ToLower(strings.TrimSpace(cfg.ProviderChain[0]))
	}

	var emitMu sync.Mutex
	send := func(ev protocol.TelemetryEvent) {
		if emit == nil {
			return
		}
		if ev.TimestampUTC.IsZero() {
			ev.TimestampUTC = time.Now().UTC()
		}
		emitMu.Lock()
		emit(ev)
		emitMu.Unlock()
	}

	finish := func(items []protocol.ReportItem, fatalDiag *protocol.Diagnostic, interrupted bool) protocol.RunReport {
		rr := reporter.Finalize(protocol.RunReport{
			Path:       cfg.WorkspaceRoot,
			DryRun:     !cfg.Apply,
			StartedAt:  startedAt,
			FinishedAt: time.Now().UTC(),
			Items:      items,
		})
		send(protocol.TelemetryEvent{
			Type: protocol.TelemetryRunFinished,
			RunFinished: &protocol.RunFinishedData{
				Summary:     rr.Summary,
				Interrupted: interrupted,
				Diagnostic:  fatalDiag,
				DurationMS:  time.Since(runStartMono).Milliseconds(),
			},
		})
		return rr
	}

	failFatal := func(code protocol.ErrorCode, msg string) protocol.RunReport {
		diag := protocol.Diagnostic{Code: code, Message: msg}
		return finish([]protocol.ReportItem{reporter.SyntheticFailedItem(diag.Code, diag.Message)}, &diag, false)
	}

	send(protocol.TelemetryEvent{
		Type: protocol.TelemetryRunStarted,
		RunStarted: &protocol.RunStartedData{
			Path:          cfg.WorkspaceRoot,
			DryRun:        !cfg.Apply,
			ProviderChain: append([]string(nil), cfg.ProviderChain...),
			Concurrency:   cfg.Concurrency,
			Proxy:         summarizeProxy(cfg.ProxyURL),
			ImageProxy:    cfg.ImageProxy,
			JavDBBaseURL:  redactURLForDisplay(cfg.JavDBBaseURL),
			ExcludeDirs:   append([]string(nil), cfg.ExcludeDirs...),
		},
	})

	if cfg.WorkspaceRoot == "" {
		return failFatal(protocol.ErrConfigInvalid, "workspace_root 不能为空")
	}
	if rootAbsErr != nil {
		return failFatal(protocol.ErrConfigInvalid, fmt.Sprintf("解析 workspace_root 绝对路径失败：%v", rootAbsErr))
	}

	// 按模块边界拆发配置：metadata 使用代理与 JavDB 入口；materializer 仅在 image_proxy=true 时启用图片代理。
	metaFetcher, err := metadata.New(metadata.Config{
		WorkspaceRoot: cfg.WorkspaceRoot,
		ProxyURL:      cfg.ProxyURL,
		JavDBBaseURL:  cfg.JavDBBaseURL,
	})
	if err != nil {
		return failFatal(protocol.ErrConfigInvalid, fmt.Sprintf("初始化 metadata 客户端失败：%v", err))
	}

	var matRunner *materializer.Runner
	if cfg.Apply {
		imageProxyURL := ""
		if cfg.ImageProxy {
			if strings.TrimSpace(cfg.ProxyURL) == "" {
				return failFatal(protocol.ErrConfigInvalid, "image_proxy=true 时必须配置非空的 proxy.url")
			}
			imageProxyURL = cfg.ProxyURL
		}
		matRunner, err = materializer.New(materializer.Config{ImageProxyURL: imageProxyURL})
		if err != nil {
			return failFatal(protocol.ErrConfigInvalid, fmt.Sprintf("初始化图片下载客户端失败：%v", err))
		}
	}

	if ctx.Err() != nil {
		return finish(nil, nil, true)
	}

	// 阶段 1：scanner 发现视频文件。
	scanStart := time.Now()
	scanEnv := scanner.Run(protocol.ScanRequest{
		RootDir:     cfg.WorkspaceRoot,
		ExcludeDirs: cfg.ExcludeDirs,
	})
	scanDur := time.Since(scanStart)
	if scanEnv.Status == protocol.StatusFailed || scanEnv.Payload == nil {
		diag := diagOrFallback(scanEnv.Diagnostic, protocol.ErrIOFailed, "扫描目录失败")
		return failFatal(diag.Code, diag.Message)
	}

	if ctx.Err() != nil {
		return finish(nil, nil, true)
	}

	// 阶段 2：resolver 识别编号、归组并分流未匹配文件。
	groupStart := time.Now()
	resolveEnv := resolver.Run(protocol.ResolveRequest{Files: scanEnv.Payload.Files})
	groupDur := time.Since(groupStart)
	if resolveEnv.Status == protocol.StatusFailed || resolveEnv.Payload == nil {
		diag := diagOrFallback(resolveEnv.Diagnostic, protocol.ErrIOFailed, "编号归组失败")
		return failFatal(diag.Code, diag.Message)
	}

	units := resolveEnv.Payload.Units
	unresolved := resolveEnv.Payload.Unresolved
	send(protocol.TelemetryEvent{
		Type: protocol.TelemetryCatalogBuilt,
		CatalogBuilt: &protocol.CatalogBuiltData{
			TotalFiles:      len(scanEnv.Payload.Files),
			MatchedUnits:    len(units),
			UnmatchedFiles:  len(unresolved),
			ScanDurationMS:  scanDur.Milliseconds(),
			GroupDurationMS: groupDur.Milliseconds(),
		},
	})

	items := make([]protocol.ReportItem, 0, len(units)+len(unresolved))
	for _, u := range unresolved {
		items = append(items, reporter.UnresolvedItem(u))
	}

	if ctx.Err() != nil {
		return finish(items, nil, true)
	}

	// 阶段 3：planner 检视目标目录现状、预检冲突与跨盘，并编译变更计划。
	planStart := time.Now()
	plans := make([]protocol.UnitChangePlan, 0, len(units))
	var (
		planFailedUnits int
		needMetadata    int
		needNFO         int
		needFanart      int
		needPoster      int
		totalMoves      int
		hasAnyOps       bool
	)
	for _, unit := range units {
		if ctx.Err() != nil {
			return finish(items, nil, true)
		}
		planEnv := planner.Run(protocol.PlanRequest{
			WorkspaceRoot: cfg.WorkspaceRoot,
			Unit:          unit,
		})
		if planEnv.Status == protocol.StatusFailed || planEnv.Payload == nil {
			planFailedUnits++
			diag := diagOrFallback(planEnv.Diagnostic, protocol.ErrIOFailed, "规划阶段失败")
			items = append(items, reporter.PlanFailedItem(providerRequested, unit, diag))
			continue
		}
		plan := *planEnv.Payload
		plans = append(plans, plan)
		if plan.RequiresMetadata() {
			needMetadata++
		}
		if len(plan.Ops) > 0 {
			hasAnyOps = true
		}
		for _, op := range plan.Ops {
			switch op.Op {
			case protocol.OpRenderNFO:
				needNFO++
			case protocol.OpDownloadFanart:
				needFanart++
			case protocol.OpCropPosterFromStagedFanart, protocol.OpCropPosterFromLocalFanart:
				needPoster++
			}
		}
		totalMoves += len(plan.Moves)
	}
	planDur := time.Since(planStart)
	workerCount := min(cfg.Concurrency, len(plans))

	send(protocol.TelemetryEvent{
		Type: protocol.TelemetryPlansCompiled,
		PlansCompiled: &protocol.PlansCompiledData{
			TotalUnits:   len(plans),
			FailedUnits:  planFailedUnits,
			NeedMetadata: needMetadata,
			NeedNFO:      needNFO,
			NeedFanart:   needFanart,
			NeedPoster:   needPoster,
			TotalMoves:   totalMoves,
			Workers:      workerCount,
			DurationMS:   planDur.Milliseconds(),
		},
	})

	if len(plans) == 0 {
		return finish(items, nil, ctx.Err() != nil)
	}

	// 暂存目录生命周期归口 orchestrator 管理：
	// 仅在存在待生产算子且 .staging 不存在或确为真实目录时提前占位 <run_id> 目录，
	// 既避免多进程并行 apply 误删共享父目录，也绝不删除或穿透用户已有的普通文件或符号链接。
	var stagingRoot, runStagingDir string
	if cfg.Apply && hasAnyOps {
		stagingRoot = filepath.Join(cfg.WorkspaceRoot, "cache", ".staging")
		runID := fmt.Sprintf("%s-%d-%06x", startedAt.Format("20060102T150405.000000000Z"), os.Getpid(), rand.Uint32()&0xffffff)
		runStagingDir = filepath.Join(stagingRoot, runID)
		fi, statErr := os.Lstat(stagingRoot)
		if os.IsNotExist(statErr) || (statErr == nil && fi.IsDir()) {
			if mkErr := os.MkdirAll(runStagingDir, 0o755); mkErr == nil {
				defer func() {
					_ = os.RemoveAll(runStagingDir)
					// 仅在 .staging 仍为真实空目录时回收。
					if sfi, err := os.Lstat(stagingRoot); err == nil && sfi.IsDir() {
						_ = os.Remove(stagingRoot)
					}
				}()
			}
		}
	}

	// 阶段 4-6：按作品编号隔离的并发工作池。
	type unitOutcome struct {
		item protocol.ReportItem
		dur  time.Duration
	}

	jobs := make(chan protocol.UnitChangePlan)
	results := make(chan unitOutcome, len(plans))

	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for plan := range jobs {
				if ctx.Err() != nil {
					return
				}
				oneStart := time.Now()
				item, cancelled := executeUnit(ctx, cfg, providerRequested, plan, metaFetcher, matRunner, runStagingDir, send)
				if cancelled {
					continue
				}
				results <- unitOutcome{
					item: item,
					dur:  time.Since(oneStart),
				}
			}
		}()
	}

	go func() {
		defer func() {
			close(jobs)
			wg.Wait()
			close(results)
		}()
		for _, plan := range plans {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case jobs <- plan:
			}
		}
	}()

	done := 0
	for res := range results {
		done++
		items = append(items, res.item)
		send(protocol.TelemetryEvent{
			Type: protocol.TelemetryUnitFinished,
			UnitFinished: &protocol.UnitFinishedData{
				Index:      done,
				Total:      len(plans),
				Item:       res.item,
				DurationMS: res.dur.Milliseconds(),
			},
		})
	}

	return finish(items, nil, ctx.Err() != nil)
}

func executeUnit(
	ctx context.Context,
	cfg Config,
	providerRequested string,
	plan protocol.UnitChangePlan,
	metaFetcher *metadata.Fetcher,
	matRunner *materializer.Runner,
	runStagingDir string,
	send func(protocol.TelemetryEvent),
) (protocol.ReportItem, bool) {
	item := protocol.ReportItem{
		Code:              plan.Code,
		ProviderRequested: providerRequested,
		Status:            protocol.ReportProcessed,
		Files:             reporter.FilesFromMoves(plan.Moves, protocol.FilePlanned),
	}

	if plan.IsNoOp() {
		item.Status = protocol.ReportSkipped
		return item, false
	}

	stageEntered := false
	emitCancelledIfNeeded := func() {
		if stageEntered {
			send(protocol.TelemetryEvent{
				Type: protocol.TelemetryUnitStageChanged,
				UnitStageChanged: &protocol.UnitStageChangedData{
					Code:  plan.Code,
					Stage: protocol.UnitStageCancelled,
				},
			})
		}
	}

	// 1. 按需获取元数据（dry-run 只读缓存，apply 读写缓存）。
	var meta *protocol.WorkMetadata
	if plan.RequiresMetadata() {
		if ctx.Err() != nil {
			return protocol.ReportItem{}, true
		}
		stageEntered = true
		send(protocol.TelemetryEvent{
			Type: protocol.TelemetryUnitStageChanged,
			UnitStageChanged: &protocol.UnitStageChangedData{
				Code:     plan.Code,
				Stage:    protocol.UnitStageMetadata,
				Provider: providerRequested,
			},
		})

		policy := protocol.CacheReadOnly
		if cfg.Apply {
			policy = protocol.CacheReadWrite
		}
		metaEnv := metaFetcher.Fetch(ctx, protocol.MetadataRequest{
			Code:          plan.Code,
			ProviderChain: cfg.ProviderChain,
			CachePolicy:   policy,
		})
		if metaEnv.Payload != nil && len(metaEnv.Payload.Attempts) > 0 {
			item.Attempts = metaEnv.Payload.Attempts
		}
		if metaEnv.Status == protocol.StatusFailed || metaEnv.Payload == nil || metaEnv.Payload.Metadata == nil {
			diag := diagOrFallback(metaEnv.Diagnostic, protocol.ErrFetchFailed, "获取元数据失败")
			if diag.Canceled {
				emitCancelledIfNeeded()
				return protocol.ReportItem{}, true
			}
			item.Status = protocol.ReportFailed
			item.ErrorCode = diag.Code
			item.ErrorMsg = diag.Message
			// dry-run 保留已规划的 planned 状态；apply 禁止移动视频并标为 failed。
			if cfg.Apply {
				item.Files = reporter.FilesFromMoves(plan.Moves, protocol.FileFailed)
			}
			return item, false
		}
		meta = metaEnv.Payload.Metadata
		item.ProviderUsed = meta.ProviderUsed
		item.Website = meta.Website
	}

	// 2. dry-run 合拢：不生产制品、不触碰磁盘，直接输出规划结果。
	if !cfg.Apply {
		return item, false
	}

	// 3. apply — 暂存区生产衍生制品（如有算子），结束立即清理单作品暂存目录。
	var staged []protocol.StagedArtifact
	if len(plan.Ops) > 0 {
		if ctx.Err() != nil {
			emitCancelledIfNeeded()
			return protocol.ReportItem{}, true
		}
		stageEntered = true
		send(protocol.TelemetryEvent{
			Type: protocol.TelemetryUnitStageChanged,
			UnitStageChanged: &protocol.UnitStageChangedData{
				Code:  plan.Code,
				Stage: protocol.UnitStageMaterialize,
			},
		})

		unitStagingDir := filepath.Join(runStagingDir, plan.Code)
		defer os.RemoveAll(unitStagingDir)

		matEnv := matRunner.Run(ctx, protocol.MaterializeRequest{
			StagingDir: unitStagingDir,
			Ops:        plan.Ops,
			Metadata:   meta,
		})
		if matEnv.Status == protocol.StatusFailed || matEnv.Payload == nil {
			diag := diagOrFallback(matEnv.Diagnostic, protocol.ErrIOFailed, "生成配套制品失败")
			if diag.Canceled {
				emitCancelledIfNeeded()
				return protocol.ReportItem{}, true
			}
			item.Status = protocol.ReportFailed
			item.ErrorCode = diag.Code
			item.ErrorMsg = diag.Message
			item.Files = reporter.FilesFromMoves(plan.Moves, protocol.FileFailed)
			return item, false
		}
		staged = matEnv.Payload.Artifacts
	}

	// 4. apply — 进入磁盘提交临界区前做最后一次中断检查；一旦进入 committer，完整完成原子提交或回滚。
	if ctx.Err() != nil {
		emitCancelledIfNeeded()
		return protocol.ReportItem{}, true
	}
	stageEntered = true
	send(protocol.TelemetryEvent{
		Type: protocol.TelemetryUnitStageChanged,
		UnitStageChanged: &protocol.UnitStageChangedData{
			Code:  plan.Code,
			Stage: protocol.UnitStageCommit,
		},
	})

	commitEnv := committer.Run(protocol.CommitRequest{
		TargetDir: plan.TargetDir,
		Artifacts: staged,
		Moves:     plan.Moves,
	})
	if commitEnv.Payload != nil && commitEnv.Payload.Files != nil {
		item.Files = commitEnv.Payload.Files
	}
	if commitEnv.Status == protocol.StatusFailed {
		diag := diagOrFallback(commitEnv.Diagnostic, protocol.ErrIOFailed, "提交归档失败")
		item.Status = protocol.ReportFailed
		item.ErrorCode = diag.Code
		item.ErrorMsg = diag.Message
		if commitEnv.Payload == nil || commitEnv.Payload.Files == nil {
			item.Files = reporter.FilesFromMoves(plan.Moves, protocol.FileFailed)
		}
		return item, false
	}

	return item, false
}

func summarizeProxy(raw string) *protocol.ProxySummary {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "@") {
		return nil
	}
	return &protocol.ProxySummary{
		Scheme:  u.Scheme,
		Host:    u.Host,
		HasAuth: u.User != nil,
	}
}

func redactURLForDisplay(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u != nil && u.Host != "" && !strings.ContainsAny(u.Path+u.RawQuery+u.Fragment, "@") {
		return u.Redacted()
	}
	prefix := ""
	rest := raw
	if idx := strings.Index(raw, "://"); idx >= 0 {
		prefix = raw[:idx+3]
		rest = raw[idx+3:]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		return prefix + "***@" + rest[at+1:]
	}
	return raw
}

func diagOrFallback(d *protocol.Diagnostic, fallbackCode protocol.ErrorCode, fallbackMsg string) protocol.Diagnostic {
	if d != nil && d.Code != "" {
		return *d
	}
	return protocol.Diagnostic{Code: fallbackCode, Message: fallbackMsg}
}
