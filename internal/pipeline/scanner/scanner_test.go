package scanner_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/John-Robertt/AVMC/internal/pipeline/scanner"
	"github.com/John-Robertt/AVMC/internal/protocol"
)

func TestRunFiltersExcludesAndSortsDeterministically(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel string) {
		t.Helper()
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("b/CAWD-895.MP4")
	mustWrite("a/STARS-123.mkv")
	mustWrite("root.avi")
	mustWrite("a/readme.txt")
	mustWrite("a/poster.jpg")
	mustWrite("out/CAWD-895/CAWD-895.mp4")
	mustWrite("cache/tmp.mp4")
	mustWrite("temp/ignore.mp4")
	mustWrite("sub/skip/ignore2.mkv")
	mustWrite("single-skip.mp4")

	// 树内符号链接文件/悬空符号链接/符号链接目录均应跳过。
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "root.avi"), filepath.Join(root, "link-video.mp4")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "missing.mp4"), filepath.Join(root, "dangling.mp4")); err != nil {
			t.Fatal(err)
		}
		extDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(extDir, "EXT-001.mp4"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extDir, filepath.Join(root, "symdir.mp4")); err != nil {
			t.Fatal(err)
		}
	}

	absSkip := filepath.Join(root, "sub", "skip")
	env := scanner.Run(protocol.ScanRequest{
		RootDir:     root,
		ExcludeDirs: []string{"temp/", absSkip, "single-skip.mp4", "   "},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil {
		t.Fatalf("期望扫描成功，实际 %#v", env)
	}

	want := []string{
		filepath.Join("a", "STARS-123.mkv"),
		filepath.Join("b", "CAWD-895.MP4"),
		"root.avi",
	}
	if len(env.Payload.Files) != len(want) {
		t.Fatalf("扫描数量不符: got=%#v want=%v", env.Payload.Files, want)
	}
	for i, w := range want {
		got := env.Payload.Files[i]
		if got.RelPath != w || got.AbsPath != filepath.Join(root, w) {
			t.Errorf("files[%d] = %#v, want rel=%q", i, got, w)
		}
	}
}

func TestRunSymlinkRootAndRootExclusions(t *testing.T) {
	if runtime.GOOS != "windows" {
		realRoot := t.TempDir()
		if err := os.MkdirAll(filepath.Join(realRoot, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realRoot, "sub", "CAWD-895.mp4"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(realRoot, "out"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realRoot, "out", "OLD-001.mp4"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}

		// 即使软链接目录名以 .mp4 结尾，也应正确跟随遍历其内部视频。
		linkRoot := filepath.Join(t.TempDir(), "videos.mp4")
		if err := os.Symlink(realRoot, linkRoot); err != nil {
			t.Fatal(err)
		}
		env := scanner.Run(protocol.ScanRequest{RootDir: linkRoot})
		if env.Status != protocol.StatusOK || len(env.Payload.Files) != 1 || env.Payload.Files[0].RelPath != filepath.Join("sub", "CAWD-895.mp4") {
			t.Fatalf("软链接根目录遍历结果异常: %#v", env)
		}
		if env.Payload.Files[0].AbsPath != filepath.Join(linkRoot, "sub", "CAWD-895.mp4") {
			t.Fatalf("逻辑 AbsPath 异常: %q", env.Payload.Files[0].AbsPath)
		}

		// 排除 "/" 或 "." 均应跳过整个目录树。
		for _, excl := range []string{"/", "."} {
			envEx := scanner.Run(protocol.ScanRequest{RootDir: realRoot, ExcludeDirs: []string{excl}})
			if envEx.Status != protocol.StatusOK || len(envEx.Payload.Files) != 0 {
				t.Fatalf("排除 %q 期望返回空列表，实际 %#v", excl, envEx)
			}
		}
	}
	// 在大小写不敏感分区（如 macOS APFS / Windows NTFS）上，OUT/ 与 out/ 指向同一物理目录，必须同样被剪枝。
	caseRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(caseRoot, "OUT", "CAWD-895"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caseRoot, "OUT", "CAWD-895", "CAWD-895.mp4"), []byte("archived"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(caseRoot, "out")); statErr == nil {
		envCase := scanner.Run(protocol.ScanRequest{RootDir: caseRoot})
		if envCase.Status != protocol.StatusOK || len(envCase.Payload.Files) != 0 {
			t.Fatalf("大小写不敏感分区下 OUT/ 应被排除，实际 %#v", envCase)
		}
	}
}

func TestRunRejectsInvalidRoots(t *testing.T) {
	if env := scanner.Run(protocol.ScanRequest{RootDir: "  "}); env.Status != protocol.StatusFailed || env.Diagnostic.Code != protocol.ErrIOFailed {
		t.Fatalf("空目录期望 ErrIOFailed，实际 %#v", env)
	}

	fileRoot := filepath.Join(t.TempDir(), "not-a-dir.mp4")
	if err := os.WriteFile(fileRoot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if env := scanner.Run(protocol.ScanRequest{RootDir: fileRoot}); env.Status != protocol.StatusFailed || env.Diagnostic.Code != protocol.ErrIOFailed {
		t.Fatalf("非目录根期望 ErrIOFailed，实际 %#v", env)
	}
}
