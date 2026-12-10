package reporter

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
)

// Finalize 返回一份稳定收敛后的 RunReport：
// 1. 起止时间统一转为 UTC（JSON 序列化为带 Z 后缀的 RFC3339）；
// 2. Items 按 code 字典序稳定排序，code==""（未匹配或运行级合成错误）排在末尾；
// 3. Summary 严格由 Items 计数汇总得出，确保四项之和等于 len(Items)。
func Finalize(r protocol.RunReport) protocol.RunReport {
	out := r
	out.StartedAt = out.StartedAt.UTC()
	out.FinishedAt = out.FinishedAt.UTC()

	if len(r.Items) == 0 {
		out.Items = []protocol.ReportItem{}
		out.Summary = protocol.ReportSummary{}
		return out
	}

	items := make([]protocol.ReportItem, len(r.Items))
	copy(items, r.Items)

	sort.SliceStable(items, func(i, j int) bool {
		a := items[i].Code
		b := items[j].Code
		if a == "" {
			return false
		}
		if b == "" {
			return true
		}
		return a < b
	})

	var sum protocol.ReportSummary
	for _, it := range items {
		switch it.Status {
		case protocol.ReportProcessed:
			sum.Processed++
		case protocol.ReportSkipped:
			sum.Skipped++
		case protocol.ReportFailed:
			sum.Failed++
		case protocol.ReportUnmatched:
			sum.Unmatched++
		}
	}

	out.Items = items
	out.Summary = sum
	return out
}

// UnresolvedItem 将未匹配或歧义源视频投影为对外报告的 unmatched 条目。
func UnresolvedItem(u protocol.UnresolvedAsset) protocol.ReportItem {
	var candidates []string
	msg := "无法从文件名或父目录解析出 CODE；请确保文件名包含类似 CAWD-895 的片段"
	if u.Reason == protocol.UnresolvedAmbiguous {
		candidates = append([]string(nil), u.Candidates...)
		msg = fmt.Sprintf("解析到多个不同 CODE（ambiguous）：%v；请重命名文件/目录使其只包含一个 CODE", candidates)
	}
	return protocol.ReportItem{
		Status:     protocol.ReportUnmatched,
		ErrorCode:  protocol.ErrUnmatchedCode,
		ErrorMsg:   msg,
		Candidates: candidates,
		Files: []protocol.FileResult{{
			Src:    u.Source.RelPath,
			Status: protocol.FileFailed,
		}},
	}
}

// PlanFailedItem 将规划阶段被拦截的作品单元投影为失败条目，所有源文件 dst 置空并标为 failed。
func PlanFailedItem(providerRequested string, unit protocol.WorkUnit, diag protocol.Diagnostic) protocol.ReportItem {
	files := make([]protocol.FileResult, 0, len(unit.Sources))
	for _, src := range unit.Sources {
		files = append(files, protocol.FileResult{
			Src:    src.RelPath,
			Status: protocol.FileFailed,
		})
	}
	return protocol.ReportItem{
		Code:              unit.Code,
		ProviderRequested: providerRequested,
		Status:            protocol.ReportFailed,
		ErrorCode:         diag.Code,
		ErrorMsg:          diag.Message,
		Files:             files,
	}
}

// SyntheticFailedItem 构造无法归属到具体作品编号的全局配置或运行级错误条目。
func SyntheticFailedItem(code protocol.ErrorCode, msg string) protocol.ReportItem {
	return protocol.ReportItem{
		Status:    protocol.ReportFailed,
		ErrorCode: code,
		ErrorMsg:  msg,
	}
}

// ConfigErrorReport 为配置阶段失败构造一份包含单条合成错误项的完整 RunReport。
func ConfigErrorReport(cwdAbs string, dryRun bool, code protocol.ErrorCode, msg string) protocol.RunReport {
	utc := time.Now().UTC()
	return Finalize(protocol.RunReport{
		Path:       cwdAbs,
		DryRun:     dryRun,
		StartedAt:  utc,
		FinishedAt: utc,
		Items:      []protocol.ReportItem{SyntheticFailedItem(code, msg)},
	})
}

// FilesFromMoves 将规划阶段的移动列表按指定文件状态投影为对外报告的 []FileResult。
func FilesFromMoves(moves []protocol.FileMove, state protocol.FileState) []protocol.FileResult {
	files := make([]protocol.FileResult, 0, len(moves))
	for _, mv := range moves {
		files = append(files, protocol.FileResult{
			Src:    mv.Src.RelPath,
			Dst:    mv.DstRel,
			Status: state,
		})
	}
	return files
}

// WriteReportFile 将运行报告以易读缩进 JSON 原子覆盖写入 <workspaceRoot>/cache/report.json。
// 要求 workspaceRoot 必须是已存在的目录，避免因拼错路径而凭空创建不存在的根目录。
func WriteReportFile(workspaceRoot string, report protocol.RunReport) error {
	fi, err := os.Stat(workspaceRoot)
	if err != nil {
		return fmt.Errorf("检查目标根目录 %q 失败：%w", workspaceRoot, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("目标根目录 %q 不是目录", workspaceRoot)
	}
	finalized := Finalize(report)
	b, err := json.MarshalIndent(finalized, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return fsx.WriteFileAtomicReplace(filepath.Join(workspaceRoot, "cache"), "report.json", b)
}

// Emit 按终端 TTY 状态向 stdout/stderr 分流输出运行结果：
// - stdout 为 TTY：stdout 输出一行人类汇总摘要，failed/unmatched 明细逐条写入 stderr；
// - stdout 非 TTY：stdout 严格仅输出单个 RunReport JSON，人类汇总摘要写入 stderr。
func Emit(stdout, stderr io.Writer, stdoutIsTTY bool, report protocol.RunReport) error {
	finalized := Finalize(report)
	summaryLine := fmt.Sprintf("完成：processed=%d skipped=%d failed=%d unmatched=%d\n",
		finalized.Summary.Processed, finalized.Summary.Skipped, finalized.Summary.Failed, finalized.Summary.Unmatched,
	)

	if stdoutIsTTY {
		if _, err := io.WriteString(stdout, summaryLine); err != nil {
			return err
		}
		if finalized.Summary.Failed > 0 || finalized.Summary.Unmatched > 0 {
			for _, it := range finalized.Items {
				if it.Status != protocol.ReportFailed && it.Status != protocol.ReportUnmatched {
					continue
				}
				key := it.Code
				if key == "" && len(it.Files) > 0 {
					key = it.Files[0].Src
				}
				if key == "" {
					key = "<unknown>"
				}
				_, _ = fmt.Fprintf(stderr, "%s %s: %s\n", key, it.ErrorCode, it.ErrorMsg)
			}
		}
		return nil
	}

	if err := json.NewEncoder(stdout).Encode(finalized); err != nil {
		return err
	}
	_, _ = io.WriteString(stderr, summaryLine)
	return nil
}
