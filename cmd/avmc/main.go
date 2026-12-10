// cmd/avmc 是 AVMC 的命令行入口外壳。
//
// 工作原理：
// 1. 接收终端命令参数，交给 internal/service/config 合并 avmc.json 生成各模块配置。
// 2. 启动 internal/service/orchestrator 串联 6 个主线模块处理目标视频目录。
// 3. 将实时遥测事件交给 internal/service/presenter 展示，将最终汇总信封交给 internal/service/reporter 输出报告并返回退出码。
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "avmc: skeleton initialized (pipeline implementation pending)")
}
