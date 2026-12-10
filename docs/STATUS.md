# AVMC 开发状态与构建路线

本文档记录 AVMC 当前已经落地的代码事实、与目标设计之间的待完成差距，以及下一步模块构建顺序。每完成一个阶段，在此同步更新状态。

---

## 1. 当前已落地事实

- **模块与目录骨架**：已初始化根模块 `go.mod`（Go 1.22，当前零外部依赖）、`cmd/avmc` 入口包，以及 `internal/protocol`、`internal/pipeline/*`（6 个主线包）、`internal/service/*`（4 个外围服务包）、`internal/support/*`（3 个技术底座包）共 15 个包的目录与职责边界说明。
- **自动化架构边界门禁**：已落地根目录 [`../arch_test.go`](../arch_test.go)（`TestModuleBoundaries`），通过 `go test ./...` 自动校验 `protocol` 零内部依赖、6 个主线模块零横向导入、`cachestore` 专属内聚于 `metadata` 以及 `support` 底座单向收敛。
- **架构与协议规范文档**：已建立 [ARCHITECTURE.md](./ARCHITECTURE.md) 与 [PROTOCOL.md](./PROTOCOL.md) 目标设计基线。
- **临时参考资料冻结**：旧版代码与站点 HTML 测试样本暂存于 [`../legacy-v1/`](../legacy-v1/)（只读冻结，仅供重构期间核对外部行为细节与测试样本；待下方 4 个阶段全部验收通过后删除 `legacy-v1/` 及本项记录）。

---

## 2. 当前差距与分阶段构建顺序

按依赖关系从底层向顶层推进，使每一阶段写完都能独立通过单元测试与 `arch_test.go` 边界检查：

### 阶段 1：定型跨模块数据协议（`internal/protocol`）
- **待实现内容**：落地 `Envelope`、9 个错误码常量、4 张主线业务单据（`FileAsset` / `WorkUnit` / `UnitChangePlan` 及算子变体 / `WorkMetadata` / `StagedArtifact` / `CommitReceipt`）、5 类强类型 `TelemetryEvent` 与 `RunReport` JSON 结构体，并编写 JSON 序列化往返一致性测试（含空切片序列化为 `[]` 的验证）。

### 阶段 2：构建黑盒内技术底座（`internal/support/*`）
- **待实现内容**：
  1. `support/fsx`：同目录临时文件写入、`fsync`、基于硬链接/系统原语的无竞态不覆盖提交、原子覆盖替换与跨分区 `EXDEV` 判定（含跨平台测试）。
  2. `support/cachestore`：`<path>/cache/providers/<provider>/<CODE>.{html,json}` 读写与 `read_only` 守卫。
  3. `support/httpx`：代理池禁用 `keep-alive` 连接策略、无锁随机 UA 池、有界响应体 `LimitReader` 与带抖动的指数退避重试。

### 阶段 3：逐个实现 6 个独立主线黑盒模块（`internal/pipeline/*`）
6 个主线模块仅依赖阶段 1 的 `protocol`（及各自所需的阶段 2 底座），可独立开发并配套语料/Fixture 黄金测试：
1. `pipeline/scanner`：免多余 `stat` 的目录遍历、排除剪枝与 `FileAsset` 输出。
2. `pipeline/resolver`：文件名与父目录编号提取、唯一性判定、多文件归并排序与未匹配分流。
3. `pipeline/planner`：`out/<CODE>` 状态读取、路径类型冲突与跨盘预检、制品派生算子编译与重名去重路径分配。
4. `pipeline/metadata`：按站点链对称查找缓存（支持 `.html` 离线重解析）、`javbus` / `javdb` 页面抓取与 HTML 解析、带请求头的远程资源输出与轨迹记录。
5. `pipeline/materializer`：在 `<path>/cache/.staging/` 内执行 NFO XML 编码、带请求头图片下载与基于 `SubImage` 零像素拷贝的海报右半裁切。
6. `pipeline/committer`：在最后一刻创建 `out/<CODE>`，执行配套文件不覆盖原子提交、源视频顺序移动与失败倒序回滚。

### 阶段 4：装配外围服务与命令行入口（`internal/service/*` & `cmd/avmc`）
- **待实现内容**：
  1. `service/config`：CLI 参数与 `avmc.json` 发现、校验及按模块配置拆分。
  2. `service/reporter` 与 `service/presenter`：`Envelope` 到 `RunReport` 的稳定投影输出，以及基于 `TelemetryEvent` 的交互式实时进度渲染。
  3. `service/orchestrator` 与 `cmd/avmc`：串联全流程、并发池调度、`dry-run` 短路合拢、`SIGINT/SIGTERM` 优雅排空及端到端集成测试。

---

## 3. 下一步起点

从 **阶段 1（`internal/protocol`）** 开始，将 [PROTOCOL.md](./PROTOCOL.md) 中的单据与信封落地为带完整序列化测试的 Go 纯数据结构。
