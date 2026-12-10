package resolver_test

import (
	"reflect"
	"testing"

	"github.com/John-Robertt/AVMC/internal/pipeline/resolver"
	"github.com/John-Robertt/AVMC/internal/protocol"
)

func TestRunExtractsGroupsAndSeparatesUnresolved(t *testing.T) {
	files := []protocol.FileAsset{
		// 扫描根目录名含伪编号 av-2026：根直属视频不应被扫描根目录名干扰。
		{AbsPath: "/data/av-2026/cawd_895_cd2.MP4", RelPath: "cawd_895_cd2.MP4"},
		{AbsPath: "/data/av-2026/clip.mp4", RelPath: "clip.mp4"},
		// 子目录名提供编号（含 Windows 风格反斜杠路径与同编号重复出现）。
		{AbsPath: "/data/av-2026/CAWD.895/part1.mkv", RelPath: `CAWD.895\part1.mkv`},
		{AbsPath: "/data/av-2026/CAWD-895/cawd_895_bonus.mp4", RelPath: "CAWD-895/cawd_895_bonus.mp4"},
		{AbsPath: "/data/av-2026/STARS 123.avi", RelPath: "STARS 123.avi"},
		{AbsPath: "/data/av-2026/CAWD-895_STARS-123.mp4", RelPath: "CAWD-895_STARS-123.mp4"},
		{AbsPath: "/data/av-2026/SAMPLE123.mp4", RelPath: "SAMPLE123.mp4"},
		// 仅提供 AbsPath（RelPath 为空）时回退读取直接父目录。
		{AbsPath: "/data/ABW-010/part2.mp4"},
	}

	env := resolver.Run(protocol.ResolveRequest{Files: files})
	if env.Status != protocol.StatusOK || env.Payload == nil {
		t.Fatalf("期望成功，实际 %#v", env)
	}

	if len(env.Payload.Units) != 3 {
		t.Fatalf("期望 3 个作品单元（ABW-010, CAWD-895, STARS-123），实际 %#v", env.Payload.Units)
	}
	if env.Payload.Units[0].Code != "ABW-010" || len(env.Payload.Units[0].Sources) != 1 {
		t.Fatalf("ABW-010 归组异常: %#v", env.Payload.Units[0])
	}
	if env.Payload.Units[1].Code != "CAWD-895" || len(env.Payload.Units[1].Sources) != 3 {
		t.Fatalf("CAWD-895 归组异常（不应因根目录 av-2026 误杀）: %#v", env.Payload.Units[1])
	}
	if env.Payload.Units[2].Code != "STARS-123" || len(env.Payload.Units[2].Sources) != 1 {
		t.Fatalf("STARS-123 归组异常: %#v", env.Payload.Units[2])
	}

	if len(env.Payload.Unresolved) != 3 {
		t.Fatalf("期望 3 条未识别（歧义 + SAMPLE123 + clip.mp4），实际 %#v", env.Payload.Unresolved)
	}
	amb := env.Payload.Unresolved[0]
	if amb.Reason != protocol.UnresolvedAmbiguous || !reflect.DeepEqual(amb.Candidates, []string{"CAWD-895", "STARS-123"}) {
		t.Fatalf("歧义项不符: %#v", amb)
	}
	if env.Payload.Unresolved[1].Source.RelPath != "SAMPLE123.mp4" || env.Payload.Unresolved[2].Source.RelPath != "clip.mp4" {
		t.Fatalf("无匹配项顺序或内容不符: %#v", env.Payload.Unresolved)
	}
}
