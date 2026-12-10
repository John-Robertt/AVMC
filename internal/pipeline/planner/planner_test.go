package planner_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/John-Robertt/AVMC/internal/pipeline/planner"
	"github.com/John-Robertt/AVMC/internal/protocol"
)

func TestRunFreshTargetCompilesAllOpsAndDeduplicatesMoves(t *testing.T) {
	root := t.TempDir()
	// 预先在 out/CAWD-895 放入已有同名视频（小写），测试已有文件与大小写不敏感去重。
	outDir := filepath.Join(root, "out", "CAWD-895")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "cawd-895.mp4"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	src1 := filepath.Join(root, "d1", "CAWD-895.MP4")
	src2 := filepath.Join(root, "d2", "CAWD-895.MP4")
	for _, p := range []string{src1, src2} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("vid"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	env := planner.Run(protocol.PlanRequest{
		WorkspaceRoot: root,
		Unit: protocol.WorkUnit{
			Code: "CAWD-895",
			Sources: []protocol.FileAsset{
				{AbsPath: src1, RelPath: filepath.Join("d1", "CAWD-895.MP4")},
				{AbsPath: src2, RelPath: filepath.Join("d2", "CAWD-895.MP4")},
			},
		},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil {
		t.Fatalf("期望规划成功，实际 %#v", env)
	}
	p := *env.Payload
	if p.IsNoOp() || !p.RequiresMetadata() {
		t.Fatalf("缺失 sidecar 时应非 NoOp 且需要元数据: %#v", p)
	}
	if len(p.Ops) != 3 ||
		p.Ops[0].Op != protocol.OpRenderNFO ||
		p.Ops[1].Op != protocol.OpDownloadFanart ||
		p.Ops[2].Op != protocol.OpCropPosterFromStagedFanart {
		t.Fatalf("算子顺序不符: %#v", p.Ops)
	}
	if len(p.Moves) != 2 ||
		p.Moves[0].DstRel != filepath.Join("out", "CAWD-895", "CAWD-895__2.MP4") ||
		p.Moves[1].DstRel != filepath.Join("out", "CAWD-895", "CAWD-895__3.MP4") {
		t.Fatalf("大小写不敏感去重目标路径不符: %#v", p.Moves)
	}
}

func TestRunOnlyMissingPosterUsesLocalFanartWithoutMetadata(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out", "CAWD-895")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "CAWD-895.nfo"), []byte("<movie/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "fanart.jpg"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := planner.Run(protocol.PlanRequest{
		WorkspaceRoot: root,
		Unit:          protocol.WorkUnit{Code: "CAWD-895"},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil {
		t.Fatalf("期望规划成功，实际 %#v", env)
	}
	p := *env.Payload
	if p.IsNoOp() || p.RequiresMetadata() {
		t.Fatalf("已有 NFO 与 fanart 仅补 poster 时不应需要抓元数据: %#v", p)
	}
	if len(p.Ops) != 1 || p.Ops[0].Op != protocol.OpCropPosterFromLocalFanart ||
		p.Ops[0].ExistingFanartAbs != filepath.Join(outDir, "fanart.jpg") {
		t.Fatalf("应编译为本地裁切算子: %#v", p.Ops)
	}
}

func TestRunNoOpWhenAllSidecarsExistAndNoMoves(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out", "CAWD-895")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CAWD-895.nfo", "fanart.jpg", "poster.jpg"} {
		if err := os.WriteFile(filepath.Join(outDir, name), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	env := planner.Run(protocol.PlanRequest{
		WorkspaceRoot: root,
		Unit:          protocol.WorkUnit{Code: "CAWD-895"},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil || !env.Payload.IsNoOp() {
		t.Fatalf("期望 IsNoOp=true，实际 %#v", env)
	}
}

func TestRunDetectsTargetAndAncestorConflicts(t *testing.T) {
	// 1. WorkspaceRoot 本身是普通文件（祖先冲突）。
	fileRoot := filepath.Join(t.TempDir(), "root-is-file")
	if err := os.WriteFile(fileRoot, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	envRootFile := planner.Run(protocol.PlanRequest{WorkspaceRoot: fileRoot, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
	if envRootFile.Status != protocol.StatusFailed || envRootFile.Diagnostic.Code != protocol.ErrTargetConflict {
		t.Fatalf("WorkspaceRoot 为文件期望 target_conflict，实际 %#v", envRootFile)
	}

	// 2. out 本身是普通文件。
	root1 := t.TempDir()
	if err := os.WriteFile(filepath.Join(root1, "out"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	env1 := planner.Run(protocol.PlanRequest{WorkspaceRoot: root1, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
	if env1.Status != protocol.StatusFailed || env1.Diagnostic.Code != protocol.ErrTargetConflict {
		t.Fatalf("out 为文件期望 target_conflict，实际 %#v", env1)
	}

	// 3. sidecar 位置是目录。
	root2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root2, "out", "CAWD-895", "poster.jpg"), 0o755); err != nil {
		t.Fatal(err)
	}
	env2 := planner.Run(protocol.PlanRequest{WorkspaceRoot: root2, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
	if env2.Status != protocol.StatusFailed || env2.Diagnostic.Code != protocol.ErrTargetConflict {
		t.Fatalf("poster.jpg 为目录期望 target_conflict，实际 %#v", env2)
	}

	if runtime.GOOS != "windows" {
		// 4. WorkspaceRoot 是悬空软链接 -> target_conflict。
		danglingRoot := filepath.Join(t.TempDir(), "dangling")
		if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), danglingRoot); err != nil {
			t.Fatal(err)
		}
		envDangling := planner.Run(protocol.PlanRequest{WorkspaceRoot: danglingRoot, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
		if envDangling.Status != protocol.StatusFailed || envDangling.Diagnostic.Code != protocol.ErrTargetConflict {
			t.Fatalf("悬空软链接 WorkspaceRoot 期望 target_conflict，实际 %#v", envDangling)
		}

		// 5. sidecar 位置是符号链接 -> target_conflict。
		root3 := t.TempDir()
		outDir := filepath.Join(root3, "out", "CAWD-895")
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		realFile := filepath.Join(root3, "x.jpg")
		if err := os.WriteFile(realFile, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realFile, filepath.Join(outDir, "fanart.jpg")); err != nil {
			t.Fatal(err)
		}
		env3 := planner.Run(protocol.PlanRequest{WorkspaceRoot: root3, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
		if env3.Status != protocol.StatusFailed || env3.Diagnostic.Code != protocol.ErrTargetConflict {
			t.Fatalf("fanart.jpg 为符号链接期望 target_conflict，实际 %#v", env3)
		}
	}

	// 6. 大小写异体 sidecar 目录（在大小写不敏感文件系统上与 fanart.jpg 指向同一条目）必须在规划阶段检出冲突。
	root4 := t.TempDir()
	outDir4 := filepath.Join(root4, "out", "CAWD-895")
	if err := os.MkdirAll(filepath.Join(outDir4, "FANART.JPG"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Lstat(filepath.Join(outDir4, "fanart.jpg")); statErr == nil {
		// 当前测试分区为大小写不敏感文件系统，规划阶段必须识别该目录冲突。
		env4 := planner.Run(protocol.PlanRequest{WorkspaceRoot: root4, Unit: protocol.WorkUnit{Code: "CAWD-895"}})
		if env4.Status != protocol.StatusFailed || env4.Diagnostic.Code != protocol.ErrTargetConflict {
			t.Fatalf("大小写不敏感分区下 FANART.JPG 目录应触发 target_conflict，实际 %#v", env4)
		}
	}
}
