// Package protocol 定义 AVMC 跨模块通信的纯数据单据、统一结果信封（Envelope）与遥测事件（TelemetryEvent）。
//
// 为了让任何一个模块从零重写或更换编程语言时其余模块保持不变，本包只声明可直接序列化为 JSON 的纯值结构体与常量枚举，
// 不依赖仓库内任何其他包，也不包含跨模块函数回调或行为接口。
package protocol
