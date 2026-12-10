package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

const (
	defaultProvider    = "javbus"
	defaultConcurrency = 4
	minConcurrency     = 1
	maxConcurrency     = 32
)

// CLIArgs 保存 `avmc run` 命令解析后的参数及其显式设置标记，用于精确实现 CLI 覆盖配置文件的优先级。
type CLIArgs struct {
	Path    string
	PathSet bool

	Provider    string
	ProviderSet bool

	Apply    bool
	ApplySet bool
}

type fileConfig struct {
	Path         string       `json:"path"`
	Provider     string       `json:"provider"`
	Apply        *bool        `json:"apply"`
	Concurrency  int          `json:"concurrency"`
	Proxy        *proxyConfig `json:"proxy"`
	ImageProxy   bool         `json:"image_proxy"`
	ExcludeDirs  []string     `json:"exclude_dirs"`
	JavDBBaseURL string       `json:"javdb_base_url"`
}

type proxyConfig struct {
	URL string `json:"url"`
}

// Bundle 是合并 CLI 参数与 avmc.json 并完成校验后的无冗余生效配置，供调度层按模块边界拆发。
// ProviderChain[0] 即首选站点；ImageProxy 为 true 时保证 ProxyURL 非空。
type Bundle struct {
	WorkspaceRoot string
	Apply         bool
	ProviderChain []string
	Concurrency   int
	ExcludeDirs   []string
	ProxyURL      string
	ImageProxy    bool
	JavDBBaseURL  string
}

type configError struct {
	code protocol.ErrorCode
	path string
	err  error
}

func (e *configError) Error() string {
	switch e.code {
	case protocol.ErrConfigNotFound:
		return fmt.Sprintf("未找到配置文件 %q；请传入目标路径或在当前目录创建 avmc.json", e.path)
	case protocol.ErrConfigMissingPath:
		return fmt.Sprintf("配置文件 %q 缺少必填字段 path", e.path)
	default:
		if e.path == "" {
			return fmt.Sprintf("%v", e.err)
		}
		return fmt.Sprintf("配置文件 %q 无效：%v", e.path, e.err)
	}
}

// CodeOf 从错误链中提取配置错误码；若非配置错误，返回空串。
func CodeOf(err error) protocol.ErrorCode {
	var e *configError
	if errors.As(err, &e) {
		return e.code
	}
	return ""
}

// ParseRunArgs 解析 `avmc run` 后的命令行参数（位置参数 path、--provider、--apply[=true|false] 与 -- 选项分隔符）。
func ParseRunArgs(args []string) (CLIArgs, error) {
	var (
		ra          CLIArgs
		endOfFlags  bool
		addPosition = func(val string) error {
			if strings.TrimSpace(val) == "" {
				return errors.New("path 不能为空")
			}
			if ra.PathSet {
				return fmt.Errorf("重复的 path：%q 与 %q", ra.Path, val)
			}
			ra.Path = val
			ra.PathSet = true
			return nil
		}
	)

	for i := 0; i < len(args); i++ {
		a := args[i]
		if endOfFlags {
			if err := addPosition(a); err != nil {
				return CLIArgs{}, err
			}
			continue
		}
		switch {
		case a == "--":
			endOfFlags = true
		case a == "--provider":
			if i+1 >= len(args) {
				return CLIArgs{}, errors.New("--provider 需要一个值")
			}
			i++
			ra.Provider = args[i]
			ra.ProviderSet = true
		case strings.HasPrefix(a, "--provider="):
			ra.Provider = strings.TrimPrefix(a, "--provider=")
			ra.ProviderSet = true
		case a == "--apply":
			ra.Apply = true
			ra.ApplySet = true
		case strings.HasPrefix(a, "--apply="):
			v := strings.TrimPrefix(a, "--apply=")
			switch v {
			case "true":
				ra.Apply = true
			case "false":
				ra.Apply = false
			default:
				return CLIArgs{}, fmt.Errorf("--apply 只能是 true 或 false，实际是 %q", v)
			}
			ra.ApplySet = true
		case strings.HasPrefix(a, "-"):
			return CLIArgs{}, fmt.Errorf("未知参数 %q", a)
		default:
			if err := addPosition(a); err != nil {
				return CLIArgs{}, err
			}
		}
	}

	if ra.ProviderSet {
		if err := validateProvider(ra.Provider, "--provider"); err != nil {
			return CLIArgs{}, err
		}
	}

	return ra, nil
}

// Load 按固定发现规则读取 avmc.json 并按覆盖优先级合并 CLI 参数，输出最终生效配置。
//
// 发现规则：
// 1. CLI 提供 path：当 <path> 为目录时可选读取 <path>/avmc.json（不存在不报错；若 <path> 不存在或非目录则跳过读取交由扫描期报错）；
// 2. CLI 未提供 path：必须读取 <cwd>/avmc.json，且其中必须包含非空 path 字段。
func Load(cwd string, cli CLIArgs) (Bundle, error) {
	cwdAbs, err := filepath.Abs(cwd)
	if err != nil {
		return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cwd, err: err}
	}

	var (
		absPath string
		cfgPath string
		fc      fileConfig
	)

	if cli.PathSet || strings.TrimSpace(cli.Path) != "" {
		if strings.TrimSpace(cli.Path) == "" {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, err: errors.New("CLI 参数 path 不能为空")}
		}
		absPath = absCleanFrom(cwdAbs, cli.Path)
		cfgPath = filepath.Join(absPath, "avmc.json")
		// 仅在目标路径已存在且是目录时尝试读取可选的 <path>/avmc.json，避免普通文件路径触发 ENOTDIR 误报 config_invalid。
		if fi, statErr := os.Stat(absPath); statErr == nil && fi.IsDir() {
			fc, _, err = readFileConfig(cfgPath)
			if err != nil {
				return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cfgPath, err: err}
			}
		}
	} else {
		cfgPath = filepath.Join(cwdAbs, "avmc.json")
		var exists bool
		fc, exists, err = readFileConfig(cfgPath)
		if err != nil {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cfgPath, err: err}
		}
		if !exists {
			return Bundle{}, &configError{code: protocol.ErrConfigNotFound, path: cfgPath, err: os.ErrNotExist}
		}
		if strings.TrimSpace(fc.Path) == "" {
			return Bundle{}, &configError{code: protocol.ErrConfigMissingPath, path: cfgPath}
		}
		absPath = absCleanFrom(cwdAbs, fc.Path)
	}

	return merge(absPath, cli, fc, cfgPath)
}

func merge(absPath string, cli CLIArgs, fc fileConfig, cfgPath string) (Bundle, error) {
	// provider：CLI > config > 默认 javbus。
	provider := defaultProvider
	if cli.ProviderSet {
		if err := validateProvider(cli.Provider, "--provider"); err != nil {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, err: err}
		}
		provider = cli.Provider
	} else if strings.TrimSpace(fc.Provider) != "" {
		provider = strings.TrimSpace(fc.Provider)
		if err := validateProvider(provider, "provider"); err != nil {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cfgPath, err: err}
		}
	}

	// apply：CLI > config > 默认 false（dry-run）。
	apply := false
	if cli.ApplySet {
		apply = cli.Apply
	} else if fc.Apply != nil {
		apply = *fc.Apply
	}

	// concurrency：0 或未设默认 4，其余截断在 [1, 32]。
	concurrency := fc.Concurrency
	if concurrency == 0 {
		concurrency = defaultConcurrency
	}
	if concurrency < minConcurrency {
		concurrency = minConcurrency
	}
	if concurrency > maxConcurrency {
		concurrency = maxConcurrency
	}

	proxyURL := ""
	if fc.Proxy != nil {
		proxyURL = strings.TrimSpace(fc.Proxy.URL)
	}
	if proxyURL != "" {
		if err := validateHTTPURL("proxy.url", proxyURL, true); err != nil {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cfgPath, err: err}
		}
	}
	if fc.ImageProxy && proxyURL == "" {
		return Bundle{}, &configError{
			code: protocol.ErrConfigInvalid,
			path: cfgPath,
			err:  errors.New("image_proxy=true 时必须配置非空的 proxy.url"),
		}
	}

	javdbBaseURL := strings.TrimSpace(fc.JavDBBaseURL)
	if javdbBaseURL != "" {
		if err := validateHTTPURL("javdb_base_url", javdbBaseURL, false); err != nil {
			return Bundle{}, &configError{code: protocol.ErrConfigInvalid, path: cfgPath, err: err}
		}
		javdbBaseURL = strings.TrimRight(javdbBaseURL, "/")
	}

	return Bundle{
		WorkspaceRoot: absPath,
		Apply:         apply,
		ProviderChain: buildProviderChain(provider),
		Concurrency:   concurrency,
		ExcludeDirs:   append([]string(nil), fc.ExcludeDirs...),
		ProxyURL:      proxyURL,
		ImageProxy:    fc.ImageProxy,
		JavDBBaseURL:  javdbBaseURL,
	}, nil
}

func buildProviderChain(primary string) []string {
	if primary == "javdb" {
		return []string{"javdb", "javbus"}
	}
	return []string{"javbus", "javdb"}
}

func validateProvider(p, label string) error {
	switch p {
	case "javbus", "javdb":
		return nil
	case "":
		return fmt.Errorf("%s 不能为空", label)
	default:
		return fmt.Errorf("%s 只能是 javbus 或 javdb，实际是 %q", label, p)
	}
}

func validateHTTPURL(field, raw string, allowUserInfo bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "@") {
		return fmt.Errorf("%s 无效（要求完整 http/https 地址）：%q", field, redactRawURL(raw, u))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s 必须使用 http 或 https 协议：%q", field, u.Redacted())
	}
	if !allowUserInfo && u.User != nil {
		return fmt.Errorf("%s 不支持携带认证凭据：%q", field, u.Redacted())
	}
	return nil
}

func redactRawURL(raw string, parsed *url.URL) string {
	if parsed != nil && parsed.Host != "" && !strings.ContainsAny(parsed.Path+parsed.RawQuery+parsed.Fragment, "@") {
		return parsed.Redacted()
	}
	prefix := ""
	rest := raw
	if idx := strings.Index(raw, "://"); idx >= 0 {
		prefix = raw[:idx+3]
		rest = raw[idx+3:]
	}
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		return prefix + "***@" + rest[at+1:]
	}
	return raw
}

func absCleanFrom(base, p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Clean(filepath.Join(base, p))
}

func readFileConfig(path string) (fc fileConfig, exists bool, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fileConfig{}, false, nil
		}
		return fileConfig{}, false, err
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fileConfig{}, true, errors.New("配置文件顶层必须是 JSON 对象")
	}
	if err := json.Unmarshal(trimmed, &fc); err != nil {
		return fileConfig{}, true, err
	}
	return fc, true, nil
}
