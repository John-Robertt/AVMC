// Package fsx 是跨平台原子文件系统原语底座，供 planner、materializer、committer、cachestore 与 reporter 内部调用。
//
// 它提供同目录临时文件写入、文件与目录 fsync、基于硬链接/系统原语的无竞态不覆盖提交（含暂存制品提交与视频不覆盖移动）、
// 原子替换写入、同文件系统挂载点预检以及跨文件系统移动（EXDEV）精确识别能力。
package fsx
