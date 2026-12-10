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
	ImportPath   string   `json:"ImportPath"`
	Imports      []string `json:"Imports"`
	TestImports  []string `json:"TestImports"`
	XTestImports []string `json:"XTestImports"`
}

// TestModuleBoundaries 自动验证 AVMC 的模块隔离与单向依赖边界（同时覆盖生产代码与测试代码）：
// 1. internal/protocol、internal/support/fsx、internal/support/httpx 仅使用 Go 标准库（零内部包与零第三方依赖）。
// 2. internal/pipeline/* 六个主线模块彼此独立，只导入 internal/protocol、允许的 support 底座或自身子包。
// 3. 精准收口技术底座的消费白名单：cachestore 仅开放给 metadata；httpx 仅开放给 metadata 与 materializer；fsx 仅开放给 planner、materializer、committer、cachestore 与 reporter。
// 4. internal/support/cachestore 仅允许导入 internal/protocol 与 internal/support/fsx。
// 5. internal/service/* 按各自白名单依赖：config/presenter 仅导入 protocol，reporter 仅导入 protocol 与 fsx，orchestrator 仅导入 protocol、pipeline/* 与 service/reporter。
// 6. cmd/avmc 仅允许导入 internal/protocol 与 internal/service/*，避免绕过调度层直连主线模块或底层底座。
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
		checkImports(t, rel, "生产代码", p.Imports)
		checkImports(t, rel, "包内测试", p.TestImports)
		checkImports(t, rel, "外部测试", p.XTestImports)
	}
}

func checkImports(t *testing.T, rel, scope string, imports []string) {
	t.Helper()
	for _, imp := range imports {
		// 规则 1：protocol、support/fsx、support/httpx 仅允许使用 Go 标准库（测试允许导入自身包）。
		if isPkgOrSub(rel, "internal/protocol") ||
			isPkgOrSub(rel, "internal/support/fsx") ||
			isPkgOrSub(rel, "internal/support/httpx") {
			if isStdlib(imp) {
				continue
			}
			if scope != "生产代码" && trimModule(imp) == rel {
				continue
			}
			t.Errorf("基础包 %s（%s）仅允许使用 Go 标准库，检测到越界导入 %s", rel, scope, imp)
			continue
		}

		if imp != modulePrefix && !strings.HasPrefix(imp, modulePrefix+"/") {
			continue
		}
		impRel := trimModule(imp)
		if scope != "生产代码" && impRel == rel {
			continue
		}

		// 规则 2：cachestore 仅开放给 pipeline/metadata（及自身子包）。
		if isPkgOrSub(impRel, "internal/support/cachestore") {
			if !isPkgOrSub(rel, "internal/pipeline/metadata") && !isPkgOrSub(rel, "internal/support/cachestore") {
				t.Errorf("缓存底座 %s 仅供 internal/pipeline/metadata 内部封装，检测到 %s（%s）越界导入", impRel, rel, scope)
			}
		}

		// 规则 3：httpx 仅开放给 pipeline/metadata 与 pipeline/materializer（及自身子包）。
		if isPkgOrSub(impRel, "internal/support/httpx") {
			if !isPkgOrSub(rel, "internal/pipeline/metadata") &&
				!isPkgOrSub(rel, "internal/pipeline/materializer") &&
				!isPkgOrSub(rel, "internal/support/httpx") {
				t.Errorf("网络底座 %s 仅供 metadata 与 materializer 使用，检测到 %s（%s）越界导入", impRel, rel, scope)
			}
		}

		// 规则 3b：fsx 仅开放给 planner、materializer、committer、cachestore 与 reporter（及自身子包）。
		if isPkgOrSub(impRel, "internal/support/fsx") {
			if !isPkgOrSub(rel, "internal/pipeline/planner") &&
				!isPkgOrSub(rel, "internal/pipeline/materializer") &&
				!isPkgOrSub(rel, "internal/pipeline/committer") &&
				!isPkgOrSub(rel, "internal/support/cachestore") &&
				!isPkgOrSub(rel, "internal/service/reporter") &&
				!isPkgOrSub(rel, "internal/support/fsx") {
				t.Errorf("文件系统底座 %s 仅供 planner/materializer/committer/cachestore/reporter 使用，检测到 %s（%s）越界导入", impRel, rel, scope)
			}
		}

		// 规则 4：主线模块仅允许导入 protocol、允许的 support 底座或自身子包。
		if stage, ok := pipelineStage(rel); ok {
			allowed := isPkgOrSub(impRel, "internal/protocol") ||
				isPkgOrSub(impRel, "internal/support") ||
				isPkgOrSub(impRel, "internal/pipeline/"+stage)
			if !allowed {
				t.Errorf("主线模块 %s（%s）仅允许导入 internal/protocol、允许的 support 底座或自身子包，检测到越界导入 %s", rel, scope, impRel)
			}
		}

		// 规则 5：support 技术底座白名单（未登记的 support 子包自动报错）。
		if isPkgOrSub(rel, "internal/support") {
			switch {
			case isPkgOrSub(rel, "internal/support/cachestore"):
				if !isPkgOrSub(impRel, "internal/protocol") &&
					!isPkgOrSub(impRel, "internal/support/fsx") &&
					!isPkgOrSub(impRel, "internal/support/cachestore") {
					t.Errorf("缓存底座 %s（%s）仅允许导入 protocol 与 fsx，检测到越界导入 %s", rel, scope, impRel)
				}
			default:
				t.Errorf("未登记的技术底座包 %s（%s）存在内部导入 %s，请先在 arch_test.go 登记依赖规则", rel, scope, impRel)
			}
		}

		// 规则 6：service 外围服务依赖白名单（未登记的 service 子包自动报错）。
		if isPkgOrSub(rel, "internal/service") {
			switch {
			case isPkgOrSub(rel, "internal/service/config"):
				if !isPkgOrSub(impRel, "internal/protocol") && !isPkgOrSub(impRel, "internal/service/config") {
					t.Errorf("配置服务 %s（%s）仅允许导入 internal/protocol，检测到越界导入 %s", rel, scope, impRel)
				}
			case isPkgOrSub(rel, "internal/service/presenter"):
				if !isPkgOrSub(impRel, "internal/protocol") && !isPkgOrSub(impRel, "internal/service/presenter") {
					t.Errorf("进度展示服务 %s（%s）仅允许导入 internal/protocol，检测到越界导入 %s", rel, scope, impRel)
				}
			case isPkgOrSub(rel, "internal/service/reporter"):
				if !isPkgOrSub(impRel, "internal/protocol") &&
					!isPkgOrSub(impRel, "internal/support/fsx") &&
					!isPkgOrSub(impRel, "internal/service/reporter") {
					t.Errorf("报告服务 %s（%s）仅允许导入 internal/protocol 与 internal/support/fsx，检测到越界导入 %s", rel, scope, impRel)
				}
			case isPkgOrSub(rel, "internal/service/orchestrator"):
				if !isPkgOrSub(impRel, "internal/protocol") &&
					!isPkgOrSub(impRel, "internal/pipeline") &&
					!isPkgOrSub(impRel, "internal/service/reporter") &&
					!isPkgOrSub(impRel, "internal/service/orchestrator") {
					t.Errorf("调度服务 %s（%s）仅允许导入 protocol、pipeline/* 与 service/reporter，检测到越界导入 %s", rel, scope, impRel)
				}
			default:
				t.Errorf("未登记的服务包 %s（%s）存在内部导入 %s，请先在 arch_test.go 登记依赖规则", rel, scope, impRel)
			}
		}

		// 规则 7：命令行入口 cmd/avmc 仅允许导入 protocol 与 service/*，不直接越层调用 pipeline/* 或 support/*。
		if isPkgOrSub(rel, "cmd/avmc") {
			if !isPkgOrSub(impRel, "internal/protocol") &&
				!isPkgOrSub(impRel, "internal/service") &&
				!isPkgOrSub(impRel, "cmd/avmc") {
				t.Errorf("命令行入口 %s（%s）仅允许导入 internal/protocol 与 internal/service/*，检测到越界导入 %s", rel, scope, impRel)
			}
		}
	}
}

func trimModule(importPath string) string {
	return strings.TrimPrefix(strings.TrimPrefix(importPath, modulePrefix), "/")
}

func isPkgOrSub(relPath, prefix string) bool {
	prefix = strings.TrimSuffix(prefix, "/")
	return relPath == prefix || strings.HasPrefix(relPath, prefix+"/")
}

func isStdlib(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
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
