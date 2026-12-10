//go:build !unix && !windows

package fsx

import "os"

func isEXDEV(err error) bool { return false }

func isLinkUnsupported(err error) bool { return false }

func syncDirBestEffort(dir string) error { return nil }

func checkSameFilesystem(srcPath, dstPath string) error {
	_, err := os.Lstat(srcPath)
	return err
}
