# AVMC 文档导航

`docs/` 目录用三份职责独立的文档，讲清楚 AVMC **怎么设计、模块间传什么数据、当前开发到了哪一步**。

## 文档清单

| 文档 | 文档性质 | 回答的核心问题 | 对应代码范围 |
| --- | --- | --- | --- |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | 目标设计规范 | 系统拆成哪几个模块？谁是主线、谁是服务？模块间如何做到互不干扰、随时可重写替换？ | `arch_test.go`、`internal/pipeline/`、`internal/service/`、`internal/support/` |
| [PROTOCOL.md](./PROTOCOL.md) | 目标设计规范 | 模块之间传递哪几张单据？错误与站点尝试链路怎么封装？对外提供怎样的 CLI、`avmc.json` 和 `RunReport` JSON？ | `internal/protocol/`、`cmd/avmc/`、`internal/service/config/`、`internal/service/reporter/` |
| [STATUS.md](./STATUS.md) | 开发状态与路线 | 现在哪些部分已经写好可运行？距离完整目标还差哪几步？下一步先写哪个包？ | 全仓各包 |

## 推荐阅读顺序

1. 第一次接触本项目：先读 [ARCHITECTURE.md](./ARCHITECTURE.md)，花 3 分钟建立整个流水线和模块边界的画面。
2. 准备编写或重写某个模块：打开 [PROTOCOL.md](./PROTOCOL.md) 确认该模块的输入单据、输出信封与错误码，再看 [STATUS.md](./STATUS.md) 确认上下游依赖的当前进度。
