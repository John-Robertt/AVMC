# AVMC 文档导航

`docs/` 目录只保留两份职责独立、单一权威源的核心规范文档，讲清楚 AVMC **怎么设计（模块边界与运行机制）** 以及 **模块与外部之间传什么数据（单据、CLI、配置、报告与 NFO 契约）**。

## 文档清单

| 文档 | 回答的核心问题 | 对应代码范围 |
| --- | --- | --- |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | 系统拆成哪几个模块？谁是主线、谁是服务？模块间如何做到互不干扰、随时可重写替换？代理短连接、暂存区、缓存与跨平台文件系统有哪些必须守住的运行不变量？ | `arch_test.go`、`internal/pipeline/`、`internal/service/`、`internal/support/` |
| [PROTOCOL.md](./PROTOCOL.md) | 模块之间传递哪几张单据？错误与站点尝试链路怎么封装？对外提供怎样的 CLI、`avmc.json`、`RunReport` JSON 与 `<CODE>.nfo` XML 格式？ | `internal/protocol/`、`cmd/avmc/`、`internal/service/config/`、`internal/service/reporter/`、`internal/pipeline/materializer/` |

## 推荐阅读顺序

1. **第一次接触本项目**：先看根目录 [`README.md`](../README.md) 了解安装与用法，再读 [ARCHITECTURE.md](./ARCHITECTURE.md) 建立完整流水线、依赖边界与关键机制的画面。
2. **准备修改或从零重写某个模块**：打开 [PROTOCOL.md](./PROTOCOL.md) 核对输入输出单据、错误码与外部产物格式，再结合 [ARCHITECTURE.md](./ARCHITECTURE.md) 第 3 节确认该模块需遵守的运行不变量。
