package scanner

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

const pathSep = string(filepath.Separator)

// Run 遍历请求指定的根目录，跳过 <root>/out、<root>/cache 及用户配置的排除目录，
// 仅收集普通视频文件（.mp4 / .mkv / .avi）并按相对路径字典序稳定输出。
func Run(req protocol.ScanRequest) protocol.Envelope[protocol.ScanResult] {
	rawRoot := strings.TrimSpace(req.RootDir)
	if rawRoot == "" {
		return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: "扫描根目录不能为空",
		})
	}
	root, err := filepath.Abs(rawRoot)
	if err != nil {
		return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("解析扫描根目录失败：%v", err),
		})
	}

	// 兼容扫描根目录本身是符号链接目录的场景：校验指向目录后，沿解析后的真实路径遍历并还原逻辑路径。
	linfo, err := os.Lstat(root)
	if err != nil {
		return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("访问扫描根目录失败：%v", err),
		})
	}
	walkRoot := root
	if linfo.Mode()&fs.ModeSymlink != 0 {
		sinfo, serr := os.Stat(root)
		if serr != nil {
			return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("访问扫描根目录失败：%v", serr),
			})
		}
		if !sinfo.IsDir() {
			return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("扫描路径 %q 不是目录", root),
			})
		}
		resolved, rerr := filepath.EvalSymlinks(root)
		if rerr != nil {
			return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
				Code:    protocol.ErrIOFailed,
				Message: fmt.Sprintf("解析扫描根目录符号链接失败：%v", rerr),
			})
		}
		walkRoot = resolved
	} else if !linfo.IsDir() {
		return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("扫描路径 %q 不是目录", root),
		})
	}

	excluded := buildExcluded(root, walkRoot, req.ExcludeDirs)
	excludedInfos := statExcludedPaths(excluded)
	files := make([]protocol.FileAsset, 0, 128)

	walkErr := filepath.WalkDir(walkRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(walkRoot, path)
		if rerr != nil {
			return rerr
		}
		logicalPath := root
		if rel != "." {
			logicalPath = filepath.Join(root, rel)
		}

		if isExcluded(logicalPath, excluded) ||
			(path != logicalPath && isExcluded(path, excluded)) ||
			isSameAsExcluded(d, excludedInfos) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		// 仅收集普通文件，跳过树内符号链接（含相对软链接/目录软链接/悬空软链接）与其他特殊文件。
		if !d.Type().IsRegular() {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !isVideoExt(ext) {
			return nil
		}

		files = append(files, protocol.FileAsset{
			AbsPath: logicalPath,
			RelPath: rel,
		})
		return nil
	})
	if walkErr != nil {
		return protocol.Fail[protocol.ScanResult](protocol.Diagnostic{
			Code:    protocol.ErrIOFailed,
			Message: fmt.Sprintf("扫描目录失败：%v", walkErr),
		})
	}

	sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })
	return protocol.OK(protocol.ScanResult{Files: files})
}

func isVideoExt(ext string) bool {
	switch ext {
	case ".mp4", ".mkv", ".avi":
		return true
	default:
		return false
	}
}

func buildExcluded(root, walkRoot string, excludeDirs []string) []string {
	excluded := make([]string, 0, 4+len(excludeDirs))
	excluded = append(excluded,
		filepath.Join(root, "out"),
		filepath.Join(root, "cache"),
	)
	if walkRoot != root {
		excluded = append(excluded,
			filepath.Join(walkRoot, "out"),
			filepath.Join(walkRoot, "cache"),
		)
	}
	for _, x := range excludeDirs {
		x = strings.TrimSpace(x)
		if x == "" {
			continue
		}
		if filepath.IsAbs(x) {
			excluded = append(excluded, filepath.Clean(x))
			continue
		}
		excluded = append(excluded, filepath.Join(root, x))
	}
	return excluded
}

func isExcluded(path string, excluded []string) bool {
	for _, base := range excluded {
		if path == base {
			return true
		}
		if strings.HasSuffix(base, pathSep) {
			if strings.HasPrefix(path, base) {
				return true
			}
			continue
		}
		if strings.HasPrefix(path, base+pathSep) {
			return true
		}
	}
	return false
}

// statExcludedPaths 为存在的排除路径采集文件元信息，配合 os.SameFile 适配大小写不敏感分区（如 macOS APFS / Windows NTFS 下 OUT 与 out 指向同一目录）。
func statExcludedPaths(excluded []string) []fs.FileInfo {
	infos := make([]fs.FileInfo, 0, len(excluded))
	for _, p := range excluded {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		dup := false
		for _, prev := range infos {
			if os.SameFile(prev, fi) {
				dup = true
				break
			}
		}
		if !dup {
			infos = append(infos, fi)
		}
	}
	return infos
}

func isSameAsExcluded(d fs.DirEntry, excludedInfos []fs.FileInfo) bool {
	if len(excludedInfos) == 0 {
		return false
	}
	info, err := d.Info()
	if err != nil {
		return false
	}
	for _, base := range excludedInfos {
		if os.SameFile(info, base) {
			return true
		}
	}
	return false
}
