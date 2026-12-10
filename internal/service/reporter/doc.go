// Package reporter 是运行结果审计与报告输出服务。
//
// 它接收调度器解包后的协议记录（未匹配文件、规划失败、全局错误与作品条目），
// 负责投影为标准 ReportItem、按作品编号字典序稳定排序并汇总统计计数，
// 按输出通道约定输出人类可读摘要、stdout 纯净 RunReport JSON 以及 apply 模式下的 <path>/cache/report.json。
package reporter
