package planner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/fsx"
)

// Run 只读检视 <workspace>/out/<CODE>/ 现状与挂载点设备，集中推导缺失的配套文件算子与去重后的移动目标路径。
func Run(req protocol.PlanRequest) protocol.Envelope[protocol.UnitChangePlan] {
	rawRoot := strings.TrimSpace(req.WorkspaceRoot)
	if rawRoot == "" {
		return protocol.Fail[protocol.UnitChangePlan](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: "workspace_root 不能为空",
		})
	}
	root, err := filepath.Abs(rawRoot)
	if err != nil {
		return protocol.Fail[protocol.UnitChangePlan](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("解析 workspace_root 失败：%v", err),
		})
	}

	code, ok := protocol.ParseCode(req.Unit.Code)
	if !ok {
		return protocol.Fail[protocol.UnitChangePlan](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("非法作品编号：%q", req.Unit.Code),
		})
	}

	outRoot := filepath.Join(root, "out")
	outDir := filepath.Join(outRoot, code)

	state, err := inspectOutDir(outRoot, outDir, code)
	if err != nil {
		return protocol.Fail[protocol.UnitChangePlan](classifyPlanFSError(err))
	}

	// 按固定布局规则编译显式算子，将“海报由背景图右半边派生”的知识集中收口在 planner 内。
	nfoAbs := filepath.Join(outDir, code+".nfo")
	fanartAbs := filepath.Join(outDir, "fanart.jpg")
	posterAbs := filepath.Join(outDir, "poster.jpg")

	ops := make([]protocol.ArtifactOp, 0, 3)
	if !state.hasNFO {
		ops = append(ops, protocol.ArtifactOp{
			Op:        protocol.OpRenderNFO,
			TargetAbs: nfoAbs,
		})
	}
	if !state.hasFanart {
		ops = append(ops, protocol.ArtifactOp{
			Op:        protocol.OpDownloadFanart,
			TargetAbs: fanartAbs,
		})
	}
	if !state.hasPoster {
		if !state.hasFanart {
			ops = append(ops, protocol.ArtifactOp{
				Op:        protocol.OpCropPosterFromStagedFanart,
				TargetAbs: posterAbs,
			})
		} else {
			ops = append(ops, protocol.ArtifactOp{
				Op:                protocol.OpCropPosterFromLocalFanart,
				TargetAbs:         posterAbs,
				ExistingFanartAbs: fanartAbs,
			})
		}
	}

	// 分配去重后的目标视频文件名（按小写键集合占位，兼容大小写不敏感文件系统同时保留原始大小写），
	// 并提前预检每个源视频与目标目录是否在同一文件系统（防无效网络抓取）。
	used := state.existingLower
	used[strings.ToLower(code+".nfo")] = struct{}{}
	used["fanart.jpg"] = struct{}{}
	used["poster.jpg"] = struct{}{}

	moves := make([]protocol.FileMove, 0, len(req.Unit.Sources))
	for _, src := range req.Unit.Sources {
		origName := src.Filename()
		if origName == "" {
			return protocol.Fail[protocol.UnitChangePlan](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("源文件路径 %q 缺少有效文件名", src.RelPath),
			})
		}
		dstName := allocUniqueName(origName, used)
		used[strings.ToLower(dstName)] = struct{}{}

		dstAbs := filepath.Join(outDir, dstName)
		if err := fsx.CheckSameFilesystem(src.AbsPath, dstAbs); err != nil {
			return protocol.Fail[protocol.UnitChangePlan](classifyPlanFSError(err))
		}

		moves = append(moves, protocol.FileMove{
			Src:    src,
			DstAbs: dstAbs,
			DstRel: filepath.Join("out", code, dstName),
		})
	}

	return protocol.OK(protocol.UnitChangePlan{
		Code:      code,
		TargetDir: outDir,
		Ops:       ops,
		Moves:     moves,
	})
}

type outDirState struct {
	hasNFO        bool
	hasFanart     bool
	hasPoster     bool
	existingLower map[string]struct{}
}

func inspectOutDir(outRoot, outDir, code string) (outDirState, error) {
	st := outDirState{existingLower: make(map[string]struct{})}

	// 先检视 workspace 根及祖先是否存在普通文件或悬空软链接阻塞。
	if err := fsx.CheckParentDir(outRoot); err != nil {
		return st, err
	}
	exists, err := checkExistingDir(outRoot)
	if err != nil || !exists {
		return st, err
	}
	exists, err = checkExistingDir(outDir)
	if err != nil || !exists {
		return st, err
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		return st, fmt.Errorf("读取目录 %q 失败：%w", outDir, err)
	}

	nfoName := code + ".nfo"
	for _, e := range entries {
		name := e.Name()
		st.existingLower[strings.ToLower(name)] = struct{}{}
		if name != nfoName && name != "fanart.jpg" && name != "poster.jpg" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return st, fmt.Errorf("读取配套文件状态 %q 失败：%w", filepath.Join(outDir, name), err)
		}
		if !info.Mode().IsRegular() {
			return st, &fsx.PathTypeConflictError{
				Path: filepath.Join(outDir, name),
				Want: "regular file",
				Got:  fsx.FileModeKind(info.Mode()),
			}
		}
		switch name {
		case nfoName:
			st.hasNFO = true
		case "fanart.jpg":
			st.hasFanart = true
		case "poster.jpg":
			st.hasPoster = true
		}
	}

	// 在大小写不敏感文件系统（如 macOS APFS / Windows NTFS）上，目录内若存在大小写异体（如 FANART.JPG）
	// 会与标准文件名映射到同一目录项，补充按标准文件名做 Lstat 探测，提前识别已有配套文件或类型冲突。
	sidecarChecks := []struct {
		name string
		flag *bool
	}{
		{name: nfoName, flag: &st.hasNFO},
		{name: "fanart.jpg", flag: &st.hasFanart},
		{name: "poster.jpg", flag: &st.hasPoster},
	}
	for _, sc := range sidecarChecks {
		if *sc.flag {
			continue
		}
		p := filepath.Join(outDir, sc.name)
		info, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return st, fmt.Errorf("读取配套文件状态 %q 失败：%w", p, err)
		}
		if !info.Mode().IsRegular() {
			return st, &fsx.PathTypeConflictError{
				Path: p,
				Want: "regular file",
				Got:  fsx.FileModeKind(info.Mode()),
			}
		}
		*sc.flag = true
	}

	return st, nil
}

func checkExistingDir(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("检查目录状态 %q 失败：%w", path, err)
	}
	if !info.IsDir() {
		return false, &fsx.PathTypeConflictError{
			Path: path,
			Want: "dir",
			Got:  fsx.FileModeKind(info.Mode()),
		}
	}
	return true, nil
}

func allocUniqueName(name string, usedLower map[string]struct{}) string {
	if _, exists := usedLower[strings.ToLower(name)]; !exists {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s__%d%s", base, n, ext)
		if _, exists := usedLower[strings.ToLower(cand)]; !exists {
			return cand
		}
	}
}

func classifyPlanFSError(err error) protocol.Diagnostic {
	switch {
	case fsx.IsPathTypeConflict(err):
		return protocol.Diagnostic{Code: protocol.ErrTargetConflict, Message: err.Error()}
	case fsx.IsCrossDevice(err):
		return protocol.Diagnostic{Code: protocol.ErrMoveFailed, Message: err.Error()}
	default:
		return protocol.Diagnostic{Code: protocol.ErrIOFailed, Message: fmt.Sprintf("规划期文件系统检查失败：%v", err)}
	}
}
