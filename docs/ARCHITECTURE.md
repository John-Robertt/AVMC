# AVMC 架构设计（目标规范）

本文档说明 AVMC 的模块划分、协作机制与依赖边界。

---

## 1. 核心设计思想：用纯数据单据连接独立黑盒

AVMC 要完成的任务是一条清晰的单向转换：把目录里零散的视频文件，变成 `<path>/out/<CODE>/` 下配套齐全（`<CODE>.nfo`、`fanart.jpg`、`poster.jpg` + 视频文件）的归档目录。

为了把系统做成可自由拆装的积木——**任何一个模块从零重写，甚至换成另一门编程语言独立运行，其余模块都不受影响**——系统架构遵循四条基本做法：

1. **模块间只传纯数据，零行为回调**：所有跨模块数据都定义在 `internal/protocol` 包中，全部由可直接序列化为 JSON 的基础值结构体和带判别标签的结构体构成。像站点下载图片所需的 `Referer` 或 `Cookie` 请求头，直接作为字符串键值表放在元数据单据的资源字段里传递，下载端读到数据即可直接发请求。
2. **单据采用强结构化变体，配置按模块隔离**：每一种生产指令、资源角色和进度事件都定义明确的字段结构与判别标签，在编译期和序列化校验期直接保障字段拼写与类型准确；每个模块初始化时只接收属于自己职责范围的配置参数。
3. **控制消息传文件路径引用，重文件留在同分区磁盘**：跨模块消息保持在 KB 级的轻量文本数据；生成的 `.nfo` 和下载裁切好的图片统一写入同分区的暂存目录，模块之间只交接暂存文件的路径引用。
4. **业务单据流与实时进度流分离**：主线模块通过请求单据和 `Envelope` 结果信封完成业务交接，由调度器（`orchestrator`）统一向独立的单向遥测通道发射 `TelemetryEvent` 进度信号；终端进度 UI 只订阅遥测信号，主线业务代码保持对终端展示零感知。

---

## 2. 核心主线模块与服务模块划分

整个系统由 **1 条核心业务主线（6 个模块）**、**4 个系统级外围服务** 和 **3 个黑盒内技术底座** 组成。

```text
  [外围入口与调度服务]
  cmd/avmc + service/config (解析参数与配置) ──► service/orchestrator (单据路由 / 并发控制 / 信号排空)
                                                       │          │
       ┌───────────────────────────────────────────────┘          │ (单向发射 TelemetryEvent)
       ▼ (Envelope 信封流转)                                      ▼
  =========================================================   service/presenter (终端实时进度渲染)
  【核心业务主线 internal/pipeline/* ：彼此零横向导入】            service/reporter  (汇总输出 RunReport，写盘用 fsx)

   1. scanner ──► 2. resolver ──► 3. planner ──► 4. metadata ──► 5. materializer ──► 6. committer
   (发现视频)     (提编号归组)    (检视算指令)   (查缓存/抓站点)   (暂存区生产制品)    (原子落盘与移视频)
  =========================================================

  [黑盒内技术底座 internal/support/* 精准调用关系]
  - support/cachestore（快照读写，内部用 fsx）  ◄── 仅由 pipeline/metadata 调用
  - support/httpx（代理短连接/UA/有界重试）     ◄── 仅由 pipeline/metadata、pipeline/materializer 调用
  - support/fsx（原子写/不覆盖提交/同盘预检）   ◄── 由 planner、materializer、committer、cachestore、reporter 调用
```

### 2.1 六个核心主线模块（`internal/pipeline/*`）

这 6 个模块直接站在“散乱源文件 -> 标准归档目录”的必经路径上：

1. **`scanner`（媒体发现）**：输入目标根目录与排除目录列表（始终包含 `<path>/out` 与 `<path>/cache`），利用目录项类型快速筛选 `.mp4`、`.mkv`、`.avi` 视频文件，一次性算出每个文件的绝对路径与相对根目录路径（原始文件名通过 `FileAsset.Filename()` 方法读取），按相对路径排序后交付 `[]FileAsset`。
2. **`resolver`（标识解析与归组）**：纯内存计算模块。从每个 `FileAsset` 的文件名与直接父目录名中识别唯一规范化作品编号 `CODE`，把同编号的文件归并为一个 `WorkUnit`（按编号和文件相对路径双重字典序排列）；将无法提取编号或同时命中多个不同编号的文件归入 `[]UnresolvedAsset`（附带原因与候选列表）。
3. **`planner`（目标检视与变更规划）**：集中承载“一个完整归档作品目录需要哪些文件、谁由谁派生”的全部布局规则。它只读检查 `<path>/out/<CODE>/` 现有目录项并借助 `support/fsx` 校验源与目标挂载点设备：
   - 若发现 `<path>/out`、`out/<CODE>` 或配套文件路径存在类型冲突（例如期望普通文件但实际是子目录或软链接），或源视频与目标目录跨文件系统分区（`EXDEV`），直接在规划结果中返回冲突或跨盘诊断，省去后续无效网络请求；
   - 若三个配套文件均已是普通文件且本次无新视频需要移入，输出的 `UnitChangePlan` 中 `ops` 与 `moves` 均为空（由 `IsNoOp()` 派生判定直接跳过）；
   - 若存在缺失项或待归档视频，生成明确的制品生产算子序列（例如：缺少 `poster.jpg` 但本地已有 `fanart.jpg` 时，直接生成“读取本地 `fanart.jpg` 裁切右半边”指令，此时 `RequiresMetadata()` 派生为 `false`，免去联网抓取）与去重后的视频目标路径（重名时自动在扩展名前追加 `__2`、`__3`）。
4. **`metadata`（元数据供给）**：接收作品编号、首选站点链与缓存读写权限（`read_only` / `read_write`）。在黑盒内部优先按站点链查找有效本地缓存（含从本地 `.html` 快照离线解析）；未命中时通过 `support/httpx` 按降级顺序请求站点页面并解析出 `WorkMetadata`，在 `read_write` 权限下将原始 HTML 与解析 JSON 写回 `support/cachestore`，最终连同完整站点尝试链路（`[]ProviderAttempt`）装入 `Envelope[MetadataResult]` 返回（即使全站点失败也通过 `FailWithPayload` 保留已尝试记录）。
5. **`materializer`（衍生制品物化）**：无状态的制品算子执行器。它严格按照 `planner` 给出的算子指令与 `metadata` 给出的作品信息，在暂存目录 `<path>/cache/.staging/<run_id>/<CODE>/` 中渲染 `<CODE>.nfo`、带站点请求头下载 `fanart.jpg`、对解码图像取右半边视图编码 `poster.jpg`，返回暂存文件引用列表 `[]StagedArtifact`。
6. **`committer`（存储事务提交）**：纯粹的本地文件系统事务机。接收暂存制品引用与视频移动列表后，在提交时刻创建 `<path>/out/<CODE>/`，先将本次待提交的所有暂存制品以“无竞态原子且保留已有文件”的方式落盘；确认本次待提交的配套制品全部落盘就绪后，最后按序重命名移入源视频。若多视频移动中途某一步失败，立即按倒序将本次已移动的视频重命名回原路径，如实记录每个文件的最终状态（`moved` / `rolled_back` / `failed` / `planned`）并通过 `FailWithPayload` 返回 `CommitReceipt`。

### 2.2 四个系统级外围服务（`internal/service/*`）

1. **`config`**：解析 CLI 参数（`path`、`--provider`、`--apply`），发现并校验 `avmc.json`，按覆盖优先级合并输出无冗余生效配置集合，交由调度层按模块边界分发。
2. **`orchestrator`**：串联 6 个主线模块并管理按作品编号隔离的并发工作池，同时负责管理 `<path>/cache/.staging/<run_id>/` 暂存目录的生命周期清理（单个作品结束立即删除其作品暂存子目录、单次运行退出时通过 `defer` 清理 `<run_id>` 目录，并在 `.staging` 为空时顺手移除）。响应命令行层由 `SIGINT` / `SIGTERM` 转化的上下文取消信号实现优雅退出：收到取消信号后停止启动新作品的网络抓取，等待已进入磁盘提交临界区的任务完成提交或回滚，再交由 `reporter` 输出真实运行报告。
3. **`presenter`**：只读订阅遥测事件流，在交互式终端输出生效配置、阶段耗时、实时活跃作品编号与所处子阶段、长时间等待时的进度心跳及产物路径提示。
4. **`reporter`**：接收调度器解包后的协议记录，统一投影并按 `code` 字典序稳定排列为 `RunReport`，根据终端 TTY 状态输出人类摘要或纯净 `stdout` JSON，并在 `apply` 模式下原子写入 `<path>/cache/report.json`。

### 2.3 三个黑盒内技术底座（`internal/support/*`）

- **`cachestore`**：封闭在 `pipeline/metadata` 内部使用，负责 `<path>/cache/providers/<provider>/<CODE>.{html,json}` 路径计算与原子落盘。
- **`httpx`**：供 `metadata` 与 `materializer` 使用，提供代理模式下禁用 `keep-alive`（每请求新建连接触发代理池换 IP）、无锁随机 User-Agent 选取、有界 `io.LimitReader` 读取保护以及带随机抖动的指数退避重试。
- **`fsx`**：供 `planner`、`materializer`、`committer`、`cachestore` 与 `reporter` 使用，提供同目录临时文件、`fsync`、基于硬链接/系统原语的无竞态不覆盖原子提交（含暂存制品提交与源视频不覆盖移动）、原子覆盖替换、同文件系统挂载点预检以及跨分区 `EXDEV` 错误识别。

---

## 3. 关键运行机制与工程不变量

### 3.1 为什么暂存区固定在 `<path>/cache/.staging/<run_id>/<CODE>/`

- **保持 `out/` 纯净零残留**：如果先创建 `out/<CODE>/` 再下载图片，一旦网络中断就会在媒体库输出目录留下空文件夹；放在 `cache/.staging/` 下时，任何抓取或图片处理失败都发生在已被扫描永久排除的 `cache/` 区内，`out/` 保持零触碰。
- **同分区零字节拷贝提交**：操作系统的 `/tmp` 往往挂载在独立分区上，从 `/tmp` 向 `<path>/out/` 提交大图片会触发跨盘全量字节复制；而 `<path>/cache/.staging/` 与 `<path>/out/` 位于同一个 `<path>` 根目录下，共享同一块文件系统分区，`committer` 用硬链接或重命名即可瞬间完成原子提交。
- **生命周期归口 `orchestrator` 安全回收**：仅当本次存在待生成算子且 `.staging` 不存在或确为真实目录（`os.Lstat` 不跟随软链接）时才提前占位 `<run_id>` 目录，避免多进程并行 `apply` 退出时误删共享父目录，也绝不删除或穿透用户同名普通文件/软链接；单作品结束立即删除 `<CODE>/`，整次运行退出时由 `defer` 回收 `<run_id>` 并在 `.staging` 仍为真实空目录时一并移除。

### 3.2 为什么 `dry-run` 通过“只读缓存权限 + 元数据校验后合拢”实现

`dry-run` 的目标是验证编号提取、目录规划与站点抓取解析是否畅通，同时保持磁盘零改动、免去大图流量消耗。

在 `dry-run` 下：
1. `orchestrator` 向 `metadata` 传入 `cache_policy: "read_only"`，`metadata` 可读取已有缓存或发起真实页面抓取与 HTML 解析验证，跳过缓存写盘步骤；
2. 元数据验证返回后，`orchestrator` 直接将 `planner` 算好的目标路径投影为 `planned` 结果交给 `reporter` 汇总，无需进入 `materializer` 下载大图或进入 `committer` 操作目录。

### 3.3 代理短连接、ALPN 锁定与有界重试（`support/httpx`）

- **直连与代理策略分离**：无代理时显式置 `Proxy: nil`（不读系统环境变量代理），保持长连接与 HTTP/2 复用；配置 `proxy.url` 后强制关闭 `keep-alive`（`DisableKeepAlives: true` + 每请求 `req.Close = true`）并禁用 HTTP/2 多路复用，确保每次请求新建独立代理隧道以配合代理池轮换出口 IP。
- **显式构造 `http.Transport` 并锁定 ALPN `http/1.1`**：在 Go 标准库中，`http.DefaultTransport.Clone()` 会先触发 `onceSetNextProtoDefaults()` 将 `"h2"` 写入 `TLSClientConfig.NextProtos`；若仅清空 `TLSNextProto` 而不显式锁定 `TLSClientConfig: &tls.Config{NextProtos: []string{"http/1.1"}}`，TLS 握手仍会与站点协商出 HTTP/2，导致 HTTP/1.x 传输层收到二进制 `SETTINGS` 帧而报错。`httpx.NewClient` 因此显式构造全新 `*http.Transport` 并在代理模式锁定 ALPN 为 `["http/1.1"]`。
- **幂等有界重试与脱敏**：仅对无请求体的 `GET`/`HEAD` 在传输错误或 `429`/`502`/`503`/`504` 时执行最多 2 次带 `[50%, 100%]` 抖动的指数退避重试，遇到 `403`/`404` 立即返回；网页与图片分别受 `4 MiB` / `32 MiB` 有界读取保护；非法代理地址（含密码中出现 `@`/`/`/`?`/`#` 或缺少协议）在报错与遥测输出前统一脱敏。

### 3.4 站点适配、对称缓存与图片安全边界

- **编号识别边界（`resolver`）**：采用正则 `(?i)([a-z]{2,6})[\s._-]+([0-9]{2,5})`（强制要求分隔符以防误匹配普通英文数字串），仅从文件名（去扩展名）与 `rel_path` 的直接父目录名中提取，绝不读取扫描根目录自身名称；同一文件仅命中唯一编号才归入 `WorkUnit`，无命中或命中多个不同编号均分流为 `UnresolvedAsset`。
- **对称缓存与 best-effort 语义（`metadata` + `cachestore`）**：缓存路径固定为 `<path>/cache/providers/<provider>/<CODE>.{html,json}`，按 `provider_chain` 顺序对称检索（优先校验 `Code` 匹配且 `Title` 非空的 `.json`，缺失或残缺时使用本地 `.html` 单次构建 DOM 离线重建，并在 `read_write` 模式下自动修复写回 `.json`）。缓存读写采用 best-effort，缓存目录异常不阻断主流程归档。
- **双站点解析特例与凭据剥离（`metadata`）**：`javbus` 仅对指向 `/doc/driver-verify` 的 3xx 重定向拦截并检查内联详情正文（其余 3xx 正常跟随），并向 `Fanart.Headers` 注入 `Referer` 与 `Cookie: age=verified`；`javdb` 先查 `/search?q=<CODE>&f=all` 精确匹配编号再抓取详情页，标题优先取隐藏的 `span.origin-title`（缺失回退 `strong.current-title`），自动过滤带男优标记（`male` class / `♂`）的演员并解析 5 分制评分。写入 `WorkMetadata` 的所有 URL 在出口统一剥离 `userinfo`，确保缓存、NFO 与报告永不落盘凭据。
- **图片防伪与裁切规格（`materializer`）**：下载或读取本地 `fanart.jpg` 后先用 `image.DecodeConfig` 校验为有效 JPEG/PNG，拦截空体、HTML 防盗链伪 200 及超过 `16384px` 单边或 `100,000,000` 像素的解压炸弹；`poster.jpg` 固定截取 `fanart.jpg` 右半边 `[width/2, width)`（优先通过 `SubImage` 零像素拷贝视图编码），输出 Quality 95 JPEG。

### 3.5 文件系统原子事务与跨平台大小写适配

- **同分区不覆盖与严禁隐式跨盘拷贝**：配套制品通过硬链接 `os.Link`（在不支持硬链接的文件系统回退至先校验再 `rename`）实现无竞态不覆盖提交；源视频仅使用同分区不覆盖移动（绝不做隐式跨盘拷贝后删源），且在 `planner` 阶段即通过设备号/卷预检提前拦截 `EXDEV`。
- **大小写不敏感分区适配（macOS APFS / Windows NTFS）**：`scanner` 对存在的排除目录补充 `os.SameFile` 物理节点比对，确保 `<path>/OUT/`、`<path>/Cache/` 等大小写异体同样被剪枝；`planner` 在 `ReadDir` 之外对标准配套文件名补充 `os.Lstat` 探测，提前识别 `FANART.JPG` 等大小写异体已有文件或类型冲突。

---

## 4. 自动化依赖边界门禁

根目录的 `arch_test.go`（`TestModuleBoundaries`）在每次执行 `go test ./...` 时通过 `go list` 同时校验生产代码与测试代码的 6 条边界规则：

1. `internal/protocol`、`internal/support/fsx`、`internal/support/httpx` 仅使用 Go 标准库，保持零内部包与零第三方依赖；
2. `internal/pipeline/*` 六个主线模块彼此零横向导入，仅允许导入 `internal/protocol`、允许的 `internal/support/*` 底座或自身子包；
3. 技术底座按白名单收敛：`cachestore` 仅供 `pipeline/metadata` 导入，`httpx` 仅供 `metadata` 与 `materializer` 导入，`fsx` 仅供 `planner`、`materializer`、`committer`、`cachestore` 与 `reporter` 导入；
4. `internal/support/cachestore` 仅导入 `protocol` 与 `fsx`；
5. `internal/service/*` 按白名单隔离：`config` 与 `presenter` 仅导入 `protocol`，`reporter` 仅导入 `protocol` 与 `fsx`，`orchestrator` 仅导入 `protocol`、`pipeline/*` 与 `service/reporter`；
6. `cmd/avmc` 仅允许导入 `internal/protocol` 与 `internal/service/*`，避免绕过调度层直连主线模块或技术底座。

单二进制形态下各模块通过 Go 函数调用直接交换 `protocol` 单据；未来若用其他语言重写某个主线模块，只需在 `orchestrator` 中为该槽位接入一层收发 `stdin/stdout` JSON 单据的子进程适配器即可直接替换。
