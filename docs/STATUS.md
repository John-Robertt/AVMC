# AVMC 开发状态

本文档记录 AVMC 当前已落地的代码事实与目标设计对齐状态。全部模块重构、三轮独立审查、真实站点验证与 GitHub 自动构建配置均已完成。

---

## 1. 当前已落地事实

- **模块与目录骨架**：已建立根模块 `go.mod`（Go 1.22，外部直接依赖仅 `github.com/PuerkitoBio/goquery`，间接依赖为 `github.com/andybalholm/cascadia` 与 `golang.org/x/net`，全部封闭在 `internal/pipeline/metadata` 中使用）、`cmd/avmc` 入口包，以及 `internal/protocol`、`internal/pipeline/*`（6 个主线包）、`internal/service/*`（4 个外围服务包）、`internal/support/*`（3 个技术底座包）共 15 个包的完整实现与测试。
- **自动化架构边界门禁**：已落地根目录 [`../arch_test.go`](../arch_test.go)（`TestModuleBoundaries`），在生产代码与测试代码两侧自动守卫 `protocol`/`fsx`/`httpx` 仅依赖 Go 标准库、6 个主线模块零横向导入、`cachestore`/`httpx`/`fsx` 精准访问白名单、`support`/`service` 依赖收敛以及 `cmd/avmc` 禁止绕过服务层直连主线或底座。
- **阶段 1（`internal/protocol`）已完成并通过三轮子代理审查**：实现二态 `Envelope`（含 `FailWithPayload` 与跨模块 `Diagnostic.Canceled`）、9 个固定 `ErrorCode`、4 张核心交接单据、6 类强类型 `TelemetryEvent`（含脱敏 `ProxySummary` 与 `run_finished`/`cancelled` 收口）、`RunReport`/`ReportItem` 非破坏性 JSON 序列化契约及完整单测。
- **阶段 2（`internal/support/*`）已完成并通过三轮子代理审查**：
  - `support/fsx`：跨平台 `EnsureDir`、`CheckParentDir`、`CheckSameFilesystem`、`WriteFileAtomicReplace`、`CommitStagedNoOverwrite`、`MoveNoOverwrite`（均带 `PathTypeConflictError` / `CrossDeviceError` 语义与并发竞态测试）。
  - `support/cachestore`：`<path>/cache/providers/<provider>/<CODE>.{html,json}` 只读/读写隔离、路径穿越拦截、读写对称祖先冲突检查与并发测试。
  - `support/httpx`：`NewClient`（显式构造干净 `http.Transport`，代理模式强制 HTTP/1.1 短连接、锁定 ALPN `NextProtos: ["http/1.1"]` 禁用 HTTP/2 多路复用与 keep-alive、独立 8s 拨号器、含 `@`/`/`/`?`/`#` 密码凭据脱敏、无锁 `math/rand/v2` 随机 UA 池、带抖动指数退避重试）与 `ReadAllBounded` 有界读取保护。
- **阶段 3（`internal/pipeline/*`）已完成并通过三轮子代理审查**：
  - `pipeline/scanner`：软链接根目录解析、普通文件过滤、默认与自定义排除目录剪枝（含大小写不敏感分区 `os.SameFile` 适配）及按 `rel_path` 字典序输出。
  - `pipeline/resolver`：纯内存文件名/父目录编号提取（严格由 `rel_path` 提取父目录避免误读扫描根目录名）、跨平台路径分隔符兼容、唯一性判定、稳定归并排序与未匹配分流。
  - `pipeline/planner`：集中维护 `<path>/out/<CODE>/` 布局与派生规则，包含祖先路径与大小写不敏感分区 sidecar 冲突预检、重名去重（保留原大小写）及跨盘 `EXDEV` 预检。
  - `pipeline/metadata`：按站点链对称缓存检索（含残缺 JSON 回退与 `.html` 离线重建）、`javbus`（仅拦截 `/doc/driver-verify` 重定向）与 `javdb`（搜索+详情跳转追踪、`origin-title` 优先、过滤男优与评分解析）单次 DOM 解析、URL 凭据剥离、站点尝试链路记录及离线黄金样本测试（样本位于 `internal/pipeline/metadata/testdata/`）。
  - `pipeline/materializer`：Kodi/Jellyfin/Emby XML NFO 渲染（固定 `name="javdb"` 评分）、带请求头图片下载与防伪 200/解压炸弹校验、基于 `SubImage` 零像素拷贝的右半海报裁切与暂存区原子写盘。
  - `pipeline/committer`：在最后一刻创建 `out/<CODE>`，执行本次待提交制品的无竞态不覆盖落盘、源视频顺序不覆盖移动与中途失败倒序无覆盖回滚。
- **阶段 4（`internal/service/*` & `cmd/avmc`）已完成并通过三轮子代理审查**：
  - `service/config`：CLI 参数解析（支持 `--` 分隔符与空白路径拦截）、`avmc.json` 发现与非对象 JSON 校验、覆盖优先级合并、`[1, 32]` 并发截断与全场景凭据脱敏（禁止 `javdb_base_url` 携带凭据）。
  - `service/reporter`：`RunReport` 稳定排序与汇总投影、根目录存在性保护的 `<path>/cache/report.json` 原子写盘，以及 TTY / 非 TTY 双通道输出分流。
  - `service/presenter`：线程安全的 6 类 `TelemetryEvent` 交互终端渲染器，含真实活跃作品与子阶段心跳、`RunFinished`/`Close` 并发安全停表封口与产物路径提示。
  - `service/orchestrator`：薄管道装配与并发池调度、`dry-run` 零落盘合拢、`<path>/cache/.staging/<run_id>/<CODE>/` 真实目录安全占位与退出回收、基于 `protocol.Diagnostic.Canceled` 的跨模块取消精确识别（保留确定性业务失败、已进提交临界区完整完成提交或回滚）。
  - `cmd/avmc`：完整 CLI 入口、双段 `SIGINT`/`SIGTERM` 信号处理（首次优雅排空、二次立即强退）、TTY 进度分流、`apply` 报告落盘与 `0/1/2` 退出码契约。
- **端到端验证与自动化构建发布**：
  - 已使用代理完成 JavDB 日榜 60 个真实番号的 `dry-run`、`apply`、幂等重跑、本地裁切去重与双站点对称缓存实测验收。
  - 已落地根目录 [`../Dockerfile`](../Dockerfile)、[`../.dockerignore`](../.dockerignore)、提交自动构建工作流 [`../.github/workflows/ci.yml`](../.github/workflows/ci.yml) 与标签发布工作流 [`../.github/workflows/release.yml`](../.github/workflows/release.yml)，并同步更新 [`../README.md`](../README.md)。

---

## 2. 当前差距

无未完成差距；目标设计（[ARCHITECTURE.md](./ARCHITECTURE.md) 与 [PROTOCOL.md](./PROTOCOL.md)）已全部落地并完成清理收口。
