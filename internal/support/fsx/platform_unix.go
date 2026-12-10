//go:build unix

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func isEXDEV(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}

func isLinkUnsupported(err error) bool {
	return errors.Is(err, syscall.EPERM) ||
		errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOSYS)
}

func syncDirBestEffort(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func checkSameFilesystem(srcPath, dstPath string) error {
	srcInfo, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	dstExisting, err := nearestExistingPath(dstPath)
	if err != nil {
		if conflict := findDirConflict(filepath.Dir(dstPath)); conflict != nil {
			return conflict
		}
		return err
	}

	var dstInfo os.FileInfo
	if dstExisting == dstPath {
		// rename 不跟随目标末段软链接，直接取 Lstat 所在设备号（真实目录的 Lstat 与 Stat 设备号相同）。
		lfi, lerr := os.Lstat(dstPath)
		if lerr != nil {
			return lerr
		}
		dstInfo = lfi
	} else {
		// 目标祖先若是指向另一挂载点目录的合法软链接，使用 Stat 解析其真实挂载设备。
		sfi, serr := os.Stat(dstExisting)
		if serr != nil {
			if conflict := findDirConflict(filepath.Dir(dstPath)); conflict != nil {
				return conflict
			}
			return serr
		}
		if !sfi.IsDir() {
			if lfi, lerr := os.Lstat(dstExisting); lerr == nil {
				return &PathTypeConflictError{Path: dstExisting, Want: "dir", Got: FileModeKind(lfi.Mode())}
			}
		}
		dstInfo = sfi
	}

	srcStat, ok1 := srcInfo.Sys().(*syscall.Stat_t)
	dstStat, ok2 := dstInfo.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return nil
	}
	if srcStat.Dev != dstStat.Dev {
		return &CrossDeviceError{Src: srcPath, Dst: dstPath, Err: syscall.EXDEV}
	}
	return nil
}

func nearestExistingPath(p string) (string, error) {
	cur := filepath.Clean(p)
	for {
		if _, err := os.Lstat(cur); err == nil {
			return cur, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		cur = parent
	}
}
