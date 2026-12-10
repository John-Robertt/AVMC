package protocol

// Status 表示一次模块调用的统一结果状态。
type Status string

const (
	StatusOK     Status = "ok"
	StatusFailed Status = "failed"
)

// ErrorCode 是全系统唯一的标准错误分类码集合，同时直接用于对外 RunReport。
type ErrorCode string

const (
	ErrUnmatchedCode     ErrorCode = "unmatched_code"
	ErrFetchFailed       ErrorCode = "fetch_failed"
	ErrParseFailed       ErrorCode = "parse_failed"
	ErrTargetConflict    ErrorCode = "target_conflict"
	ErrIOFailed          ErrorCode = "io_failed"
	ErrMoveFailed        ErrorCode = "move_failed"
	ErrConfigNotFound    ErrorCode = "config_not_found"
	ErrConfigInvalid     ErrorCode = "config_invalid"
	ErrConfigMissingPath ErrorCode = "config_missing_path"
)

// Diagnostic 在失败状态下向调用方传递标准错误码与面向用户的可执行排查提示。
// Canceled 为跨模块内部取消标记（不进入对外 RunReport 固定契约），供调度器精准区分“上下文取消”与“确定性业务失败”。
type Diagnostic struct {
	Code     ErrorCode `json:"code"`
	Message  string    `json:"message"`
	Canceled bool      `json:"canceled,omitempty"`
}

// Envelope 是所有主线模块统一使用的跨模块返回信封。
type Envelope[T any] struct {
	Status     Status      `json:"status"`
	Payload    *T          `json:"payload,omitempty"`
	Diagnostic *Diagnostic `json:"diagnostic,omitempty"`
}

// OK 构造包含成功载荷的返回信封。
func OK[T any](payload T) Envelope[T] {
	return Envelope[T]{
		Status:  StatusOK,
		Payload: &payload,
	}
}

// Fail 构造不包含载荷的失败返回信封。
func Fail[T any](diag Diagnostic) Envelope[T] {
	return Envelope[T]{
		Status:     StatusFailed,
		Diagnostic: &diag,
	}
}

// FailWithPayload 构造携带部分执行结果（如站点尝试链路或回滚回执）的失败返回信封。
func FailWithPayload[T any](diag Diagnostic, payload T) Envelope[T] {
	return Envelope[T]{
		Status:     StatusFailed,
		Payload:    &payload,
		Diagnostic: &diag,
	}
}
