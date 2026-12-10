package presenter

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

const (
	defaultKeepaliveThreshold = 6 * time.Second
	defaultTickerInterval     = 2 * time.Second
)

// UI 订阅单向 TelemetryEvent 事件流，在交互式终端渲染生效配置、阶段汇总、单条结果与活跃心跳。
type UI struct {
	w io.Writer

	keepaliveThreshold time.Duration
	tickerInterval     time.Duration

	mu          sync.Mutex
	rootPath    string
	startedAt   time.Time
	lastPrinted time.Time
	finished    bool
	closed      bool

	total  int
	done   int
	ok     int
	fail   int
	skip   int
	active map[string]protocol.UnitStageChangedData

	stopCh        chan struct{}
	doneCh        chan struct{}
	tickerStarted bool
}

// New 创建绑定到指定输出流（通常为 TTY stderr）的终端进度展示器。
func New(w io.Writer) *UI {
	return &UI{
		w:                  w,
		keepaliveThreshold: defaultKeepaliveThreshold,
		tickerInterval:     defaultTickerInterval,
		active:             make(map[string]protocol.UnitStageChangedData),
	}
}

// Handle 消费一条强类型遥测事件并按需向终端输出进度；可安全被多个并发协程调用。
func (u *UI) Handle(ev protocol.TelemetryEvent) {
	if u == nil || u.w == nil {
		return
	}

	switch ev.Type {
	case protocol.TelemetryRunStarted:
		if ev.RunStarted != nil {
			u.handleRunStarted(ev.TimestampUTC, *ev.RunStarted)
		}
	case protocol.TelemetryCatalogBuilt:
		if ev.CatalogBuilt != nil {
			u.handleCatalogBuilt(*ev.CatalogBuilt)
		}
	case protocol.TelemetryPlansCompiled:
		if ev.PlansCompiled != nil {
			u.handlePlansCompiled(*ev.PlansCompiled)
		}
	case protocol.TelemetryUnitStageChanged:
		if ev.UnitStageChanged != nil {
			u.handleUnitStageChanged(*ev.UnitStageChanged)
		}
	case protocol.TelemetryUnitFinished:
		if ev.UnitFinished != nil {
			u.handleUnitFinished(*ev.UnitFinished)
		}
	case protocol.TelemetryRunFinished:
		if ev.RunFinished != nil {
			u.handleRunFinished(*ev.RunFinished)
		}
	}
}

// PrintLocations 在交互式运行结束后输出产物目录位置，复用 RunStarted 事件收到的根目录路径；
// 仅在 reportWritten 为 true 时输出 report.json 路径，避免落盘失败时给出误导指引。
func (u *UI) PrintLocations(reportWritten bool) {
	if u == nil || u.w == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.closed || u.rootPath == "" {
		return
	}
	if reportWritten {
		fmt.Fprintf(u.w, "report: %s\n", filepath.Join(u.rootPath, "cache", "report.json"))
	}
	fmt.Fprintf(u.w, "out: %s\n", filepath.Join(u.rootPath, "out"))
}

// Close 永久封口展示器并等待后台心跳协程彻底退出，确保返回后绝不再向输出流写入任何内容。
func (u *UI) Close() {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.closed = true
	u.finished = true
	doneCh := u.signalStopLocked()
	u.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}
}

func (u *UI) handleRunStarted(ts time.Time, d protocol.RunStartedData) {
	now := ts
	if now.IsZero() {
		now = time.Now()
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || u.finished {
		return
	}

	u.rootPath = strings.TrimSpace(d.Path)
	if u.startedAt.IsZero() {
		u.startedAt = time.Now()
	}

	mode := "dry-run"
	modeHint := " (不写入/不下载/不移动)"
	if !d.DryRun {
		mode = "apply"
		modeHint = ""
	}

	chain := strings.Join(d.ProviderChain, " -> ")
	if chain == "" {
		chain = "-"
	}

	fmt.Fprintf(u.w, "[%s] AVMC run (%s)\n", now.Local().Format("15:04:05"), mode)
	fmt.Fprintln(u.w, "配置（生效）:")
	fmt.Fprintf(u.w, "  path: %s\n", d.Path)
	fmt.Fprintf(u.w, "  mode: %s%s\n", mode, modeHint)
	fmt.Fprintf(u.w, "  provider: %s\n", chain)
	fmt.Fprintf(u.w, "  concurrency: %d\n", d.Concurrency)
	fmt.Fprintf(u.w, "  proxy: %s\n", formatProxySummary(d.Proxy))
	fmt.Fprintf(u.w, "  image_proxy: %s\n", onOff(d.ImageProxy))
	if strings.TrimSpace(d.JavDBBaseURL) != "" {
		fmt.Fprintf(u.w, "  javdb_base_url: %s\n", truncateRunes(d.JavDBBaseURL, 120))
	}
	fmt.Fprintf(u.w, "  exclude_dirs: %s + 固定排除 out/, cache/\n", formatStringListJSON(d.ExcludeDirs))

	fmt.Fprintln(u.w, "输出:")
	fmt.Fprintf(u.w, "  out: %s\n", filepath.Join(d.Path, "out"))
	fmt.Fprintf(u.w, "  cache: %s\n", filepath.Join(d.Path, "cache"))
	if !d.DryRun {
		fmt.Fprintf(u.w, "  report: %s\n", filepath.Join(d.Path, "cache", "report.json"))
	}
	fmt.Fprintln(u.w)
	u.lastPrinted = time.Now()
}

func (u *UI) handleCatalogBuilt(d protocol.CatalogBuiltData) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || u.finished {
		return
	}

	fmt.Fprintf(u.w, "扫描: files=%d unmatched=%d (%s)\n",
		d.TotalFiles, d.UnmatchedFiles, formatShortMS(d.ScanDurationMS),
	)
	fmt.Fprintf(u.w, "分组: codes=%d (%s)\n",
		d.MatchedUnits, formatShortMS(d.GroupDurationMS),
	)
	u.lastPrinted = time.Now()
}

func (u *UI) handlePlansCompiled(d protocol.PlansCompiledData) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || u.finished {
		return
	}

	failedPart := ""
	if d.FailedUnits > 0 {
		failedPart = fmt.Sprintf(" plan_failed=%d", d.FailedUnits)
	}
	fmt.Fprintf(u.w, "规划: items=%d%s need_scrape=%d need_nfo=%d need_fanart=%d need_poster=%d moves=%d (%s)\n",
		d.TotalUnits, failedPart, d.NeedMetadata, d.NeedNFO, d.NeedFanart, d.NeedPoster, d.TotalMoves, formatShortMS(d.DurationMS),
	)

	u.total = d.TotalUnits
	fmt.Fprintf(u.w, "执行: workers=%d total_items=%d\n\n", d.Workers, u.total)
	u.lastPrinted = time.Now()

	if u.total > 0 && !u.tickerStarted {
		u.startTickerLocked()
	}
}

func (u *UI) handleUnitStageChanged(d protocol.UnitStageChangedData) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || u.finished {
		return
	}

	if d.Stage == protocol.UnitStageCancelled {
		delete(u.active, d.Code)
		return
	}
	u.active[d.Code] = d
}

func (u *UI) handleUnitFinished(d protocol.UnitFinishedData) {
	var doneCh chan struct{}

	u.mu.Lock()
	if u.closed || u.finished {
		u.mu.Unlock()
		return
	}

	delete(u.active, d.Item.Code)
	if d.Index > u.done {
		u.done = d.Index
	}
	u.total = d.Total

	switch d.Item.Status {
	case protocol.ReportProcessed:
		u.ok++
	case protocol.ReportFailed:
		u.fail++
	case protocol.ReportSkipped:
		u.skip++
	}

	u.writeItemLineLocked(d)
	u.lastPrinted = time.Now()
	if u.tickerStarted && u.total > 0 && u.done >= u.total {
		doneCh = u.signalStopLocked()
	}
	u.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}
}

func (u *UI) handleRunFinished(d protocol.RunFinishedData) {
	// 原子置 finished=true 并关闭心跳信号，解锁等待心跳彻底退出后再输出收尾行，杜绝重启与并发写竞态。
	u.mu.Lock()
	if u.closed || u.finished {
		doneCh := u.doneCh
		u.mu.Unlock()
		if doneCh != nil {
			<-doneCh
		}
		return
	}
	u.finished = true
	doneCh := u.signalStopLocked()
	u.mu.Unlock()

	if doneCh != nil {
		<-doneCh
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return
	}
	clear(u.active)

	if d.Diagnostic != nil && d.Diagnostic.Code != "" {
		fmt.Fprintf(u.w, "运行中止 %s: %s\n", d.Diagnostic.Code, truncateRunes(d.Diagnostic.Message, 200))
	} else if d.Interrupted {
		fmt.Fprintf(u.w, "已中断：完成当前排空 (processed=%d skipped=%d failed=%d unmatched=%d, %s)\n",
			d.Summary.Processed, d.Summary.Skipped, d.Summary.Failed, d.Summary.Unmatched, formatShortMS(d.DurationMS),
		)
	}
	u.lastPrinted = time.Now()
}

func (u *UI) writeItemLineLocked(d protocol.UnitFinishedData) {
	res := d.Item
	durText := formatShortMS(d.DurationMS)

	switch res.Status {
	case protocol.ReportFailed:
		chain := formatFirstAttempt(res.Attempts)
		if chain != "" {
			chain = " attempts=" + chain
		}
		fmt.Fprintf(u.w, "[%d/%d] %s FAIL %s: %s%s (%s)\n",
			d.Index, d.Total, res.Code, res.ErrorCode, truncateRunes(res.ErrorMsg, 160), chain, durText,
		)
	case protocol.ReportSkipped:
		fmt.Fprintf(u.w, "[%d/%d] %s SKIP (已完整，无需刮削/移动) (%s)\n",
			d.Index, d.Total, res.Code, durText,
		)
	case protocol.ReportUnmatched:
		fmt.Fprintf(u.w, "[%d/%d] %s UNMATCHED %s: %s (%s)\n",
			d.Index, d.Total, res.Code, res.ErrorCode, truncateRunes(res.ErrorMsg, 160), durText,
		)
	default:
		prov := strings.TrimSpace(res.ProviderUsed)
		moveCount := len(res.Files)
		if prov != "" {
			fmt.Fprintf(u.w, "[%d/%d] %s OK provider=%s move=%d%s (%s)\n",
				d.Index, d.Total, res.Code, prov, moveCount, formatFallbackNote(res), durText,
			)
		} else {
			fmt.Fprintf(u.w, "[%d/%d] %s OK move=%d (%s)\n",
				d.Index, d.Total, res.Code, moveCount, durText,
			)
		}
	}
}

func (u *UI) startTickerLocked() {
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	u.stopCh = stopCh
	u.doneCh = doneCh
	u.tickerStarted = true

	interval := u.tickerInterval
	if interval <= 0 {
		interval = defaultTickerInterval
	}
	threshold := u.keepaliveThreshold
	if threshold <= 0 {
		threshold = defaultKeepaliveThreshold
	}

	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()

		for {
			select {
			case <-t.C:
				u.mu.Lock()
				if u.closed || u.finished || (u.total > 0 && u.done >= u.total) {
					u.mu.Unlock()
					return
				}
				if u.total > 0 && time.Since(u.lastPrinted) >= threshold {
					elapsed := time.Duration(0)
					if !u.startedAt.IsZero() {
						elapsed = time.Since(u.startedAt)
					}
					activePart := ""
					if summary := formatActiveUnits(u.active); summary != "" {
						activePart = " [" + summary + "]"
					}
					fmt.Fprintf(u.w, "进度: done=%d/%d ok=%d fail=%d skip=%d active=%d%s elapsed=%s\n",
						u.done, u.total, u.ok, u.fail, u.skip, len(u.active), activePart, formatElapsed(elapsed),
					)
					u.lastPrinted = time.Now()
				}
				u.mu.Unlock()
			case <-stopCh:
				return
			}
		}
	}()
}

// signalStopLocked 在持锁状态下向心跳协程发出停止信号并返回其退出通道（保留 u.doneCh 供多调用方并发等待）。
func (u *UI) signalStopLocked() chan struct{} {
	if u.stopCh != nil {
		close(u.stopCh)
		u.stopCh = nil
	}
	u.tickerStarted = false
	return u.doneCh
}

func formatActiveUnits(active map[string]protocol.UnitStageChangedData) string {
	if len(active) == 0 {
		return ""
	}
	codes := make([]string, 0, len(active))
	for code := range active {
		codes = append(codes, code)
	}
	sort.Strings(codes)

	const maxShow = 3
	parts := make([]string, 0, min(len(codes), maxShow))
	for i, code := range codes {
		if i >= maxShow {
			break
		}
		st := active[code]
		if st.Provider != "" && st.Stage == protocol.UnitStageMetadata {
			parts = append(parts, fmt.Sprintf("%s:%s(%s)", code, st.Stage, st.Provider))
		} else {
			parts = append(parts, fmt.Sprintf("%s:%s", code, st.Stage))
		}
	}
	out := strings.Join(parts, ", ")
	if len(codes) > maxShow {
		out += fmt.Sprintf(" +%d", len(codes)-maxShow)
	}
	return out
}

func formatProxySummary(ps *protocol.ProxySummary) string {
	if ps == nil || ps.Host == "" {
		return "off"
	}
	return fmt.Sprintf("on (%s://%s, auth=%s)", ps.Scheme, ps.Host, onOff(ps.HasAuth))
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func formatStringListJSON(xs []string) string {
	if xs == nil {
		xs = []string{}
	}
	b, _ := json.Marshal(xs)
	return string(b)
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func formatFallbackNote(res protocol.ReportItem) string {
	req := strings.ToLower(strings.TrimSpace(res.ProviderRequested))
	used := strings.ToLower(strings.TrimSpace(res.ProviderUsed))
	if req == "" || used == "" || req == used {
		return ""
	}
	for _, a := range res.Attempts {
		if strings.ToLower(strings.TrimSpace(a.Provider)) != req || a.ErrorCode == "" {
			continue
		}
		msg := strings.TrimSpace(a.ErrorMsg)
		if msg == "" {
			msg = string(a.ErrorCode)
		} else {
			msg = string(a.ErrorCode) + ": " + msg
		}
		return " fallback(" + req + " " + truncateRunes(msg, 90) + ")"
	}
	return " fallback(" + req + ")"
}

func formatFirstAttempt(attempts []protocol.ProviderAttempt) string {
	if len(attempts) == 0 {
		return ""
	}
	a := attempts[0]
	s := strings.TrimSpace(a.Provider) + ":" + string(a.Stage)
	if a.ErrorCode != "" {
		s += ":" + string(a.ErrorCode)
	}
	if msg := strings.TrimSpace(a.ErrorMsg); msg != "" {
		s += ":" + truncateRunes(msg, 80)
	}
	return s
}

func formatShortMS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60)
}
