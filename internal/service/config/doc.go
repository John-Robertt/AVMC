// Package config 是入口配置收敛服务。
//
// 它解析命令行传入的 path、provider、apply 参数，按固定规则查找并读取 avmc.json，
// 完成字段校验与覆盖优先级合并后，输出统一生效配置 Bundle 供调度层按模块边界分发。
package config
