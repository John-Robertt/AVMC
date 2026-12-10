// Package orchestrator 是系统管道装配与并发调度服务。
//
// 它本身不内置影视解析或文件格式规则，负责按单据顺序串联 6 个主线模块传递 Envelope 信封，
// 管理按作品编号隔离的并发工作池、暂存目录清理，以及响应上下文取消（由命令行层将 SIGINT/SIGTERM 转换传入）完成优雅排空：
// - dry-run 模式下向 metadata 传入只读缓存策略，在连通性与解析校验完成后直接合拢输出规划结果，保持磁盘原状；
// - apply 模式下继续驱动 materializer 在暂存区生产制品并交由 committer 完成原子落盘与视频归档。
package orchestrator
