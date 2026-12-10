// Package committer 是核心主线第 6 棒：本地存储事务提交。
//
// 它不涉及任何影视元数据概念，只接收暂存区制品路径与源视频移动映射：
// 先创建 <path>/out/<CODE>/ 目录并将本次待提交的暂存制品以原子不覆盖方式落盘，确认全部落盘就绪后再按序重命名移入源视频；
// 若多视频移动中途失败，则按倒序将已移动视频移回原路径，并通过 FailWithPayload 返回精确的文件变更回执（CommitReceipt）。
package committer
