package committer

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
)

// Run 执行纯粹的本地存储提交事务：
// 1. 仅在存在待提交制品或待移动视频时创建目标目录 <path>/out/<CODE>/；
// 2. 先将本次待提交的所有暂存制品以无竞态不覆盖方式原子落盘，任意失败即中止并禁止移动源视频；
// 3. 确认本次待提交制品全部就绪后，最后按序以不覆盖方式移动源视频；中途失败时按倒序无覆盖回滚已移文件。
func Run(req protocol.CommitRequest) protocol.Envelope[protocol.CommitReceipt] {
	files := make([]protocol.FileResult, len(req.Moves))
	for i, mv := range req.Moves {
		files[i] = protocol.FileResult{
			Src:    mv.Src.RelPath,
			Dst:    mv.DstRel,
			Status: protocol.FilePlanned,
		}
	}

	if len(req.Artifacts) == 0 && len(req.Moves) == 0 {
		return protocol.OK(protocol.CommitReceipt{Files: files})
	}

	if strings.TrimSpace(req.TargetDir) == "" {
		markAllFailed(files)
		return protocol.FailWithPayload(
			protocol.Diagnostic{Code: protocol.ErrIOFailed, Message: "target_dir 不能为空"},
			protocol.CommitReceipt{Files: files},
		)
	}

	if err := fsx.EnsureDir(req.TargetDir); err != nil {
		markAllFailed(files)
		return protocol.FailWithPayload(
			classifyCommitFSError("创建输出目录失败", err),
			protocol.CommitReceipt{Files: files},
		)
	}

	// 第一步：提交本次全部暂存配套制品（不覆盖已有普通文件）；任意失败都禁止移动视频。
	for _, art := range req.Artifacts {
		if err := fsx.CommitStagedNoOverwrite(art.StagedAbs, art.TargetAbs); err != nil {
			if errors.Is(err, os.ErrExist) {
				// 已有合法普通文件视为满足；仅当暂存路径与目标路径不同时清理暂存文件，避免误删目标文件。
				if filepath.Clean(art.StagedAbs) != filepath.Clean(art.TargetAbs) {
					_ = os.Remove(art.StagedAbs)
				}
				continue
			}
			markAllFailed(files)
			return protocol.FailWithPayload(
				classifyCommitFSError("提交配套文件失败", err),
				protocol.CommitReceipt{Files: files},
			)
		}
	}

	// 第二步：移动源视频永远是最后一步；中途失败按倒序以不覆盖方式回滚已移动文件（req.Moves[:i]）。
	for i, mv := range req.Moves {
		if err := fsx.MoveNoOverwrite(mv.Src.AbsPath, mv.DstAbs); err != nil {
			files[i].Status = protocol.FileFailed
			msg := formatMoveError(mv, err)
			if rbErrs := rollbackMoves(files, req.Moves[:i]); len(rbErrs) > 0 {
				msg += "；回滚失败（滞留目标路径）：" + strings.Join(rbErrs, "；")
			}
			return protocol.FailWithPayload(
				protocol.Diagnostic{
					Code:    protocol.ErrMoveFailed,
					Message: msg,
				},
				protocol.CommitReceipt{Files: files},
			)
		}
		files[i].Status = protocol.FileMoved
	}

	return protocol.OK(protocol.CommitReceipt{Files: files})
}

func markAllFailed(files []protocol.FileResult) {
	for i := range files {
		files[i].Status = protocol.FileFailed
	}
}

func rollbackMoves(files []protocol.FileResult, moved []protocol.FileMove) []string {
	var failures []string
	for i := len(moved) - 1; i >= 0; i-- {
		mv := moved[i]
		// 回滚同样采用 MoveNoOverwrite，避免并发窗口下覆盖原路径新出现的文件。
		if err := fsx.MoveNoOverwrite(mv.DstAbs, mv.Src.AbsPath); err == nil {
			files[i].Status = protocol.FileRolledBack
		} else {
			files[i].Status = protocol.FileFailed
			failures = append(failures, fmt.Sprintf("%q -> %q (%v)", mv.DstRel, mv.Src.RelPath, err))
		}
	}
	return failures
}

func formatMoveError(mv protocol.FileMove, err error) string {
	if errors.Is(err, os.ErrExist) {
		return fmt.Sprintf("目标视频文件已存在，已拒绝覆盖：%q -> %q", mv.Src.RelPath, mv.DstRel)
	}
	return fmt.Sprintf("移动视频失败（%q -> %q）：%v", mv.Src.RelPath, mv.DstRel, err)
}

func classifyCommitFSError(prefix string, err error) protocol.Diagnostic {
	if fsx.IsPathTypeConflict(err) {
		return protocol.Diagnostic{Code: protocol.ErrTargetConflict, Message: err.Error()}
	}
	return protocol.Diagnostic{Code: protocol.ErrIOFailed, Message: fmt.Sprintf("%s：%v", prefix, err)}
}
