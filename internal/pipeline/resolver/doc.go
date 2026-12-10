// Package resolver 是核心主线第 2 棒：作品标识解析与归组。
//
// 它在纯内存中读取 scanner 输出的文件资产列表，从文件名与父目录名中提取唯一规范化作品编号（如 CAWD-895），
// 将同一编号的多个视频文件归并排序为一个作品单元（WorkUnit），将无法提取或匹配出多个不同编号的文件分流至未识别列表（UnresolvedAsset）。
package resolver
