package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/service/config"
)

func TestParseRunArgs(t *testing.T) {
	got, err := config.ParseRunArgs([]string{"/data/videos", "--provider", "javdb", "--apply"})
	if err != nil {
		t.Fatalf("ParseRunArgs 失败: %v", err)
	}
	if got.Path != "/data/videos" || !got.ProviderSet || got.Provider != "javdb" || !got.ApplySet || !got.Apply {
		t.Fatalf("解析结果不符: %#v", got)
	}

	got2, err := config.ParseRunArgs([]string{"--provider=javbus", "--apply=false"})
	if err != nil {
		t.Fatalf("ParseRunArgs(=) 失败: %v", err)
	}
	if got2.Path != "" || got2.PathSet || !got2.ProviderSet || got2.Provider != "javbus" || !got2.ApplySet || got2.Apply {
		t.Fatalf("解析结果不符: %#v", got2)
	}

	// 支持 POSIX `--` 分隔符以传入以 `-` 开头的目录名。
	gotDash, err := config.ParseRunArgs([]string{"--apply", "--", "-incoming"})
	if err != nil || !gotDash.PathSet || gotDash.Path != "-incoming" || !gotDash.Apply {
		t.Fatalf("`--` 后路径解析不符: got=%#v err=%v", gotDash, err)
	}

	invalidCases := [][]string{
		{"--provider"},
		{"--provider="},
		{"--provider", "other"},
		{"--apply=yes"},
		{"--unknown"},
		{"/a", "/b"},
		{""},
		{"   "},
		{"", "/b"},
	}
	for _, tc := range invalidCases {
		if _, err := config.ParseRunArgs(tc); err == nil {
			t.Errorf("非法参数 %v 应当报错", tc)
		}
	}
}

func TestLoadDiscoveryAndPrecedence(t *testing.T) {
	cwd := t.TempDir()
	target := t.TempDir()

	// 1. 无 path 且无 ./avmc.json -> config_not_found。
	if _, err := config.Load(cwd, config.CLIArgs{}); config.CodeOf(err) != protocol.ErrConfigNotFound {
		t.Fatalf("缺 avmc.json 期望 config_not_found，实际 %v", err)
	}

	// 2. 无 path 且 ./avmc.json 缺少 path -> config_missing_path。
	if err := os.WriteFile(filepath.Join(cwd, "avmc.json"), []byte(`{"provider":"javdb"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(cwd, config.CLIArgs{}); config.CodeOf(err) != protocol.ErrConfigMissingPath {
		t.Fatalf("缺少 path 期望 config_missing_path，实际 %v", err)
	}

	// 3. 无 path 且 ./avmc.json 合法（含相对 path、apply=true、代理、并发截断）。
	raw := `{
		"path": "./videos",
		"provider": "javdb",
		"apply": true,
		"concurrency": 99,
		"proxy": {"url": "http://user:pass@127.0.0.1:8080"},
		"image_proxy": true,
		"exclude_dirs": ["tmp", "dl"],
		"javdb_base_url": "https://javdb565.com/"
	}`
	if err := os.WriteFile(filepath.Join(cwd, "avmc.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := config.Load(cwd, config.CLIArgs{Apply: false, ApplySet: true, Provider: "javbus", ProviderSet: true})
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if b.WorkspaceRoot != filepath.Join(cwd, "videos") {
		t.Fatalf("相对 path 未按 cwd 解析: %q", b.WorkspaceRoot)
	}
	if b.Apply {
		t.Fatalf("CLI --apply=false 必须覆盖配置中的 apply=true")
	}
	if !reflect.DeepEqual(b.ProviderChain, []string{"javbus", "javdb"}) {
		t.Fatalf("CLI --provider 必须覆盖配置: chain=%v", b.ProviderChain)
	}
	if b.Concurrency != 32 {
		t.Fatalf("并发数超限应截断为 32，实际 %d", b.Concurrency)
	}
	if !b.ImageProxy || b.ProxyURL != "http://user:pass@127.0.0.1:8080" || b.JavDBBaseURL != "https://javdb565.com" {
		t.Fatalf("代理或 javdb_base_url 不符: %#v", b)
	}

	// 4. CLI 提供 path 且 <path>/avmc.json 不存在 -> 使用默认值成功。
	bDefault, err := config.Load(cwd, config.CLIArgs{Path: target})
	if err != nil {
		t.Fatalf("CLI 提供 path 无配置文件应成功: %v", err)
	}
	if bDefault.WorkspaceRoot != target || !reflect.DeepEqual(bDefault.ProviderChain, []string{"javbus", "javdb"}) ||
		bDefault.Apply || bDefault.Concurrency != 4 || bDefault.ImageProxy || bDefault.ProxyURL != "" {
		t.Fatalf("默认值不符: %#v", bDefault)
	}
}

func TestLoadValidationAndCredentialRedaction(t *testing.T) {
	cases := []struct {
		name         string
		jsonBody     string
		mustNotLeak  string
	}{
		{name: "bad json", jsonBody: `{invalid`},
		{name: "null json", jsonBody: `null`},
		{name: "empty file", jsonBody: `   `},
		{name: "array json", jsonBody: `[]`},
		{name: "bad provider", jsonBody: `{"provider":"foo"}`},
		{name: "image proxy without url", jsonBody: `{"image_proxy":true}`},
		{name: "proxy missing host", jsonBody: `{"proxy":{"url":"http://:8080"}}`},
		{name: "proxy bad scheme with password", jsonBody: `{"proxy":{"url":"socks5://alice:s3cr3t@127.0.0.1:1080"}}`, mustNotLeak: "s3cr3t"},
		{name: "proxy missing scheme with password", jsonBody: `{"proxy":{"url":"alice:my@pwd@127.0.0.1:8080"}}`, mustNotLeak: "my@pwd"},
		{name: "proxy slash in password", jsonBody: `{"proxy":{"url":"http://alice:ab/s3cr3t@127.0.0.1:8080"}}`, mustNotLeak: "s3cr3t"},
		{name: "proxy query in numeric password", jsonBody: `{"proxy":{"url":"http://alice:1234?s3cr3t@127.0.0.1:8080"}}`, mustNotLeak: "s3cr3t"},
		{name: "proxy hash in numeric password", jsonBody: `{"proxy":{"url":"http://alice:1234#s3cr3t@127.0.0.1:8080"}}`, mustNotLeak: "s3cr3t"},
		{name: "javdb bad scheme", jsonBody: `{"javdb_base_url":"ftp://user:topsecret@example.com"}`, mustNotLeak: "topsecret"},
		{name: "javdb rejects userinfo", jsonBody: `{"javdb_base_url":"https://alice:topsecret@mirror.example.com"}`, mustNotLeak: "topsecret"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "avmc.json"), []byte(tc.jsonBody), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := config.Load(dir, config.CLIArgs{Path: dir})
			if config.CodeOf(err) != protocol.ErrConfigInvalid {
				t.Fatalf("期望 ErrConfigInvalid，实际 %v", err)
			}
			if tc.mustNotLeak != "" && strings.Contains(err.Error(), tc.mustNotLeak) {
				t.Fatalf("错误信息泄漏了敏感密码 %q: %s", tc.mustNotLeak, err.Error())
			}
		})
	}

	// 负数并发截断到 1。
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "avmc.json"), []byte(`{"concurrency":-5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := config.Load(dir, config.CLIArgs{Path: dir})
	if err != nil || b.Concurrency != 1 {
		t.Fatalf("负数并发期望截断为 1，实际 b=%#v err=%v", b, err)
	}

	// CLI 传入普通文件路径时，不应对 <file>/avmc.json 报 ENOTDIR 伪配置错误，而应放行交由扫描阶段报 io_failed。
	filePath := filepath.Join(t.TempDir(), "not_a_dir.mp4")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bFile, err := config.Load(dir, config.CLIArgs{Path: filePath, PathSet: true})
	if err != nil || bFile.WorkspaceRoot != filePath {
		t.Fatalf("普通文件 path 应跳过可选配置读取交由 scanner 报错: b=%#v err=%v", bFile, err)
	}
}
