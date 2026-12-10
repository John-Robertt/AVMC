package fsx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
)

func TestWriteFileAtomicReplaceAndEdgeCases(t *testing.T) {
	dir := t.TempDir()

	if err := WriteFileAtomicReplace(dir, "report.json", []byte(`{"v":1}`)); err != nil {
		t.Fatalf("首次 WriteFileAtomicReplace 失败: %v", err)
	}
	if err := WriteFileAtomicReplace(dir, "report.json", []byte(`{"v":2}`)); err != nil {
		t.Fatalf("覆盖 WriteFileAtomicReplace 失败: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil || string(got) != `{"v":2}` {
		t.Fatalf("替换后内容不符: got=%q err=%v", string(got), err)
	}

	// 非法参数与目录冲突。
	if err := WriteFileAtomicReplace("  ", "a.txt", []byte("x")); err == nil {
		t.Fatalf("空 dir 应当报错")
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`} {
		if err := WriteFileAtomicReplace(dir, bad, []byte("x")); err == nil {
			t.Errorf("非法文件名 %q 应当报错", bad)
		}
	}
	conflictDir := filepath.Join(dir, "asdir")
	if err := os.Mkdir(conflictDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomicReplace(dir, "asdir", []byte("x")); !IsPathTypeConflict(err) {
		t.Fatalf("目标为目录期望 PathTypeConflictError，实际 %v", err)
	}

	// 并发覆写同一文件不应残留临时文件或破坏内容完整性。
	concDir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		payload := []byte(fmt.Sprintf(`{"worker":%d}`, i))
		go func(b []byte) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if err := WriteFileAtomicReplace(concDir, "concurrent.json", b); err != nil {
					t.Errorf("并发 WriteFileAtomicReplace 失败: %v", err)
				}
			}
		}(payload)
	}
	wg.Wait()
	entries, err := os.ReadDir(concDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "concurrent.json" {
		t.Fatalf("并发写后目录应仅含目标文件，实际 entries=%v err=%v", entries, err)
	}
}

func TestCommitStagedNoOverwriteAndConflicts(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "cache", ".staging", "CAWD-895")
	outDir := filepath.Join(root, "out", "CAWD-895")
	if err := EnsureDir(staging); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(outDir); err != nil {
		t.Fatal(err)
	}

	// 1. 首次提交成功并自动移除暂存文件。
	staged1 := filepath.Join(staging, "fanart.jpg")
	dst1 := filepath.Join(outDir, "fanart.jpg")
	if err := os.WriteFile(staged1, []byte("jpeg-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitStagedNoOverwrite(staged1, dst1); err != nil {
		t.Fatalf("CommitStagedNoOverwrite 失败: %v", err)
	}
	if got, err := os.ReadFile(dst1); err != nil || string(got) != "jpeg-v1" {
		t.Fatalf("目标文件内容异常: got=%q err=%v", string(got), err)
	}
	if _, err := os.Stat(staged1); !os.IsNotExist(err) {
		t.Fatalf("提交成功后应移除暂存文件，实际 err=%v", err)
	}

	// 2. 同路径 src == dst 返回 os.ErrExist 且保留原文件。
	if err := CommitStagedNoOverwrite(dst1, dst1); !errors.Is(err, os.ErrExist) {
		t.Fatalf("同路径期望 os.ErrExist，实际 %v", err)
	}
	if got, _ := os.ReadFile(dst1); string(got) != "jpeg-v1" {
		t.Fatalf("同路径调用不应修改原文件")
	}

	// 3. 目标父目录不存在应报错且保留暂存源文件。
	stagedOrphan := filepath.Join(staging, "orphan.jpg")
	if err := os.WriteFile(stagedOrphan, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitStagedNoOverwrite(stagedOrphan, filepath.Join(root, "missing-dir", "orphan.jpg")); err == nil {
		t.Fatalf("目标父目录不存在应当报错")
	}
	if _, err := os.Stat(stagedOrphan); err != nil {
		t.Fatalf("失败时不应删除暂存源文件: %v", err)
	}

	// 4. 目标已是普通文件：返回 os.ErrExist 且保留原内容。
	stagedDup := filepath.Join(staging, "fanart-v2.jpg")
	if err := os.WriteFile(stagedDup, []byte("jpeg-v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitStagedNoOverwrite(stagedDup, dst1); !errors.Is(err, os.ErrExist) {
		t.Fatalf("已存在普通文件期望 os.ErrExist，实际 %v", err)
	}

	// 5. 目标是目录：返回 PathTypeConflictError。
	conflictDir := filepath.Join(outDir, "CAWD-895.nfo")
	if err := os.Mkdir(conflictDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stagedNFO := filepath.Join(staging, "CAWD-895.nfo")
	if err := os.WriteFile(stagedNFO, []byte("<movie/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitStagedNoOverwrite(stagedNFO, conflictDir); !IsPathTypeConflict(err) {
		t.Fatalf("目录冲突期望 PathTypeConflictError，实际 %v", err)
	}

	// 6. 目标是符号链接：返回 PathTypeConflictError（Unix）。
	if runtime.GOOS != "windows" {
		symDst := filepath.Join(outDir, "poster.jpg")
		if err := os.Symlink(dst1, symDst); err != nil {
			t.Fatal(err)
		}
		stagedPoster := filepath.Join(staging, "poster.jpg")
		if err := os.WriteFile(stagedPoster, []byte("poster"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := CommitStagedNoOverwrite(stagedPoster, symDst); !IsPathTypeConflict(err) {
			t.Fatalf("符号链接冲突期望 PathTypeConflictError，实际 %v", err)
		}
	}

	// 7. 并发窗口下 EEXIST 后目标被外部删除：必须重试并成功提交，绝不谎报 os.ErrExist。
	stagedVanish := filepath.Join(staging, "vanish.jpg")
	dstVanish := filepath.Join(outDir, "vanish.jpg")
	if err := os.WriteFile(stagedVanish, []byte("relinked"), 0o644); err != nil {
		t.Fatal(err)
	}
	origLink := linkFunc
	t.Cleanup(func() { linkFunc = origLink })
	firstCall := true
	linkFunc = func(oldname, newname string) error {
		if firstCall {
			firstCall = false
			// 首次返回 EEXIST 但磁盘上不留目标文件，模拟外部瞬间删除。
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: os.ErrExist}
		}
		return os.Link(oldname, newname)
	}
	if err := CommitStagedNoOverwrite(stagedVanish, dstVanish); err != nil {
		t.Fatalf("EEXIST 后目标消失应重试成功，实际失败: %v", err)
	}
	if got, _ := os.ReadFile(dstVanish); string(got) != "relinked" {
		t.Fatalf("重试后内容不符: %q", string(got))
	}

	// 8. 并发窗口下 os.Link 遇 EEXIST 且文件仍存在：保留并发写入的原文件。
	stagedConc := filepath.Join(staging, "conc.jpg")
	dstConc := filepath.Join(outDir, "conc.jpg")
	if err := os.WriteFile(stagedConc, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkFunc = func(oldname, newname string) error {
		_ = os.WriteFile(newname, []byte("other"), 0o644)
		return os.Link(oldname, newname)
	}
	if err := CommitStagedNoOverwrite(stagedConc, dstConc); !errors.Is(err, os.ErrExist) {
		t.Fatalf("并发冲突期望 os.ErrExist，实际 %v", err)
	}
	if got, _ := os.ReadFile(dstConc); string(got) != "other" {
		t.Fatalf("并发竞态下覆盖了已有文件: %q", string(got))
	}

	// 9. Unix 下 ENOTSUP 平滑降级；若 src 是目录遇 EPERM 则拒绝降级返回 PathTypeConflictError。
	if runtime.GOOS != "windows" {
		stagedFB := filepath.Join(staging, "fb.nfo")
		dstFB := filepath.Join(outDir, "fb.nfo")
		if err := os.WriteFile(stagedFB, []byte("<movie/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		linkFunc = func(oldname, newname string) error {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.ENOTSUP}
		}
		if err := CommitStagedNoOverwrite(stagedFB, dstFB); err != nil {
			t.Fatalf("硬链接不支持降级失败: %v", err)
		}
		if got, err := os.ReadFile(dstFB); err != nil || string(got) != "<movie/>" {
			t.Fatalf("降级后内容不符: got=%q err=%v", string(got), err)
		}

		// src 是目录遇 EPERM 不应把目录改名为目标文件。
		srcDir := filepath.Join(staging, "bad-dir")
		if err := os.Mkdir(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkFunc = func(oldname, newname string) error {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EPERM}
		}
		if err := CommitStagedNoOverwrite(srcDir, filepath.Join(outDir, "should-not-exist")); !IsPathTypeConflict(err) {
			t.Fatalf("源为目录遇 EPERM 期望 PathTypeConflictError，实际 %v", err)
		}

		// 硬链接返回 EXDEV 包装为 CrossDeviceError。
		linkFunc = func(oldname, newname string) error {
			return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EXDEV}
		}
		if err := CommitStagedNoOverwrite(dst1, filepath.Join(outDir, "exdev.jpg")); !IsCrossDevice(err) {
			t.Fatalf("link 返回 EXDEV 期望 CrossDeviceError，实际 %v", err)
		}
	}
}

func TestEnsureDirParentConflictsAndValidSymlinkAncestor(t *testing.T) {
	dir := t.TempDir()

	if err := EnsureDir("   "); err == nil {
		t.Fatalf("空白 dir 应当报错")
	}

	// 1. 直接目标为普通文件。
	fileOut := filepath.Join(dir, "out")
	if err := os.WriteFile(fileOut, []byte("not-a-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(fileOut); !IsPathTypeConflict(err) {
		t.Fatalf("直接目标文件期望 PathTypeConflictError，实际 %v", err)
	}

	// 2. 父级路径中间为普通文件：out/CAWD-895 必须识别出 out 冲突。
	if err := EnsureDir(filepath.Join(fileOut, "CAWD-895")); !IsPathTypeConflict(err) {
		t.Fatalf("父级为普通文件期望 PathTypeConflictError，实际 %v", err)
	}

	if runtime.GOOS != "windows" {
		// 3. 父级为悬空软链接 -> PathTypeConflictError。
		dangling := filepath.Join(dir, "dangling")
		if err := os.Symlink(filepath.Join(dir, "nowhere"), dangling); err != nil {
			t.Fatal(err)
		}
		if err := EnsureDir(filepath.Join(dangling, "CAWD-895")); !IsPathTypeConflict(err) {
			t.Fatalf("父级悬空软链接期望 PathTypeConflictError，实际 %v", err)
		}

		// 4. 父级为指向目录的有效软链接 -> 合法放行并成功创建子目录。
		realDir := filepath.Join(dir, "real-root")
		if err := os.Mkdir(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		symRoot := filepath.Join(dir, "sym-root")
		if err := os.Symlink(realDir, symRoot); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(symRoot, "out", "CAWD-895")
		if err := EnsureDir(sub); err != nil {
			t.Fatalf("祖先为合法目录软链接应当成功，实际失败: %v", err)
		}
	}
}

func TestRenameEXDEVWrapping(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("EXDEV 仅适用于 Unix")
	}
	origRename := renameFunc
	t.Cleanup(func() { renameFunc = origRename })
	renameFunc = func(src, dst string) error {
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: syscall.EXDEV}
	}
	err := rename("/disk1/a.mp4", "/disk2/a.mp4")
	if !IsCrossDevice(err) {
		t.Fatalf("期望 CrossDeviceError，实际 %v", err)
	}
}

func TestCheckSameFilesystemEdgeCases(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "in", "a.mp4")
	if err := EnsureDir(filepath.Dir(src)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 正常同文件系统预检。
	dst := filepath.Join(root, "out", "CAWD-895", "a.mp4")
	if err := CheckSameFilesystem(src, dst); err != nil {
		t.Fatalf("同文件系统预检不应报错: %v", err)
	}

	// 1b. CommitStagedNoOverwrite / MoveNoOverwrite / Rename 空路径校验，以及 MoveNoOverwrite 删源失败补偿。
	if err := CommitStagedNoOverwrite("", dst); err == nil {
		t.Fatalf("CommitStagedNoOverwrite 空路径应当报错")
	}
	if err := rename("", dst); err == nil {
		t.Fatalf("rename 空路径应当报错")
	}
	mvSrc := filepath.Join(root, "in", "mv.mp4")
	mvDst := filepath.Join(root, "out", "CAWD-895", "mv.mp4")
	if err := EnsureDir(filepath.Dir(mvDst)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mvSrc, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	origRemove := removeFunc
	t.Cleanup(func() { removeFunc = origRemove })
	removeFunc = func(name string) error {
		if name == mvSrc {
			return os.ErrPermission
		}
		return os.Remove(name)
	}
	if err := MoveNoOverwrite(mvSrc, mvDst); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("MoveNoOverwrite 删源失败期望返回 ErrPermission，实际 %v", err)
	}
	if _, err := os.Stat(mvDst); !os.IsNotExist(err) {
		t.Fatalf("MoveNoOverwrite 删源失败后应补偿移除目标硬链接，实际 err=%v", err)
	}
	removeFunc = origRemove
	if err := MoveNoOverwrite(mvSrc, mvDst); err != nil {
		t.Fatalf("正常 MoveNoOverwrite 失败: %v", err)
	}
	if _, err := os.Stat(mvSrc); !os.IsNotExist(err) {
		t.Fatalf("MoveNoOverwrite 成功后源应移除")
	}
	if got, err := os.ReadFile(mvDst); err != nil || string(got) != "movie" {
		t.Fatalf("MoveNoOverwrite 目标内容不符: got=%q err=%v", string(got), err)
	}

	// 2. 源路径不存在 -> 报错。
	if err := CheckSameFilesystem(filepath.Join(root, "in", "missing.mp4"), dst); err == nil {
		t.Fatalf("源路径不存在应当报错")
	}

	// 3. 目标祖先为普通文件 -> PathTypeConflictError。
	fileOut := filepath.Join(root, "bad-out")
	if err := os.WriteFile(fileOut, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckSameFilesystem(src, filepath.Join(fileOut, "CAWD-895", "a.mp4")); !IsPathTypeConflict(err) {
		t.Fatalf("目标祖先为普通文件期望 PathTypeConflictError，实际 %v", err)
	}

	// 4. Unix 下目标末段是悬空软链接（同盘）应通过同盘检查，不误报 ENOENT。
	if runtime.GOOS != "windows" {
		symDst := filepath.Join(root, "dangling-dst.mp4")
		if err := os.Symlink(filepath.Join(root, "nonexistent-target"), symDst); err != nil {
			t.Fatal(err)
		}
		if err := CheckSameFilesystem(src, symDst); err != nil {
			t.Fatalf("目标末段为同盘悬空软链接不应误报失败: %v", err)
		}
	}
}
