# AGENTS.md

## 1. 这个项目做什么

假设本地目录 `/data/videos` 里散落着命名格式不一的视频文件（例如 `cawd_895.mp4`、`CAWD.895/part1.mkv`）。家庭媒体服务器（Plex、Jellyfin、Emby、Kodi）需要每部作品拥有独立目录、标准编号、XML 影片信息文件（`<CODE>.nfo`）、背景大图（`fanart.jpg`）和竖版海报（`poster.jpg`），才能识别并展示海报墙。

AVMC 是一个单二进制 Go 命令行工具，接收视频目录路径，把散乱视频整理为媒体服务器可直接读取的标准归档库：

1. 找出目标目录下的视频文件，提取唯一作品编号 `CODE`（形如 `CAWD-895`），将同一编号的多个视频归为一组。
2. 检查目标归档目录 `<path>/out/<CODE>/` 缺少哪些配套文件（`sidecar`，即 `<CODE>.nfo`、`fanart.jpg`、`poster.jpg`），算出本次需要补齐的文件与移动路径。
3. 通过本地快照缓存或站点（`javbus` / `javdb`）获取作品元数据，生成缺失的配套文件并归档移动视频。
4. 输出结构稳定的运行报告 `RunReport`（支持管道 JSON 输出与 `<path>/cache/report.json` 落盘），供用户或自动化脚本对账排障。

项目提供两种运行模式：
- **`dry-run`（默认预演模式）**：执行只读扫描、编号归组、目标目录检查与元数据连通性校验（缓存以只读方式读取），在校验完成后直接输出规划路径与报告，保持磁盘文件原状。
- **`apply`（落盘归档模式）**：在同分区暂存区生成缺失的配套文件、更新元数据缓存、原子落盘配套文件并将视频移入 `<path>/out/<CODE>/`，最后写出 `<path>/cache/report.json`。

---

## 2. 核心架构工作原理

AVMC 将完整业务拆分为 **6 个首尾衔接的黑盒主线模块**，由外围的**薄管道调度器（`orchestrator`）**负责传递纯数据单据：

```text
scanner（找视频）
  -> resolver（认编号并归组）
  -> planner（看目标目录缺什么、编译操作指令）
  -> metadata（查缓存或抓站点拿作品信息）
  -> materializer（在 cache/.staging 暂存区生成 NFO 与图片）
  -> committer（原子落盘配套文件，最后移动源视频）
```

为了让任意一个模块从零重写甚至换成其他编程语言都不牵动其余模块，代码按 4 个目录组织并由根目录 `arch_test.go` 自动守卫依赖边界：

- `internal/protocol/`：跨模块共享的唯一通用词典。只放可直接序列化为 JSON 的纯数据单据、统一结果信封（`Envelope`）和单向遥测事件（`TelemetryEvent`），保持零内部包依赖。
- `internal/pipeline/`：6 个核心主线模块。每个模块只导入 `internal/protocol` 和自身所需的技术底座，接收请求单据、返回 `Envelope` 信封，主线模块之间保持零横向导入。
- `internal/service/`：4 个系统级外围服务——`config`（参数与配置文件合并拆分）、`orchestrator`（单据路由、并发控制、`dry-run` 合拢与信号优雅退出）、`presenter`（订阅遥测事件渲染终端实时进度）、`reporter`（排序汇总信封输出 `RunReport`）。
- `internal/support/`：3 个模块内技术底座——`cachestore`（仅供 `metadata` 内部读写快照缓存）、`httpx`（代理池短连接轮换、内置随机 UA、有界读取与退避重试）、`fsx`（同目录临时文件、`fsync`、无竞态不覆盖提交与跨盘 `EXDEV` 识别）。

---

## 3. 工作区与临时历史参考资料

- **活跃开发范围（`cmd/`、`internal/`、`docs/`、`arch_test.go`）**：所有设计与代码均在此从零独立构建。
- **临时参考目录（`legacy-v1/`）**：存放重构前的旧版归档快照（含旧源码与站点 HTML 测试样本），原状只读冻结，仅供开发期间核对外部参数行为、NFO XML 标签细节与站点页面样本时查阅。保留条件：仅在 `docs/STATUS.md` 所列模块尚未全部完成端到端验收前保留；待全部模块验收通过后，直接删除 `legacy-v1/` 及本条说明。

---

## 4. 文档路由与单一信息源

每类信息固定维护在一份文档中，按主题直接查阅或更新对应文件：

| 你要了解或修改什么 | 先读文档 | 对应代码位置 |
| --- | --- | --- |
| 文档全貌与阅读顺序 | `docs/README.md` | — |
| 6 个主线模块、服务模块职责与工程机制（暂存区、`dry-run` 短路、依赖边界） | `docs/ARCHITECTURE.md` | `arch_test.go`、`internal/pipeline/`、`internal/service/`、`internal/support/` |
| 跨模块数据单据、`Envelope` 信封、遥测事件与对外 CLI / `avmc.json` / `RunReport` 契约 | `docs/PROTOCOL.md` | `internal/protocol/`、`cmd/avmc/`、`internal/service/config/`、`internal/service/reporter/` |
| 当前已实现代码、待完成开发项与推进顺序 | `docs/STATUS.md` | 全仓各包 |

维护文档时保持三种状态清晰可辨：
- **目标设计**写在 `docs/ARCHITECTURE.md` 与 `docs/PROTOCOL.md` 中；
- **当前已实现能力与待开发差距**写在 `docs/STATUS.md` 中；
- **用户使用说明**随可运行功能落地同步写入根目录 `README.md`。

---

## 5. 写作与代码协作准则

1. **费曼式正向表达**：写给人读的所有文字（代码注释、文档、错误提示、提交信息与对话回复），直接写明“哪个角色拿到什么输入、执行什么动作、产出什么具体结果”。遇到设计取舍时，用一句白话讲清背后的物理或业务原因；表达规则时，直接写明达成目标的正向做法。
2. **先查清事实再动手**：修改代码前先读对应主题文档与现有包代码；重构过渡期内若需核对站点页面样本或历史兼容细节，可只读查阅 `legacy-v1/` 中的测试与代码证据。
3. **验证与文档同步**：
   - 代码变更完成后，在根目录执行 `go test ./...`（覆盖单元测试与 `TestModuleBoundaries` 架构边界检查）和 `go vet ./...` 验证结果。
   - 当变更推进了模块实现进度或调整了协议字段时，同步更新 `docs/STATUS.md` 或 `docs/PROTOCOL.md`。
