// Package config 是入口配置收敛服务。
//
// 它解析命令行传入的 path、provider、apply 参数，按固定规则查找并读取 avmc.json，
// 校验并合并覆盖优先级后，将配置拆分为各主线模块与服务各自命名空间下的最小参数结构。
package config
