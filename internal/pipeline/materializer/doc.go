// Package materializer 是核心主线第 5 棒：衍生制品物化生产。
//
// 它是一个无状态的算子执行器：接收 planner 给出的明确制品生产指令与 metadata 给出的作品元数据，
// 在与输出库同分区的暂存目录 <path>/cache/.staging/<run_id>/<unit_id>/ 中渲染 <CODE>.nfo、下载 fanart.jpg 并裁切生成 poster.jpg，
// 输出暂存文件引用列表（StagedArtifact）交由 committer 统一提交。
package materializer
