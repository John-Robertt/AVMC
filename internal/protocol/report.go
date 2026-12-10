package protocol

import (
	"encoding/json"
	"time"
)

// ReportItemStatus 表示对外 RunReport 中单个条目的最终状态。
type ReportItemStatus string

const (
	ReportProcessed ReportItemStatus = "processed"
	ReportSkipped   ReportItemStatus = "skipped"
	ReportFailed    ReportItemStatus = "failed"
	ReportUnmatched ReportItemStatus = "unmatched"
)

// AttemptStage 表示单次元数据站点尝试的阶段结果。
type AttemptStage string

const (
	AttemptStageFetch AttemptStage = "fetch"
	AttemptStageParse AttemptStage = "parse"
	AttemptStageOK    AttemptStage = "ok"
)

// RunReport 是面向 stdout JSON 与 <path>/cache/report.json 的稳定对外运行报告结构。
type RunReport struct {
	Path       string        `json:"path"`
	DryRun     bool          `json:"dry_run"`
	StartedAt  time.Time     `json:"started_at"`
	FinishedAt time.Time     `json:"finished_at"`
	Summary    ReportSummary `json:"summary"`
	Items      []ReportItem  `json:"items"`
}

// ReportSummary 统计本次运行各状态条目数量，四项之和等于 len(Items)。
type ReportSummary struct {
	Processed int `json:"processed"`
	Skipped   int `json:"skipped"`
	Failed    int `json:"failed"`
	Unmatched int `json:"unmatched"`
}

// ReportItem 描述单个作品编号、未匹配文件或全局配置错误的对外记录。
type ReportItem struct {
	Code              string            `json:"code"`
	ProviderRequested string            `json:"provider_requested"`
	ProviderUsed      string            `json:"provider_used"`
	Website           string            `json:"website"`
	Status            ReportItemStatus  `json:"status"`
	ErrorCode         ErrorCode         `json:"error_code"`
	ErrorMsg          string            `json:"error_msg"`
	Attempts          []ProviderAttempt `json:"attempts"`
	Candidates        []string          `json:"candidates"`
	Files             []FileResult      `json:"files"`
}

// ProviderAttempt 描述单次元数据站点尝试记录，复用于 metadata 输出与对外报告。
type ProviderAttempt struct {
	Provider  string       `json:"provider"`
	Stage     AttemptStage `json:"stage"`
	ErrorCode ErrorCode    `json:"error_code"`
	ErrorMsg  string       `json:"error_msg"`
}

// FileResult 描述单个视频文件的相对源路径、相对目标路径与最终状态，复用于 committer 回执与对外报告。
type FileResult struct {
	Src    string    `json:"src"`
	Dst    string    `json:"dst"`
	Status FileState `json:"status"`
}

// MarshalJSON 确保 ReportItem 在任何序列化场景（含 RunReport 与 TelemetryEvent）下
// 所有数组字段即使为空也编码为 [] 而非 null，且值接收者副本不会篡改调用方原对象。
func (it ReportItem) MarshalJSON() ([]byte, error) {
	type alias ReportItem
	out := it
	if out.Attempts == nil {
		out.Attempts = []ProviderAttempt{}
	}
	if out.Candidates == nil {
		out.Candidates = []string{}
	}
	if out.Files == nil {
		out.Files = []FileResult{}
	}
	return json.Marshal(alias(out))
}

// MarshalJSON 确保对外 JSON 中 Items 为空时编码为 [] 而非 null，且起止时间统一为 UTC。
func (r RunReport) MarshalJSON() ([]byte, error) {
	type alias RunReport
	out := r
	out.StartedAt = out.StartedAt.UTC()
	out.FinishedAt = out.FinishedAt.UTC()
	if out.Items == nil {
		out.Items = []ReportItem{}
	}
	return json.Marshal(alias(out))
}
