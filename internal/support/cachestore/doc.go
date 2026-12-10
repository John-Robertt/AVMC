// Package cachestore 是本地元数据快照存储底座，仅供 internal/pipeline/metadata 模块内部调用。
//
// 它管理 <path>/cache/providers/<provider>/<CODE>.{html,json} 的读写路径与只读权限开关，
// 使用 support/fsx 保证缓存文件替换写入的原子性。
package cachestore
