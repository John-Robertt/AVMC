//go:build windows

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	winErrInvalidFunction syscall.Errno = 1  // ERROR_INVALID_FUNCTION
	winErrNotSameDevice   syscall.Errno = 17 // ERROR_NOT_SAME_DEVICE
	winErrNotSupported    syscall.Errno = 50 // ERROR_NOT_SUPPORTED
)

func isEXDEV(err error) bool {
	return errors.Is(err, winErrNotSameDevice)
}

func isLinkUnsupported(err error) bool {
	return errors.Is(err, winErrInvalidFunction) || errors.Is(err, winErrNotSupported)
}

func syncDirBestEffort(dir string) error {
	return nil
}

func checkSameFilesystem(srcPath, dstPath string) error {
	if _, err := os.Lstat(srcPath); err != nil {
		return err
	}
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return err
	}
	dstAbs, err := filepath.Abs(dstPath)
	if err != nil {
		return err
	}
	srcVol := filepath.VolumeName(srcAbs)
	dstVol := filepath.VolumeName(dstAbs)
	if srcVol != "" && dstVol != "" && !strings.EqualFold(srcVol, dstVol) {
		return &CrossDeviceError{
			Src: srcPath,
			Dst: dstPath,
			Err: winErrNotSameDevice,
		}
	}
	return nil
}
