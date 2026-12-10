// Package scanner 是核心主线第 1 棒：媒体文件发现。
//
// 它接收扫描根目录与排除路径集合（始终包含 <path>/out 与 <path>/cache），遍历目录筛选目标视频文件，
// 一次性算好每个文件的绝对路径与相对根目录路径，输出自包含的文件资产列表供 resolver 消费。
package scanner
