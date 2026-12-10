# AVMC 数据协议与外部契约（目标规范）

本文档定义跨模块传递的纯数据单据、统一结果信封、遥测事件，以及对外的命令行、配置文件与运行报告格式。

所有跨模块数据结构均承载于 `internal/protocol` 包中，仅使用基础标量、结构体、切片和字符串键值表，可直接与 JSON 双向无损转换。

---

## 1. 跨模块统一结果信封（`Envelope`）

主线模块的每一次调用返回统一的 `Envelope<T>` 结构，将业务载荷、结构化错误诊断与黑盒内部尝试轨迹放在同一张标准外壳上传递：

```json
{
  "correlation_id": "run-20261211-CAWD-895",
  "status": "ok",
  "payload": {},
  "diagnostic": null,
  "trace": [
    {
      "actor": "javbus",
      "stage": "fetch",
      "outcome": "failed",
      "error_code": "fetch_failed",
      "message": "返回 HTTP 403（可能触发反爬/限流）。建议降低并发或配置 proxy.url。",
      "duration_ms": 412
    },
    {
      "actor": "javdb",
      "stage": "ok",
      "outcome": "ok",
      "error_code": "",
      "message": "",
      "duration_ms": 835
    }
  ]
}
```

- `status`：取值为 `"ok"`、`"skipped"`、`"rejected"` 或 `"failed"`。
- `diagnostic`：当 `status` 非 `"ok"` 且非 `"skipped"` 时填写，包含标准 `code`（对应第 4.3 节的 9 个固定错误码）、布尔值 `retryable` 与面向用户的可执行说明 `message`。
- `trace`：记录模块内部经历的子步骤（如缓存命中或各站点 `fetch` / `parse` / `ok` 结果），直接供 `reporter` 投影为最终报告的 `attempts` 列表。

---

## 2. 主线四张核心交接单据

### 2.1 单据一：文件资产与作品单元（`scanner` -> `resolver` -> `planner`）

- **`FileAsset`**（`scanner` 产出）：
  - `abs_path`（`string`）：clean 后的物理绝对路径，供文件读取与重命名使用。
  - `rel_path`（`string`）：相对扫描根目录 `<path>` 的路径，扫描期一次算好并全程透传至最终报告。
  - `filename`（`string`）：保留原始扩展名大小写的文件名（如 `CAWD-895.MP4`），供目标文件名去重分配使用。
- **`WorkUnit`**（`resolver` 产出）：
  - `code`（`string`）：规范化后的唯一作品编号（匹配 `^[A-Z]{2,6}-[0-9]{2,5}$`，如 `CAWD-895`）。
  - `sources`（`[]FileAsset`）：归属该编号的全部源视频文件（按 `rel_path` 字典序排列）。
- **`UnresolvedAsset`**（`resolver` 分流产出）：
  - `source`（`FileAsset`）：未能唯一识别的源视频文件。
  - `reason`（`"no_match" | "ambiguous"`）：未命中任何编号，或同时命中多个不同编号。
  - `candidates`（`[]string`）：`ambiguous` 时按字典序排列的候选编号列表。

### 2.2 单据二：变更计划与显式算子指令（`planner` -> `orchestrator` / `materializer`）

`planner` 检视 `<path>/out/<CODE>/` 后产出 `UnitChangePlan`，用带明确 `op` 判别标签的算子结构表达制品生产步骤：

- **`UnitChangePlan`**：
  - `code`（`string`）：作品编号。
  - `target_dir`（`string`）：`<path>/out/<CODE>` 绝对路径。
  - `noop`（`boolean`）：三个配套文件均已是普通文件且 `moves` 为空时为 `true`。
  - `requires_metadata`（`boolean`）：当存在需要从作品元数据渲染或下载的算子时为 `true`。
  - `ops`（`[]ArtifactOp`）：按依赖顺序排列的制品生产指令变体：
    1. `op = "render_nfo"`：目标路径 `<CODE>.nfo`，输入来自 `WorkMetadata`。
    2. `op = "download_fanart"`：目标路径 `fanart.jpg`，输入来自 `WorkMetadata.resources["fanart"]`。
    3. `op = "crop_poster_from_staged_fanart"`：目标路径 `poster.jpg`，输入来自本次暂存区刚下载的 `fanart.jpg` 右半边。
    4. `op = "crop_poster_from_local_fanart"`：目标路径 `poster.jpg`，输入来自 `existing_fanart_abs` 指定的本地已有 `fanart.jpg` 右半边（此时若无其他缺失项，`requires_metadata` 为 `false`）。
  - `moves`（`[]FileMove`）：每项包含 `{ src: FileAsset, dst_abs: string, dst_rel: string }`。

### 2.3 单据三：作品元数据与远程资源（`metadata` -> `materializer`）

- **`MetadataRequest`**：
  - `code`（`string`）：作品编号。
  - `provider_chain`（`[]string`）：按优先级排列的站点序列（如 `["javbus", "javdb"]` 或 `["javdb", "javbus"]`）。
  - `cache_policy`（`"read_only" | "read_write"`）：`dry-run` 传 `"read_only"`，`apply` 传 `"read_write"`。
- **`WorkMetadata`**：
  - 基础属性：`code`、`provider_used`、`website`（最终详情页 URL）、`title`、`director`、`studio`（制作商）、`label`（发行商）、`series`、`release_date`（`YYYY-MM-DD`）、`year`、`runtime_minutes`、`rating`（分值与评价人数）、`actors`、`genres`、`tags`。
  - 远程资源表 `resources`：包含键 `"cover"` 与 `"fanart"` 对应的 `RemoteResource`：
    ```json
    {
      "url": "https://www.javbus.com/pics/cover/xxxx_b.jpg",
      "headers": {
        "Referer": "https://www.javbus.com/CAWD-895",
        "Cookie": "age=verified"
      }
    }
    ```

### 2.4 单据四：暂存制品单与存储提交回执（`materializer` -> `committer` -> `reporter`）

- **`StagedArtifact`**（`materializer` 产出）：
  - `kind`（`"nfo" | "fanart" | "poster"`）
  - `staged_abs`（`string`）：位于 `<path>/cache/.staging/<run_id>/<code/>` 下的已生成物理文件路径。
  - `target_abs` / `target_rel`（`string`）：最终归档目标路径。
  - `write_policy`（`"no_overwrite"`）：配套文件统一采用保留已有文件的不覆盖提交策略。
- **`CommitRequest`**（`committer` 输入）：`{ code, target_dir, artifacts: []StagedArtifact, moves: []FileMove }`。
- **`CommitReceipt`**（`committer` 输出）：
  - `committed_artifacts`（`[]string`）：本次实际落盘或确认已存在的配套文件相对路径。
  - `files`（`[]FileOutcome`）：每项 `{ src_rel, dst_rel, status: "moved" | "rolled_back" | "failed" | "planned" }`。

---

## 3. 强类型遥测事件协议（各模块 -> `presenter`）

运行期发出的 `TelemetryEvent` 按 `type` 判别标签分为 5 种强结构化负载：

1. `run_started`：生效运行根目录、模式、站点降级链、并发数、脱敏代理信息与排除目录列表。
2. `catalog_built`：扫描发现的总视频文件数、成功归组的作品编号数、未识别文件数与阶段耗时。
3. `plans_compiled`：规划作品总数、需获取元数据数、各项制品待补齐数、待移动文件总数与阶段耗时。
4. `unit_stage_changed`：作品 `code`、当前进入的子阶段（`metadata_fetch` / `materialize` / `commit`）与当前请求的站点名（供进度 UI 准确展示活跃任务卡点）。
5. `unit_finished`：完成序号、总任务数、作品 `code`、最终状态摘要与单条耗时。

---

## 4. 对外用户接口与报告契约

AVMC 对外提供稳定的命令行用法、配置文件规则与 `RunReport` JSON 结构，供用户终端、自动化脚本、Docker 容器与媒体库消费。

### 4.1 命令行与退出码

```text
avmc run [path] [--provider javbus|javdb] [--apply[=true|false]]
```

- **输出通道分工**：
  - 当 `stdout` 是交互终端（TTY）时：`stdout` 输出一行人类可读汇总摘要，错误明细与实时进度输出到 `stderr`。
  - 当 `stdout` 非 TTY（如管道或文件重定向）时：`stdout` 严格输出单个 `RunReport` JSON 对象，人类摘要与诊断输出到 `stderr`。
- **退出码**：
  - `0`：帮助信息展示完成，或运行结束且 `failed == 0 && unmatched == 0`。
  - `1`：配置错误、运行中存在 `failed` 或 `unmatched` 条目，或 `apply` 模式下写出 `report.json` 失败。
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
- 文件状态 `files[].status`：`"planned"` | `"moved"` | `"rolled_back"` | `"failed"`。
- 错误码 `error_code`（固定 9 项）：
  - `unmatched_code`、`fetch_failed`、`parse_failed`、`target_conflict`、`io_failed`、`move_failed`、`config_not_found`、`config_invalid`、`config_missing_path`。
