package protocol

import (
	"encoding/json"
	"time"
)

// TelemetryType 标识强类型遥测事件的具体类别，与 TelemetryEvent 中对应负载的 JSON 键名一一对应。
type TelemetryType string

const (
	TelemetryRunStarted       TelemetryType = "run_started"
	TelemetryCatalogBuilt     TelemetryType = "catalog_built"
	TelemetryPlansCompiled    TelemetryType = "plans_compiled"
	TelemetryUnitStageChanged TelemetryType = "unit_stage_changed"
	TelemetryUnitFinished     TelemetryType = "unit_finished"
	TelemetryRunFinished      TelemetryType = "run_finished"
)

// UnitStage 表示单个作品单元在执行期所处的具体子阶段。
type UnitStage string

const (
	UnitStageMetadata    UnitStage = "metadata_fetch"
	UnitStageMaterialize UnitStage = "materialize"
	UnitStageCommit      UnitStage = "commit"
	// UnitStageCancelled 表示该作品因进程中断取消退出、不会再产出 UnitFinished，供 presenter 立即移出活跃列表。
	UnitStageCancelled UnitStage = "cancelled"
)

// TelemetryEvent 是调度器向 presenter 单向发送的实时进度事件。
type TelemetryEvent struct {
	TimestampUTC     time.Time             `json:"timestamp_utc"`
	Type             TelemetryType         `json:"type"`
	RunStarted       *RunStartedData       `json:"run_started,omitempty"`
	CatalogBuilt     *CatalogBuiltData     `json:"catalog_built,omitempty"`
	PlansCompiled    *PlansCompiledData    `json:"plans_compiled,omitempty"`
	UnitStageChanged *UnitStageChangedData `json:"unit_stage_changed,omitempty"`
	UnitFinished     *UnitFinishedData     `json:"unit_finished,omitempty"`
	RunFinished      *RunFinishedData      `json:"run_finished,omitempty"`
}

// MarshalJSON 确保遥测时间戳始终规范化为 UTC（RFC3339 后缀 Z）。
func (e TelemetryEvent) MarshalJSON() ([]byte, error) {
	type alias TelemetryEvent
	out := e
	out.TimestampUTC = out.TimestampUTC.UTC()
	return json.Marshal(alias(out))
}

// ProxySummary 承载已脱敏的代理展示信息，在协议层隔离账号密码凭据。
type ProxySummary struct {
	Scheme  string `json:"scheme"`
	Host    string `json:"host"`
	HasAuth bool   `json:"has_auth"`
}

// RunStartedData 承载本次运行生效后的脱敏配置摘要。
type RunStartedData struct {
	Path          string        `json:"path"`
	DryRun        bool          `json:"dry_run"`
	ProviderChain []string      `json:"provider_chain"`
	Concurrency   int           `json:"concurrency"`
	Proxy         *ProxySummary `json:"proxy,omitempty"`
	ImageProxy    bool          `json:"image_proxy"`
	JavDBBaseURL  string        `json:"javdb_base_url,omitempty"`
	ExcludeDirs   []string      `json:"exclude_dirs,omitempty"`
}

// CatalogBuiltData 承载扫描与编号归组阶段完成后的汇总统计。
type CatalogBuiltData struct {
	TotalFiles      int   `json:"total_files"`
	MatchedUnits    int   `json:"matched_units"`
	UnmatchedFiles  int   `json:"unmatched_files"`
	ScanDurationMS  int64 `json:"scan_duration_ms"`
	GroupDurationMS int64 `json:"group_duration_ms"`
}

// PlansCompiledData 承载规划阶段完成后的动作计数统计。
// 守恒关系：CatalogBuiltData.MatchedUnits == TotalUnits + FailedUnits。
type PlansCompiledData struct {
	TotalUnits   int   `json:"total_units"`
	FailedUnits  int   `json:"failed_units"`
	NeedMetadata int   `json:"need_metadata"`
	NeedNFO      int   `json:"need_nfo"`
	NeedFanart   int   `json:"need_fanart"`
	NeedPoster   int   `json:"need_poster"`
	TotalMoves   int   `json:"total_moves"`
	Workers      int   `json:"workers"`
	DurationMS   int64 `json:"duration_ms"`
}

// UnitStageChangedData 记录单个作品进入新的执行子阶段或被取消退出，供进度界面精确追踪活跃任务。
type UnitStageChangedData struct {
	Code     string    `json:"code"`
	Stage    UnitStage `json:"stage"`
	Provider string    `json:"provider,omitempty"`
}

// UnitFinishedData 记录单个作品执行完毕后的结果与耗时，直接复用 ReportItem 避免字段重复维护。
type UnitFinishedData struct {
	Index      int        `json:"index"`
	Total      int        `json:"total"`
	Item       ReportItem `json:"item"`
	DurationMS int64      `json:"duration_ms"`
}

// RunFinishedData 在运行正常结束、被信号中断排空结束或前置阶段致命失败时发出，供 presenter 收口停表。
type RunFinishedData struct {
	Summary     ReportSummary `json:"summary"`
	Interrupted bool          `json:"interrupted"`
	Diagnostic  *Diagnostic   `json:"diagnostic,omitempty"`
	DurationMS  int64         `json:"duration_ms"`
}
