// cmd/avmc 是 AVMC 的命令行入口外壳。
//
// 工作原理：
// 1. 解析终端命令参数并交给 internal/service/config 合并 avmc.json，生成生效配置。
// 2. 接管 SIGINT / SIGTERM 系统信号（首次信号触发上下文取消以优雅排空，同时释放拦截让二次信号立即可强退），调用 internal/service/orchestrator 串联 6 个主线模块处理目标视频目录。
// 3. 将单向遥测事件交给 internal/service/presenter 渲染交互终端进度，将最终运行报告交给 internal/service/reporter 分流输出并返回退出码。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/John-Robertt/AVMC/internal/service/config"
	"github.com/John-Robertt/AVMC/internal/service/orchestrator"
	"github.com/John-Robertt/AVMC/internal/service/presenter"
	"github.com/John-Robertt/AVMC/internal/service/reporter"
)

type cliEnv struct {
	cwd       string
	stdout    io.Writer
	stderr    io.Writer
	stdoutTTY bool
	stderrTTY bool
}

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	doneCh := make(chan struct{})
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigCh:
			// 收到首次中断信号：取消上下文触发优雅排空，并立即恢复默认信号行为以便二次 Ctrl+C 强退。
			signal.Stop(sigCh)
			cancel()
		case <-doneCh:
		}
	}()

	exitCode := runMain(ctx)
	signal.Stop(sigCh)
	close(doneCh)
	cancel()
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func runMain(ctx context.Context) int {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取当前目录失败：%v\n", err)
		return 1
	}
	return runCLI(ctx, os.Args[1:], cliEnv{
		cwd:       cwd,
		stdout:    os.Stdout,
		stderr:    os.Stderr,
		stdoutTTY: isTTY(os.Stdout),
		stderrTTY: isTTY(os.Stderr),
	})
}

func runCLI(ctx context.Context, args []string, env cliEnv) int {
	if len(args) == 0 || args[0] == "help" || isHelpFlag(args[0]) {
		printUsage(env.stdout)
		return 0
	}

	switch args[0] {
	case "run":
		return runSubcommand(ctx, args[1:], env)
	default:
		fmt.Fprintf(env.stderr, "未知命令：%q\n\n", args[0])
		printUsage(env.stderr)
		return 2
	}
}

func runSubcommand(ctx context.Context, args []string, env cliEnv) int {
	for _, a := range args {
		if a == "--" {
			break
		}
		if isHelpFlag(a) {
			printRunUsage(env.stdout)
			return 0
		}
	}

	cliArgs, err := config.ParseRunArgs(args)
	if err != nil {
		fmt.Fprintf(env.stderr, "参数错误：%v\n\n", err)
		printRunUsage(env.stderr)
		return 2
	}

	cwdAbs, err := filepath.Abs(env.cwd)
	if err != nil {
		fmt.Fprintf(env.stderr, "解析当前目录失败：%v\n", err)
		return 1
	}

	eff, err := config.Load(cwdAbs, cliArgs)
	if err != nil {
		dryRun := !(cliArgs.ApplySet && cliArgs.Apply)
		rr := reporter.ConfigErrorReport(cwdAbs, dryRun, config.CodeOf(err), err.Error())
		_ = reporter.Emit(env.stdout, env.stderr, env.stdoutTTY, rr)
		return 1
	}

	var (
		ui   *presenter.UI
		emit orchestrator.EmitFunc
	)
	if progressW, interactive := pickProgressWriter(env); interactive {
		ui = presenter.New(progressW)
		defer ui.Close()
		emit = ui.Handle
	}

	rr := orchestrator.Run(ctx, orchestrator.Config{
		WorkspaceRoot: eff.WorkspaceRoot,
		Apply:         eff.Apply,
		ProviderChain: eff.ProviderChain,
		Concurrency:   eff.Concurrency,
		ExcludeDirs:   eff.ExcludeDirs,
		ProxyURL:      eff.ProxyURL,
		ImageProxy:    eff.ImageProxy,
		JavDBBaseURL:  eff.JavDBBaseURL,
	}, emit)

	var reportWriteErr error
	reportWritten := false
	if eff.Apply {
		if err := reporter.WriteReportFile(eff.WorkspaceRoot, rr); err != nil {
			reportWriteErr = err
			fmt.Fprintf(env.stderr, "写入 report.json 失败：%v\n", err)
		} else {
			reportWritten = true
		}
	}

	if err := reporter.Emit(env.stdout, env.stderr, env.stdoutTTY, rr); err != nil {
		fmt.Fprintf(env.stderr, "输出运行报告失败：%v\n", err)
		return 1
	}
	if ui != nil {
		if fi, statErr := os.Stat(eff.WorkspaceRoot); statErr == nil && fi.IsDir() {
			ui.PrintLocations(reportWritten)
		}
	}

	if reportWriteErr != nil || ctx.Err() != nil || rr.Summary.Failed > 0 || rr.Summary.Unmatched > 0 {
		return 1
	}
	return 0
}

func isHelpFlag(s string) bool {
	return s == "-h" || s == "--help"
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `用法：
  avmc run [path] [--provider javbus|javdb] [--apply[=true|false]]

命令：
  run    运行流程（默认 dry-run）

使用 "avmc run --help" 查看详细说明。
`)
}

func printRunUsage(w io.Writer) {
	fmt.Fprint(w, `用法：
  avmc run [path] [--provider javbus|javdb] [--apply[=true|false]]

参数：
  --provider  首选 provider：javbus|javdb（未指定则读配置文件；最终默认 javbus）
  --apply     执行落盘与移动（默认 dry-run）；支持 --apply=false 覆盖配置中的 apply=true
  -h, --help  显示帮助
`)
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func pickProgressWriter(env cliEnv) (io.Writer, bool) {
	// 进度输出只在交互终端启用；默认写到 stderr，当仅 stderr 重定向且 stdout 仍为 TTY 时退化到 stdout，保持非 TTY stdout 为纯净 RunReport JSON。
	if env.stderrTTY {
		return env.stderr, true
	}
	if env.stdoutTTY {
		return env.stdout, true
	}
	return nil, false
}
