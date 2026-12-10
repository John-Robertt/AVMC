// Package reporter 是运行结果审计与报告输出服务。
//
// 它收集全流程产出的 Envelope 结果信封与执行轨迹，按作品编号字典序稳定排序并汇总统计计数，
// 按输出通道约定生成人类可读摘要、stdout 纯净 RunReport JSON 以及 apply 模式下的 <path>/cache/report.json。
package reporter
