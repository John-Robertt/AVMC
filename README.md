# AVMC

AVMC 是一个单二进制 Go 命令行工具，用来把存放零散视频文件的本地目录整理成媒体服务器（Plex、Jellyfin、Emby、Kodi）可直接扫描的标准目录结构，并自动补齐配套元数据文件。

> **当前工程状态**：仓库已完成架构骨架与协议基线初始化，各模块正在按序构建中。当前实现进展与分步构建路线见 [`docs/STATUS.md`](./docs/STATUS.md)。

---

## 工作原理一览

给定一个视频根目录 `<path>`（例如 `/data/videos`），AVMC 按 6 步单向流水线完成整理：

1. **找视频（`scanner`）**：遍历 `<path>`（自动跳过 `<path>/out/`、`<path>/cache/` 及用户配置的排除目录），找出 `.mp4`、`.mkv`、`.avi` 视频文件。
2. **认编号并归组（`resolver`）**：从文件名与父目录名中提取唯一的作品编号 `CODE`（如 `CAWD-895`），将同一编号的视频归为一组；无法提取唯一编号的文件单独记录原因与候选编号。
3. **算变更计划（`planner`）**：检查 `<path>/out/<CODE>/` 现有哪些文件，算出需要补齐哪些配套文件（`<CODE>.nfo`、`fanart.jpg`、`poster.jpg`）以及每个视频移入后的目标文件名（重名自动追加 `__2`、`__3`）。
4. **拿作品元数据（`metadata`）**：需要补齐文本信息或背景图时，按优先顺序查询本地快照缓存或抓取解析 `javbus` / `javdb` 详情页，返回标准作品信息与带请求头描述的图片地址。
5. **在暂存区生产配套文件（`materializer`）**：在同分区的 `<path>/cache/.staging/` 暂存目录内生成 `<CODE>.nfo`、下载 `fanart.jpg`，并裁切 `fanart.jpg` 右半边生成 `poster.jpg`。
6. **原子落盘并归档视频（`committer`）**：把暂存区生产好的配套文件以“原子且保留已有文件”的方式提交进 `<path>/out/<CODE>/`，全部配套文件就绪后再将源视频重命名移入（多文件移动中途若遇错则按倒序移回原位）。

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

## 本地验证命令

```bash
go test ./...
go vet ./...
go build -o ./bin/avmc ./cmd/avmc
```

---

## 文档导航

- [`docs/README.md`](./docs/README.md)：文档索引与阅读指南
- [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md)：模块分工、依赖边界与关键运行机制
- [`docs/PROTOCOL.md`](./docs/PROTOCOL.md)：跨模块数据单据、`Envelope` 信封与对外契约规范
- [`docs/STATUS.md`](./docs/STATUS.md)：当前已落地内容、待实现差距与开发推进顺序
