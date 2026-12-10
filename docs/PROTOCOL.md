# AVMC 数据协议与外部契约（目标规范）

本文档定义跨模块传递的纯数据单据、统一结果信封、遥测事件，以及对外的命令行、配置文件与运行报告格式。

所有跨模块数据结构均承载于 `internal/protocol` 包中，仅使用基础标量、结构体、切片和字符串键值表，可直接与 JSON 双向无损转换。

---

## 1. 跨模块统一结果信封（`Envelope`）

主线模块的每一次调用返回统一的 `Envelope[T]` 结构，以二态结果（`ok` / `failed`）承载载荷与结构化错误诊断：

```json
{
  "status": "failed",
  "payload": {
    "attempts": [
      {
        "provider": "javbus",
        "stage": "fetch",
        "error_code": "fetch_failed",
        "error_msg": "返回 HTTP 403（可能触发反爬/限流）。建议降低并发或配置 proxy.url。"
      }
    ]
  },
  "diagnostic": {
    "code": "fetch_failed",
    "message": "javbus 返回 HTTP 403（可能触发反爬/限流）。建议降低并发或配置 proxy.url。"
  }
}
```

- `status`：取值为 `"ok"` 或 `"failed"`。
- `payload`：成功时携带模块完整输出载荷；失败时允许通过 `FailWithPayload` 附带已发生的部分执行结果（例如 `metadata` 全站点失败时的 `attempts` 尝试链路，或 `committer` 多文件移动中途回滚后的 `CommitReceipt`）。
- `diagnostic`：当 `status == "failed"` 时填写，包含标准错误码 `code`（对应第 4.3 节 9 个固定错误码）、面向用户的可执行排查提示 `message` 以及跨模块内部可选取消标记 `canceled`（不进入对外 `RunReport` 固定契约，供调度器精准区分上下文取消与确定性业务失败）。

---

## 2. 主线四张核心交接单据

### 2.1 单据一：文件资产与作品单元（`scanner` -> `resolver` -> `planner`）

- **`FileAsset`**（`scanner` 产出）：
  - `abs_path`（`string`）：clean 后的物理绝对路径，供文件读取与重命名使用。
  - `rel_path`（`string`）：相对扫描根目录 `<path>` 的路径，扫描期一次算好并全程透传至最终报告；通过 `Filename()` 方法直接提取保留原始大小写的文件名（兼容 `/` 与 `\` 分隔符，`rel_path` 为空时回退 `abs_path`，非法或目录形态返回空串）。
- **`WorkUnit`**（`resolver` 产出）：
  - `code`（`string`）：规范化后的唯一作品编号（由 `ParseCode` 校验，输入须为大写 `^[A-Z]{2,6}-[0-9]{2,5}$` 形态，如 `CAWD-895`）。
  - `sources`（`[]FileAsset`）：归属该编号的全部源视频文件（按 `rel_path` 字典序排列）。
- **`UnresolvedAsset`**（`resolver` 分流产出）：
  - `source`（`FileAsset`）：未能唯一识别的源视频文件。
  - `reason`（`"no_match" | "ambiguous"`）：未命中任何编号，或同时命中多个不同编号。
  - `candidates`（`[]string`）：`ambiguous` 时按字典序排列的候选编号列表。

### 2.2 单据二：变更计划与显式算子指令（`planner` -> `orchestrator` / `materializer`）

`planner` 检视 `<path>/out/<CODE>/` 后产出 `UnitChangePlan`，用带明确 `op` 判别标签的算子表达制品生产步骤：

- **`UnitChangePlan`**：
  - `code`（`string`）：作品编号。
  - `target_dir`（`string`）：`<path>/out/<CODE>` 绝对路径。
  - `ops`（`[]ArtifactOp`）：按依赖顺序排列的制品生产指令变体，每项包含 `op`、`target_abs` 与可选的 `existing_fanart_abs`：
    1. `op = "render_nfo"`：目标路径 `<CODE>.nfo`，输入来自 `WorkMetadata`。
    2. `op = "download_fanart"`：目标路径 `fanart.jpg`，输入来自 `WorkMetadata.Fanart`。
    3. `op = "crop_poster_from_staged_fanart"`：目标路径 `poster.jpg`，输入来自本次暂存区刚下载的 `fanart.jpg` 右半边。
    4. `op = "crop_poster_from_local_fanart"`：目标路径 `poster.jpg`，输入来自 `existing_fanart_abs` 指定的本地已有 `fanart.jpg` 右半边。
  - `moves`（`[]FileMove`）：每项包含 `{ src: FileAsset, dst_abs: string, dst_rel: string }`。
  - 派生状态判定：`IsNoOp()` 在 `ops` 与 `moves` 均为空时返回 `true`；`RequiresMetadata()` 在 `ops` 包含 `render_nfo` 或 `download_fanart` 时返回 `true`。
  - 规划期失败契约：若检视发现目标路径类型冲突（`target_conflict`）、目录读取失败（`io_failed`）或源视频与目标目录跨文件系统分区（`move_failed`），`planner` 在 `dry-run` 与 `apply` 模式下均直接返回 `Fail[UnitChangePlan]`，由 `reporter` 将对应 `WorkUnit.Sources` 投影为 `{ src, dst: "", status: "failed" }`。

### 2.3 单据三：作品元数据与远程资源（`metadata` -> `materializer`）

- **`MetadataRequest`**：
  - `code`（`string`）：作品编号。
  - `provider_chain`（`[]string`）：按优先级排列的站点序列（如 `["javbus", "javdb"]` 或 `["javdb", "javbus"]`）。
  - `cache_policy`（`"read_only" | "read_write"`）：`dry-run` 传 `"read_only"`，`apply` 传 `"read_write"`。
- **`WorkMetadata`**：
  - 基础属性：`code`、`provider_used`、`website`（最终详情页 URL）、`title`、`director`、`studio`（制作商）、`label`（发行商）、`series`、`release_date`（`YYYY-MM-DD`）、`year`、`runtime_minutes`、`rating`（`{ value, votes }`，固定 5 分制；无评分时为 `nil`，NFO 编码时仅在 `value > 0 || votes > 0` 时输出）、`actors`、`genres`、`tags`。
  - 图片描述：`cover_url`（仅写入 NFO `<thumb aspect="poster">`）与 `fanart`（`*RemoteResource`，URL 同时用于下载 `fanart.jpg` 与写入 NFO `<fanart><thumb>`，并附带站点要求的 `headers` 键值表，如 `Referer` / `Cookie`）。
- **`MetadataResult`**：`{ metadata: *WorkMetadata, attempts: []ProviderAttempt }`。

### 2.4 单据四：暂存制品单与存储提交回执（`materializer` -> `committer` -> `reporter`）

- **`StagedArtifact`**（`materializer` 产出）：`{ staged_abs, target_abs }`，指向 `<path>/cache/.staging/<run_id>/<CODE>/` 下的已生成物理文件与最终目标路径。`committer` 对所有暂存制品统一采用保留已有文件的不覆盖原子提交策略。
- **`CommitRequest`**（`committer` 输入）：`{ target_dir, artifacts: []StagedArtifact, moves: []FileMove }`。
- **`CommitReceipt`**（`committer` 输出）：`{ files: []FileResult }`，直接复用对外报告的 `FileResult`（`{ src, dst, status: "planned" | "moved" | "rolled_back" | "failed" }`）。

---

## 3. 强类型遥测事件协议（调度器 -> `presenter`）

运行期发出的 `TelemetryEvent` 在序列化期强制将 `timestamp_utc` 规范化为 UTC（后缀 `Z`），按 `type` 判别标签分为 6 种强结构化负载（`type` 值与 JSON 载荷键名一一对应）：

1. `run_started`：生效运行根目录、模式、站点降级链、并发数、脱敏代理摘要（`ProxySummary{ scheme, host, has_auth }`，隔离明文凭据）、图片代理开关（`image_proxy`）、自定义 JavDB 入口（`javdb_base_url`）与排除目录列表。
2. `catalog_built`：扫描发现的总视频文件数、成功归组的作品编号数、未识别文件数与扫描/归组耗时。
3. `plans_compiled`：可进入执行池的作品数（`total_units`）、规划期拦截失败数（`failed_units`，满足 `matched_units == total_units + failed_units`）、需获取元数据数、各项制品待补齐数、待移动文件总数、并发 worker 数与阶段耗时。
4. `unit_stage_changed`：作品 `code`、当前进入的子阶段（`metadata_fetch` / `materialize` / `commit` / `cancelled`）与进入 `metadata_fetch` 时由调度器填入的首选目标站点名（保持 `metadata` 黑盒无遥测回调）；因信号中断退出且不再产生 `unit_finished` 的作品通过 `cancelled` 立即移出活跃任务表。
5. `unit_finished`：完成序号、总任务数、直接复用的 `ReportItem` 与单条耗时。
6. `run_finished`：最终 `summary`、`interrupted` 标记、前置致命错误 `diagnostic` 与总耗时，供 `presenter` 在正常完成、信号中断或前置失败时收口停表。

---

## 4. 对外用户接口与报告契约

AVMC 对外提供稳定的命令行用法、配置文件规则与 `RunReport` JSON 结构，供用户终端、自动化脚本、Docker 容器与媒体库消费。

### 4.1 命令行与退出码

```text
avmc run [path] [--provider javbus|javdb] [--apply[=true|false]]
```

- **输出通道分工**：
  - 当 `stdout` 是交互终端（TTY）时：`stdout` 输出一行人类可读汇总摘要，错误明细与实时进度优先输出到 `stderr`（仅 `stderr` 重定向且 `stdout` 仍为 TTY 时，实时进度退化至 `stdout`）。
  - 当 `stdout` 非 TTY（如管道或文件重定向）时：`stdout` 严格输出单个 `RunReport` JSON 对象，人类摘要与诊断输出到 `stderr`。
- **退出码**：
  - `0`：帮助信息展示完成，或正常运行结束且 `failed == 0 && unmatched == 0`。
  - `1`：配置错误、运行被信号中断（`SIGINT`/`SIGTERM`）、运行中存在 `failed` 或 `unmatched` 条目，或 `apply` 模式下写出 `report.json` 失败。
  - `2`：未知子命令或非法命令行参数。

### 4.2 `avmc.json` 发现规则与覆盖优先级

- **发现规则**：命令行提供了 `path` 时，可选读取 `<path>/avmc.json`；命令行省略 `path` 时，读取当前工作目录下的 `./avmc.json`（其中需包含非空 `path` 字段）。
- **覆盖优先级**：
  - `path`：CLI `path` > `avmc.json` 中的 `path`
  - `provider`：CLI `--provider` > `avmc.json` 中的 `provider` > 默认 `"javbus"`
  - `apply`：CLI `--apply` / `--apply=false` > `avmc.json` 中的 `apply` > 默认 `false`
  - 高级字段（仅由 `avmc.json` 控制）：`concurrency`（默认 `4`，截断范围 `[1, 32]`）、`proxy.url`、`image_proxy`（默认 `false`）、`exclude_dirs`、`javdb_base_url`。

### 4.3 `RunReport` JSON 结构与固定枚举

`apply` 模式落盘至 `<path>/cache/report.json`（以及非 TTY 模式输出至 `stdout`）的 JSON 结构保持如下字段与不变量：

- 顶层字段：`path`（绝对路径）、`dry_run`（布尔值）、`started_at` / `finished_at`（UTC RFC3339，后缀 `Z`）、`summary`（`processed` / `skipped` / `failed` / `unmatched` 四项之和等于 `len(items)`）、`items`（按 `code` 字典序稳定排列，`code == ""` 的未匹配或全局错误条目排在末尾；所有数组字段为空时序列化为 `[]`）。
- 条目状态 `status`：`"processed"` | `"skipped"` | `"failed"` | `"unmatched"`。
- 站点尝试阶段 `attempts[].stage`：`"fetch"` | `"parse"` | `"ok"`。
- 文件状态 `files[].status`：`"planned"` | `"moved"` | `"rolled_back"` | `"failed"`。
- 错误码 `error_code`（固定 9 项）：
  - `unmatched_code`、`fetch_failed`、`parse_failed`、`target_conflict`、`io_failed`、`move_failed`、`config_not_found`、`config_invalid`、`config_missing_path`。

### 4.4 `<CODE>.nfo` XML 输出契约（媒体服务器消费格式）

`materializer` 渲染并落盘至 `<path>/out/<CODE>/<CODE>.nfo` 的 XML 文档面向 Kodi、Jellyfin、Emby 与 Plex 刮削器，采用固定编码声明 `<?xml version="1.0" encoding="UTF-8" standalone="yes" ?>` 与根元素 `<movie>`，各子元素与 `WorkMetadata` 的映射规则如下：

| XML 元素 | 数据来源与格式规则 | 空值处理 |
| --- | --- | --- |
| `<title>` | 若 `title` 为空则回退 `code`；若非空且不以 `code` 开头则拼接为 `<code> <title>` | 必填 |
| `<sorttitle>` | 固定填写规范化 `code`（如 `CAWD-895`） | 必填 |
| `<studio>` | 按序合并 `studio`（制作商）与 `label`（发行商）并去重，可输出多个 `<studio>` | 均为空时省略 |
| `<director>` | `director` 去首尾空白 | 为空省略 |
| `<set><name>` | `series`（系列名） | 为空省略 |
| `<premiered>` / `<year>` / `<runtime>` | 发行日期（`YYYY-MM-DD`）、发行年份、时长（分钟） | 空串或 `0` 时省略 |
| `<mpaa>` / `<country>` | 固定输出 `R18+` 与 `JP` | 恒输出 |
| `<thumb aspect="poster">` | `cover_url`（已剥离认证凭据） | 为空省略 |
| `<fanart><thumb>` | `fanart.url`（已剥离认证凭据） | `fanart` 或 URL 为空省略 |
| `<ratings><rating name="javdb" max="5" default="true">` | 子元素 `<value>` 与 `<votes>`；评分源名固定 `"javdb"`、满分 `5` | `rating == nil` 或 `value <= 0 && votes <= 0` 时省略 |
| `<actor>` | 按去重后的 `actors` 顺序生成，含 `<name>`、`<role>`（同 `<name>`）与从 `0` 递增的 `<order>` | 无演员时省略 |
| `<tag>` | 合并 `tags` 与 `actors` 并去重（便于媒体库按标签与演员交叉检索） | 为空省略 |
| `<genre>` | 去重后的 `genres`（不包含演员名） | 为空省略 |
| `<uniqueid type="url">` | 最终详情页 `website`（已剥离认证凭据） | 为空省略 |
