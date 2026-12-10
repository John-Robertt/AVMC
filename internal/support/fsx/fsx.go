package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// 可替换的系统调用函数指针，用于单元测试稳定模拟 EXDEV 与硬链接不支持场景。
var (
	renameFunc = os.Rename
	linkFunc   = os.Link
	removeFunc = os.Remove
)

// PathTypeConflictError 表示目标路径存在但类型不符合预期（例如期望普通文件而实际是目录或软链接）。
type PathTypeConflictError struct {
	Path string
	Want string
	Got  string
}

func (e *PathTypeConflictError) Error() string {
	return fmt.Sprintf("目标路径类型冲突：%q（期望 %s，实际 %s）", e.Path, e.Want, e.Got)
}

// IsPathTypeConflict 判断错误链中是否包含路径类型冲突。
func IsPathTypeConflict(err error) bool {
	var e *PathTypeConflictError
	return errors.As(err, &e)
}

// CrossDeviceError 表示源路径与目标路径位于不同文件系统，rename 触发 EXDEV。
type CrossDeviceError struct {
	Src string
	Dst string
	Err error
}

func (e *CrossDeviceError) Error() string {
	return fmt.Sprintf("跨盘移动失败（EXDEV）：%q -> %q；请确保源与目标在同一文件系统（本工具不会隐式 copy+delete）：%v", e.Src, e.Dst, e.Err)
}

func (e *CrossDeviceError) Unwrap() error { return e.Err }

// IsCrossDevice 判断错误链中是否包含跨文件系统（EXDEV）错误。
func IsCrossDevice(err error) bool {
	var e *CrossDeviceError
	return errors.As(err, &e)
}

// FileModeKind 将文件模式格式化为统一的冲突诊断类型名。
func FileModeKind(mode fs.FileMode) string {
	switch {
	case mode.IsDir():
		return "dir"
	case mode&fs.ModeSymlink != 0:
		return "symlink"
	case mode.IsRegular():
		return "regular file"
	default:
		return mode.Type().String()
	}
}

// EnsureDir 确认 dir 为已存在目录；若不存在则递归创建；
// 若目标路径或其祖先路径存在非目录节点（普通文件、悬空软链接、指向文件的软链接）则返回 PathTypeConflictError。
// 祖先路径若是指向目录的有效软链接（如 macOS 的 /var -> private/var）则视为合法目录放行。
func EnsureDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("fsx: dir 不能为空")
	}
	clean := filepath.Clean(dir)
	fi, err := os.Lstat(clean)
	if err == nil {
		if fi.IsDir() {
			return nil
		}
		return &PathTypeConflictError{Path: clean, Want: "dir", Got: FileModeKind(fi.Mode())}
	}
	if !os.IsNotExist(err) {
		if conflict := findDirConflict(clean); conflict != nil {
			return conflict
		}
		return err
	}
	if err := os.MkdirAll(clean, 0o755); err != nil {
		if conflict := findDirConflict(clean); conflict != nil {
			return conflict
		}
		return err
	}
	return nil
}

// CheckParentDir 只读检查 path 所在祖先路径是否存在非目录阻塞节点（普通文件、悬空软链接等）。
func CheckParentDir(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("fsx: 路径不能为空")
	}
	parent := filepath.Dir(filepath.Clean(path))
	if conflict := findAncestorDirConflict(parent); conflict != nil {
		return conflict
	}
	return nil
}

// rename 封装 os.Rename，并将跨文件系统错误（EXDEV）显式包装为 CrossDeviceError。
func rename(src, dst string) error {
	if strings.TrimSpace(src) == "" || strings.TrimSpace(dst) == "" {
		return errors.New("fsx: 路径不能为空")
	}
	if err := renameFunc(filepath.Clean(src), filepath.Clean(dst)); err != nil {
		if isEXDEV(err) {
			return &CrossDeviceError{Src: src, Dst: dst, Err: err}
		}
		return err
	}
	return nil
}

// CheckSameFilesystem 在规划期预检源路径与目标路径（或其最近存在的祖先目录）是否位于同一文件系统。
// 若目标祖先路径存在非目录阻塞节点则返回 PathTypeConflictError；若跨文件系统则返回 CrossDeviceError。
func CheckSameFilesystem(srcPath, dstPath string) error {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(dstPath) == "" {
		return errors.New("fsx: 路径不能为空")
	}
	cleanSrc := filepath.Clean(srcPath)
	cleanDst := filepath.Clean(dstPath)
	if conflict := findAncestorDirConflict(filepath.Dir(cleanDst)); conflict != nil {
		return conflict
	}
	return checkSameFilesystem(cleanSrc, cleanDst)
}

const maxLinkExistRetries = 3

// CommitStagedNoOverwrite 将同分区暂存文件以无竞态不覆盖方式原子提交到 dstPath。
// 仅用于可丢弃的暂存制品文件（提交前应由生成方保证已完成数据 fsync）；源视频移动请使用 MoveNoOverwrite。
// - 目标已是普通文件：返回 os.ErrExist（不覆盖目标）。
// - 目标是目录或符号链接等非普通文件：返回 PathTypeConflictError。
// - 提交成功后自动移除暂存文件并对目标目录执行 best-effort fsync。
func CommitStagedNoOverwrite(stagedPath, dstPath string) error {
	if strings.TrimSpace(stagedPath) == "" || strings.TrimSpace(dstPath) == "" {
		return errors.New("fsx: 路径不能为空")
	}
	return commitNoOverwrite(filepath.Clean(stagedPath), filepath.Clean(dstPath), false)
}

// MoveNoOverwrite 将源视频文件以不覆盖已有目标文件的方式同盘移动到 dstPath。
// 使用硬链接 + 严格校验删源：若目标在规划后被外部写入同名文件则返回 os.ErrExist 绝不静默覆盖；
// 若删源失败则自动补偿删除新建的目标硬链接；底层不支持硬链接时降级为 Lstat 校验后 Rename。
func MoveNoOverwrite(srcPath, dstPath string) error {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(dstPath) == "" {
		return errors.New("fsx: 路径不能为空")
	}
	return commitNoOverwrite(filepath.Clean(srcPath), filepath.Clean(dstPath), true)
}

func commitNoOverwrite(src, dst string, strictRemoveSrc bool) error {
	for attempt := 0; attempt < maxLinkExistRetries; attempt++ {
		err := linkFunc(src, dst)
		switch {
		case err == nil:
			if rmErr := removeFunc(src); rmErr != nil {
				if strictRemoveSrc {
					_ = removeFunc(dst)
					return rmErr
				}
			}
			_ = syncDirBestEffort(filepath.Dir(dst))
			return nil
		case os.IsExist(err):
			checkErr := checkNoOverwriteTarget(dst)
			if checkErr != nil {
				return checkErr
			}
			// EEXIST 后目标在窗口内被外部删除，重试硬链接而非谎报已存在。
			continue
		case isEXDEV(err):
			return &CrossDeviceError{Src: src, Dst: dst, Err: err}
		case isLinkUnsupported(err):
			if err := checkRegularSource(src); err != nil {
				return err
			}
			if checkErr := checkNoOverwriteTarget(dst); checkErr != nil {
				return checkErr
			}
			if err := rename(src, dst); err != nil {
				return err
			}
			_ = syncDirBestEffort(filepath.Dir(dst))
			return nil
		default:
			return err
		}
	}
	return fmt.Errorf("提交文件时目标路径 %q 持续发生并发变更，已中止以避免误判", dst)
}

// WriteFileAtomicReplace 在 dir 下以同目录临时文件 + fsync + rename 方式原子写入并覆盖同名文件。
// 注意：在 Windows 上若外部进程正以不带 FILE_SHARE_DELETE 的模式打开目标文件，覆盖可能返回访问冲突错误。
func WriteFileAtomicReplace(dir, name string, data []byte) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("fsx: dir 不能为空")
	}
	if err := validateFileName(name); err != nil {
		return err
	}
	cleanDir := filepath.Clean(dir)
	if err := EnsureDir(cleanDir); err != nil {
		return err
	}

	dst := filepath.Join(cleanDir, name)
	if fi, err := os.Lstat(dst); err == nil && fi.IsDir() {
		return &PathTypeConflictError{Path: dst, Want: "regular file", Got: "dir"}
	}

	tmp, err := os.CreateTemp(cleanDir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if err := rename(tmpName, dst); err != nil {
		if fi, statErr := os.Lstat(dst); statErr == nil && fi.IsDir() {
			return &PathTypeConflictError{Path: dst, Want: "regular file", Got: "dir"}
		}
		return err
	}
	committed = true
	_ = syncDirBestEffort(cleanDir)
	return nil
}

func validateFileName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("fsx: 非法文件名 %q", name)
	}
	return nil
}

func checkRegularSource(src string) error {
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return &PathTypeConflictError{Path: src, Want: "regular file", Got: FileModeKind(fi.Mode())}
	}
	return nil
}

func checkNoOverwriteTarget(dst string) error {
	fi, err := os.Lstat(dst)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !fi.Mode().IsRegular() {
		return &PathTypeConflictError{Path: dst, Want: "regular file", Got: FileModeKind(fi.Mode())}
	}
	return os.ErrExist
}

// findDirConflict 从 clean 向上回溯查找阻塞目录创建的非目录节点。
// 目标本身必须是真实目录；祖先路径允许指向目录的有效软链接（如系统目录软链接）。
func findDirConflict(clean string) *PathTypeConflictError {
	cur := clean
	for {
		lfi, err := os.Lstat(cur)
		if err == nil {
			if cur == clean {
				if !lfi.IsDir() {
					return &PathTypeConflictError{Path: cur, Want: "dir", Got: FileModeKind(lfi.Mode())}
				}
				return nil
			}
			sfi, statErr := os.Stat(cur)
			if statErr != nil || !sfi.IsDir() {
				return &PathTypeConflictError{Path: cur, Want: "dir", Got: FileModeKind(lfi.Mode())}
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}

// findAncestorDirConflict 检查 dir 及其所有祖先节点：若存在节点不是有效目录（含悬空软链接），返回 PathTypeConflictError。
func findAncestorDirConflict(dir string) *PathTypeConflictError {
	cur := filepath.Clean(dir)
	for {
		lfi, err := os.Lstat(cur)
		if err == nil {
			sfi, statErr := os.Stat(cur)
			if statErr != nil || !sfi.IsDir() {
				return &PathTypeConflictError{Path: cur, Want: "dir", Got: FileModeKind(lfi.Mode())}
			}
			return nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}
		cur = parent
	}
}
