package resolver

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

// 允许的作品编号形态：2-6 位字母 + 至少一个分隔符（空白、点、下划线或短横线）+ 2-5 位数字。
var candidateRE = regexp.MustCompile(`(?i)([a-z]{2,6})[\s._-]+([0-9]{2,5})`)

// Run 从每个视频文件的文件名与直接父目录名中提取唯一作品编号，
// 将同一编号的视频归并排序为 WorkUnit，并将无匹配或存在多候选歧义的文件分流至 Unresolved。
func Run(req protocol.ResolveRequest) protocol.Envelope[protocol.ResolveResult] {
	index := make(map[string]int, len(req.Files))
	units := make([]protocol.WorkUnit, 0, len(req.Files))
	unresolved := make([]protocol.UnresolvedAsset, 0)

	for _, f := range req.Files {
		code, reason, candidates := extractCode(f)
		if reason != "" {
			unresolved = append(unresolved, protocol.UnresolvedAsset{
				Source:     f,
				Reason:     reason,
				Candidates: candidates,
			})
			continue
		}
		if idx, ok := index[code]; ok {
			units[idx].Sources = append(units[idx].Sources, f)
			continue
		}
		index[code] = len(units)
		units = append(units, protocol.WorkUnit{
			Code:    code,
			Sources: []protocol.FileAsset{f},
		})
	}

	sort.SliceStable(units, func(i, j int) bool { return units[i].Code < units[j].Code })
	for i := range units {
		sort.SliceStable(units[i].Sources, func(a, b int) bool {
			if units[i].Sources[a].RelPath != units[i].Sources[b].RelPath {
				return units[i].Sources[a].RelPath < units[i].Sources[b].RelPath
			}
			return units[i].Sources[a].AbsPath < units[i].Sources[b].AbsPath
		})
	}
	sort.SliceStable(unresolved, func(i, j int) bool {
		if unresolved[i].Source.RelPath != unresolved[j].Source.RelPath {
			return unresolved[i].Source.RelPath < unresolved[j].Source.RelPath
		}
		return unresolved[i].Source.AbsPath < unresolved[j].Source.AbsPath
	})

	return protocol.OK(protocol.ResolveResult{
		Units:      units,
		Unresolved: unresolved,
	})
}

func extractCode(f protocol.FileAsset) (code string, reason protocol.UnresolvedReason, candidates []string) {
	found := make(map[string]struct{}, 2)

	name := f.Filename()
	base := strings.TrimSuffix(name, path.Ext(name))
	addCandidates(found, base)

	if parent := parentDirName(f); parent != "" {
		addCandidates(found, parent)
	}

	switch len(found) {
	case 0:
		return "", protocol.UnresolvedNoMatch, nil
	case 1:
		for c := range found {
			return c, "", nil
		}
	}

	cands := make([]string, 0, len(found))
	for c := range found {
		cands = append(cands, c)
	}
	sort.Strings(cands)
	return "", protocol.UnresolvedAmbiguous, cands
}

// parentDirName 优先从 RelPath 提取子目录父名（避免根直属文件误读扫描根目录自身名称），
// 仅当 RelPath 为空时回退读取 AbsPath 的直接父目录名，且统一兼容 / 与 \ 分隔符。
func parentDirName(f protocol.FileAsset) string {
	rel := strings.TrimSpace(f.RelPath)
	if rel != "" {
		norm := strings.ReplaceAll(rel, `\`, "/")
		dir := path.Dir(norm)
		if dir == "." || dir == "/" || dir == "" {
			return ""
		}
		base := path.Base(dir)
		if base == "." || base == ".." || base == "/" {
			return ""
		}
		return base
	}
	abs := strings.TrimSpace(f.AbsPath)
	if abs == "" {
		return ""
	}
	norm := strings.ReplaceAll(abs, `\`, "/")
	dir := path.Dir(norm)
	if dir == "." || dir == "/" || dir == "" {
		return ""
	}
	base := path.Base(dir)
	if base == "." || base == ".." || base == "/" {
		return ""
	}
	return base
}

func addCandidates(dst map[string]struct{}, s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	for _, m := range candidateRE.FindAllStringSubmatch(s, -1) {
		if c, ok := protocol.ParseCode(strings.ToUpper(m[1]) + "-" + m[2]); ok {
			dst[c] = struct{}{}
		}
	}
}
