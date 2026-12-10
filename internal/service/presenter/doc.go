// Package presenter 是交互终端实时进度展示服务。
//
// 它只读订阅运行过程中发出的强类型 TelemetryEvent 事件流，在交互式终端呈现阶段统计、
// 当前正在处理的作品编号与所处子阶段以及长耗时等待心跳，与主线业务执行完全解耦。
package presenter
