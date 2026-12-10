# AVMC

AVMC 是一个单二进制 Go 命令行工具，用来把存放零散视频文件的本地目录整理成媒体服务器（Plex、Jellyfin、Emby、Kodi）可直接扫描的标准目录结构，并自动补齐配套元数据文件。

---

## 快速开始

### 1. 构建二进制

在项目根目录执行：

```bash
go build -o ./bin/avmc ./cmd/avmc
```

### 2. 预演模式（默认 `dry-run`）

先在不改动磁盘文件的前提下，验证视频编号识别、目标目录规划与元数据抓取是否畅通：

```bash
./bin/avmc run /data/videos
```

- 只读扫描目标目录、提取作品编号并检查 `<path>/out/<CODE>/` 现状；
- 仅在需要补齐文本信息或背景图时以只读缓存方式校验站点抓取与解析；
- 保持 `<path>/out/`、`<path>/cache/` 与源视频文件原状。

### 3. 落盘归档模式（`--apply`）

确认预演结果无误后，传入 `--apply` 执行实际写入与归档：

```bash
./bin/avmc run /data/videos --apply
```

指定首选元数据站点（失败时自动按序降级到另一站点）：

```bash
./bin/avmc run /data/videos --provider javdb --apply
```

若 `avmc.json` 中启用了 `"apply": true`，可通过 `--apply=false` 临时切回预演模式：

```bash
./bin/avmc run /data/videos --apply=false
```

### 4. 命令行用法与退出码

```text
avmc run [path] [--provider javbus|javdb] [--apply[=true|false]]
```

- **交互终端（TTY）**：进度与错误明细输出到 `stderr`（仅 `stderr` 重定向且 `stdout` 仍为 TTY 时退化到 `stdout`），`stdout` 输出一行汇总摘要，完成后额外提示 `report:`（`apply` 落盘成功时）与 `out:` 路径。
- **管道或重定向（非 TTY）**：`stdout` 严格输出单个 `RunReport` JSON 对象，人类汇总摘要输出到 `stderr`，便于脚本或自动化工具直接解析。
- **中断信号**：首次按下 `Ctrl+C`（`SIGINT` / `SIGTERM`）停止派发新任务并等待已进入磁盘提交的作品完成原子提交或回滚后退出；再次按下立即强制退出。
- **退出码**：
  - `0`：帮助信息展示完成，或正常运行结束且 `failed == 0 && unmatched == 0`；
  - `1`：配置错误、运行被中断、存在 `failed` 或 `unmatched` 条目，或 `apply` 写出 `report.json` 失败；
  - `2`：未知子命令或非法命令行参数。

---

## 配置文件（`avmc.json`）

发现规则与覆盖优先级：
1. 命令行提供 `path` 时，自动尝试读取 `<path>/avmc.json`（不存在则使用默认值）。
2. 命令行省略 `path` 时，读取当前工作目录下的 `./avmc.json`（其中需提供非空 `path` 字段）。
3. 覆盖优先级：`path`（CLI > 配置）、`provider`（CLI > 配置 > `"javbus"`）、`apply`（CLI > 配置 > `false`）；其余高级字段由配置文件控制。

示例 `<path>/avmc.json`：

```json
{
  "path": "/data/videos",
  "provider": "javbus",
  "apply": false,
  "concurrency": 4,
  "javdb_base_url": "https://javdb.com",
  "proxy": {
    "url": "http://127.0.0.1:8080"
  },
  "image_proxy": false,
  "exclude_dirs": ["temp", "downloads"]
}
```

- `concurrency`：按作品编号并发的 worker 数，未设或为 `0` 时默认 `4`，有效范围 `[1, 32]`（超出自动截断）。
- `proxy.url`：元数据页面抓取代理地址（要求 `http://` 或 `https://`），代理模式下逐请求新建短连接以配合代理池换 IP。
- `image_proxy`：为 `true` 时图片下载同样走 `proxy.url`（此时 `proxy.url` 必填）。
- `exclude_dirs`：额外跳过扫描的目录（固定排除 `<path>/out/` 与 `<path>/cache/`）。

---

## 工作原理一览

给定一个视频根目录 `<path>`（例如 `/data/videos`），AVMC 按 6 步单向流水线完成整理：

1. **找视频（`scanner`）**：遍历 `<path>`（自动跳过 `<path>/out/`、`<path>/cache/` 及用户配置的排除目录），找出 `.mp4`、`.mkv`、`.avi` 视频文件。
2. **认编号并归组（`resolver`）**：从文件名与父目录名中提取唯一的作品编号 `CODE`（如 `CAWD-895`），将同一编号的视频归为一组；无法提取唯一编号的文件单独记录原因与候选编号。
3. **算变更计划（`planner`）**：检查 `<path>/out/<CODE>/` 现有哪些文件，预检路径类型冲突与跨盘移动，算出需要补齐哪些配套文件（`<CODE>.nfo`、`fanart.jpg`、`poster.jpg`）以及每个视频移入后的目标文件名（重名自动追加 `__2`、`__3`）。
4. **拿作品元数据（`metadata`）**：需要补齐文本信息或背景图时，按优先顺序查询本地快照缓存或抓取解析 `javbus` / `javdb` 详情页，返回标准作品信息与带请求头描述的图片地址。
5. **在暂存区生产配套文件（`materializer`）**：在同分区的 `<path>/cache/.staging/<run_id>/<CODE>/` 暂存目录内生成 `<CODE>.nfo`、下载 `fanart.jpg`，并裁切 `fanart.jpg` 右半边生成 `poster.jpg`。
6. **原子落盘并归档视频（`committer`）**：把暂存区生产好的配套文件以“无竞态原子且保留已有文件”的方式提交进 `<path>/out/<CODE>/`，全部配套文件就绪后再将源视频不覆盖重命名移入（多文件移动中途若遇错则按倒序无覆盖移回原位）。

归档完成后的目标目录布局：

```text
<path>/
├── out/
│   └── <CODE>/
│       ├── <CODE>.nfo
│       ├── fanart.jpg
│       ├── poster.jpg
│       └── <归档后的视频文件...>
└── cache/
    ├── report.json
    └── providers/
        └── <provider>/
            ├── <CODE>.html
            └── <CODE>.json
```

---

## 代码目录结构

```text
.
├── cmd/avmc/                  # 命令行入口外壳
├── internal/
│   ├── protocol/              # 跨模块纯数据单据、Envelope 信封与遥测事件（零内部依赖）
│   ├── pipeline/              # 6 个核心主线黑盒模块（彼此零横向导入）
│   │   ├── scanner/           # 1. 视频文件发现
│   │   ├── resolver/          # 2. 编号提取与归组
│   │   ├── planner/           # 3. 目标检视与变更规划
│   │   ├── metadata/          # 4. 元数据供给（内聚缓存与多站点降级）
│   │   ├── materializer/      # 5. 衍生制品暂存生产
│   │   └── committer/         # 6. 存储事务提交与回滚
│   ├── service/               # 4 个系统级外围服务（config / orchestrator / presenter / reporter）
│   └── support/               # 3 个模块内技术底座（cachestore / httpx / fsx）
├── arch_test.go               # 模块依赖边界自动校验测试
└── docs/                      # 架构、数据协议与开发状态文档
```

---

## 本地验证与自动构建

本地验证命令：

```bash
go test -race ./...
go vet ./...
go build -o ./bin/avmc ./cmd/avmc
```

Docker 运行示例：

```bash
docker run --rm ghcr.io/john-robertt/avmc:latest --help
docker run --rm -v /data/videos:/data/videos ghcr.io/john-robertt/avmc:latest run /data/videos
docker run --rm -v /data/videos:/data/videos ghcr.io/john-robertt/avmc:latest run /data/videos --apply
```

GitHub Actions 自动化流水线：

- **提交与 PR 自动构建（[`.github/workflows/ci.yml`](./.github/workflows/ci.yml)）**：每次推送到 `main` 或发起 PR 时自动执行三平台 `go vet`、`go test -race -count=1 ./...`（含架构边界门禁）、6 平台交叉编译（`linux`/`darwin`/`windows` × `amd64`/`arm64`）与冒烟校验、上传 7 天 CI 构建产物，并校验根目录 [`Dockerfile`](./Dockerfile) 构建通过。
- **标签自动发布（[`.github/workflows/release.yml`](./.github/workflows/release.yml)）**：推送 `v*` 版本标签（或手动触发）时自动测试、打包 6 平台发行二进制与 `SHA256SUMS.txt`、推送多架构镜像（`linux/amd64`、`linux/arm64`）至 `ghcr.io` 并发布 GitHub Release。

---

## 文档导航

- [`docs/README.md`](./docs/README.md)：文档索引与阅读指南
- [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md)：模块分工、依赖边界与关键运行机制
- [`docs/PROTOCOL.md`](./docs/PROTOCOL.md)：跨模块数据单据、`Envelope` 信封与对外契约规范
- [`docs/STATUS.md`](./docs/STATUS.md)：当前已落地内容、待实现差距与开发推进顺序
