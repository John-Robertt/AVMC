package arch_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"testing"
)

const modulePrefix = "github.com/John-Robertt/AVMC"

type listedPkg struct {
	ImportPath string   `json:"ImportPath"`
	Imports    []string `json:"Imports"`
}

// TestModuleBoundaries 自动验证 AVMC 的模块隔离与单向依赖规则：
// 1. internal/protocol 只承载纯数据协议，不依赖仓库内任何其他包。
// 2. internal/pipeline/* 六个核心主线模块彼此独立，只导入 internal/protocol、internal/support/* 或自身子包。
// 3. internal/support/cachestore 完全内聚在 metadata 黑盒内，仅供 internal/pipeline/metadata 导入。
// 4. internal/support/* 技术底座只向底层收敛，不反向导入 pipeline、service 或 cmd。
func TestModuleBoundaries(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", "./...")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("执行 go list 失败: %v", err)
	}

	var pkgs []listedPkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPkg
		if err := dec.Decode(&p); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("解析 go list JSON 失败: %v", err)
		}
		pkgs = append(pkgs, p)
	}

	if len(pkgs) == 0 {
		t.Fatal("未发现任何 Go 包")
	}

	for _, p := range pkgs {
		rel := trimModule(p.ImportPath)
		for _, imp := range p.Imports {
			if !strings.HasPrefix(imp, modulePrefix) {
				continue
			}
			impRel := trimModule(imp)

			// 规则 1：protocol 保持零内部依赖。
			if rel == "internal/protocol" || strings.HasPrefix(rel, "internal/protocol/") {
				t.Errorf("协议包 %s 应当保持零内部依赖，实际导入了 %s", rel, impRel)
			}

			// 规则 2：主线模块彼此零横向导入，且不反向依赖 service / cmd。
			if stage, ok := pipelineStage(rel); ok {
				if otherStage, isPipeline := pipelineStage(impRel); isPipeline && otherStage != stage {
					t.Errorf("主线模块 %s 应当保持黑盒独立，检测到跨主线模块导入 %s", rel, impRel)
				}
				if strings.HasPrefix(impRel, "internal/service/") || strings.HasPrefix(impRel, "cmd/") {
					t.Errorf("主线模块 %s 只消费纯数据单据，不应反向导入外围服务或入口包 %s", rel, impRel)
				}
			}

			// 规则 3：cachestore 仅对 pipeline/metadata 开放。
			if impRel == "internal/support/cachestore" || strings.HasPrefix(impRel, "internal/support/cachestore/") {
				if stage, ok := pipelineStage(rel); !ok || stage != "metadata" {
					if rel != "internal/support/cachestore" && !strings.HasPrefix(rel, "internal/support/cachestore/") {
						t.Errorf("缓存底座 %s 仅供 internal/pipeline/metadata 内部封装使用，检测到 %s 导入了它", impRel, rel)
					}
				}
			}

			// 规则 4：support 技术底座不反向依赖上层。
			if strings.HasPrefix(rel, "internal/support/") {
				if strings.HasPrefix(impRel, "internal/pipeline/") ||
					strings.HasPrefix(impRel, "internal/service/") ||
					strings.HasPrefix(impRel, "cmd/") {
					t.Errorf("技术底座 %s 不应反向导入上层包 %s", rel, impRel)
				}
			}
		}
	}
}

func trimModule(importPath string) string {
	return strings.TrimPrefix(strings.TrimPrefix(importPath, modulePrefix), "/")
}

func pipelineStage(relPath string) (string, bool) {
	const prefix = "internal/pipeline/"
	if !strings.HasPrefix(relPath, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(relPath, prefix)
	stage, _, _ := strings.Cut(rest, "/")
	if stage == "" {
		return "", false
	}
	return stage, true
}
