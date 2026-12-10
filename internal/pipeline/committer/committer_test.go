package committer_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/John-Robertt/AVMC/internal/pipeline/committer"
	"github.com/John-Robertt/AVMC/internal/protocol"
)

func TestRunCommitsArtifactsPreservesExistingSidecarAndMovesVideos(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "cache", ".staging", "r1", "CAWD-895")
	outDir := filepath.Join(root, "out", "CAWD-895")
	inDir := filepath.Join(root, "in")
	for _, d := range []string{staging, inDir, outDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 已存在的普通文件 fanart.jpg 不得被覆盖，且对应暂存文件应顺手清理。
	existingFanart := filepath.Join(outDir, "fanart.jpg")
	if err := os.WriteFile(existingFanart, []byte("old-fanart"), 0o644); err != nil {
		t.Fatal(err)
	}
	stagedFanart := filepath.Join(staging, "fanart.jpg")
	if err := os.WriteFile(stagedFanart, []byte("new-fanart"), 0o644); err != nil {
		t.Fatal(err)
	}

	stagedNFO := filepath.Join(staging, "CAWD-895.nfo")
	if err := os.WriteFile(stagedNFO, []byte("<movie/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcVid := filepath.Join(inDir, "CAWD-895.mp4")
	if err := os.WriteFile(srcVid, []byte("video-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	dstVid := filepath.Join(outDir, "CAWD-895.mp4")
	env := committer.Run(protocol.CommitRequest{
		TargetDir: outDir,
		Artifacts: []protocol.StagedArtifact{
			{StagedAbs: stagedNFO, TargetAbs: filepath.Join(outDir, "CAWD-895.nfo")},
			{StagedAbs: stagedFanart, TargetAbs: existingFanart},
		},
		Moves: []protocol.FileMove{{
			Src:    protocol.FileAsset{AbsPath: srcVid, RelPath: filepath.Join("in", "CAWD-895.mp4")},
			DstAbs: dstVid,
			DstRel: filepath.Join("out", "CAWD-895", "CAWD-895.mp4"),
		}},
	})
	if env.Status != protocol.StatusOK || env.Payload == nil || len(env.Payload.Files) != 1 || env.Payload.Files[0].Status != protocol.FileMoved {
		t.Fatalf("期望提交与移动成功，实际 %#v", env)
	}
	if got, _ := os.ReadFile(existingFanart); string(got) != "old-fanart" {
		t.Fatalf("已有普通文件 fanart.jpg 被覆盖: %q", string(got))
	}
	if _, err := os.Stat(stagedFanart); !os.IsNotExist(err) {
		t.Fatalf("跳过覆盖后应清理无用暂存文件 stagedFanart")
	}
	if _, err := os.Stat(srcVid); !os.IsNotExist(err) {
		t.Fatalf("源视频应已移走")
	}
	if got, err := os.ReadFile(dstVid); err != nil || string(got) != "video-bytes" {
		t.Fatalf("目标视频内容不符: got=%q err=%v", string(got), err)
	}
}

func TestRunNoOpDoesNotCreateDirectory(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "out", "CAWD-895")
	env := committer.Run(protocol.CommitRequest{TargetDir: outDir})
	if env.Status != protocol.StatusOK || len(env.Payload.Files) != 0 {
		t.Fatalf("空提交期望成功: %#v", env)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("空提交不应创建目标目录")
	}
}

func TestRunSidecarFailureBlocksVideoMove(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out", "CAWD-895")
	inDir := filepath.Join(root, "in")
	if err := os.MkdirAll(filepath.Join(outDir, "fanart.jpg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcVid := filepath.Join(inDir, "CAWD-895.mp4")
	if err := os.WriteFile(srcVid, []byte("vid"), 0o644); err != nil {
		t.Fatal(err)
	}
	stagedFanart := filepath.Join(root, "cache", "f.jpg")
	if err := os.MkdirAll(filepath.Dir(stagedFanart), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagedFanart, []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := committer.Run(protocol.CommitRequest{
		TargetDir: outDir,
		Artifacts: []protocol.StagedArtifact{{
			StagedAbs: stagedFanart,
			TargetAbs: filepath.Join(outDir, "fanart.jpg"),
		}},
		Moves: []protocol.FileMove{{
			Src:    protocol.FileAsset{AbsPath: srcVid, RelPath: "in/CAWD-895.mp4"},
			DstAbs: filepath.Join(outDir, "CAWD-895.mp4"),
			DstRel: "out/CAWD-895/CAWD-895.mp4",
		}},
	})
	if env.Status != protocol.StatusFailed || env.Diagnostic.Code != protocol.ErrTargetConflict {
		t.Fatalf("期望 target_conflict，实际 %#v", env)
	}
	if env.Payload == nil || len(env.Payload.Files) != 1 || env.Payload.Files[0].Status != protocol.FileFailed {
		t.Fatalf("sidecar 失败时全部视频应标为 failed: %#v", env.Payload)
	}
	if _, err := os.Stat(srcVid); err != nil {
		t.Fatalf("sidecar 失败后源视频必须留在原处，实际 err=%v", err)
	}
}

func TestRunPartialMoveFailureRollsBackAndHandlesConcurrentExist(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out", "CAWD-895")
	inDir := filepath.Join(root, "in")
	for _, d := range []string{inDir, outDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	src1 := filepath.Join(inDir, "cd1.mp4")
	src2 := filepath.Join(inDir, "cd2.mp4")
	src3 := filepath.Join(inDir, "cd3.mp4")
	for p, body := range map[string]string{src1: "part1", src2: "part2", src3: "part3"} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟并发写入：第 2 个目标位置已被外部创建同名文件，必须拒绝覆盖并带路径诊断信息。
	dst2 := filepath.Join(outDir, "cd2.mp4")
	if err := os.WriteFile(dst2, []byte("external-video"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := committer.Run(protocol.CommitRequest{
		TargetDir: outDir,
		Moves: []protocol.FileMove{
			{
				Src:    protocol.FileAsset{AbsPath: src1, RelPath: "in/cd1.mp4"},
				DstAbs: filepath.Join(outDir, "cd1.mp4"),
				DstRel: "out/CAWD-895/cd1.mp4",
			},
			{
				Src:    protocol.FileAsset{AbsPath: src2, RelPath: "in/cd2.mp4"},
				DstAbs: dst2,
				DstRel: "out/CAWD-895/cd2.mp4",
			},
			{
				Src:    protocol.FileAsset{AbsPath: src3, RelPath: "in/cd3.mp4"},
				DstAbs: filepath.Join(outDir, "cd3.mp4"),
				DstRel: "out/CAWD-895/cd3.mp4",
			},
		},
	})

	if env.Status != protocol.StatusFailed || env.Diagnostic.Code != protocol.ErrMoveFailed {
		t.Fatalf("期望 ErrMoveFailed，实际 %#v", env)
	}
	if !strings.Contains(env.Diagnostic.Message, "in/cd2.mp4") || !strings.Contains(env.Diagnostic.Message, "out/CAWD-895/cd2.mp4") {
		t.Fatalf("并发目标冲突诊断应包含源与目标相对路径: %q", env.Diagnostic.Message)
	}
	if env.Payload == nil || len(env.Payload.Files) != 3 ||
		env.Payload.Files[0].Status != protocol.FileRolledBack ||
		env.Payload.Files[1].Status != protocol.FileFailed ||
		env.Payload.Files[2].Status != protocol.FilePlanned {
		t.Fatalf("文件回滚状态不符合契约: %#v", env.Payload)
	}
	if got, _ := os.ReadFile(dst2); string(got) != "external-video" {
		t.Fatalf("目标已存在视频绝不可被覆盖: %q", string(got))
	}
	if got, _ := os.ReadFile(src1); string(got) != "part1" {
		t.Fatalf("第 1 个视频应已回滚至原位: %q", string(got))
	}
	if _, err := os.Stat(src3); err != nil {
		t.Fatalf("第 3 个视频不应被移动")
	}
}

func TestRunSameStagedAndTargetPathDoesNotDeleteTarget(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "out", "CAWD-895")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outDir, "fanart.jpg")
	if err := os.WriteFile(target, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := committer.Run(protocol.CommitRequest{
		TargetDir: outDir,
		Artifacts: []protocol.StagedArtifact{{StagedAbs: target, TargetAbs: target}},
	})
	if env.Status != protocol.StatusOK {
		t.Fatalf("相同路径且文件已存在应跳过并成功: %#v", env)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "precious" {
		t.Fatalf("目标文件绝不可被误删: got=%q err=%v", string(got), err)
	}
}
