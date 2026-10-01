package javbus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"

	"github.com/John-Robertt/AVMC/internal/domain"
	providerx "github.com/John-Robertt/AVMC/internal/provider"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestFetch_SendsChineseLanguagePreference(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "JUR-566.html"))
	if err != nil {
		t.Fatalf("读取详情页 fixture 失败：%v", err)
	}
	code, _ := domain.ParseCode("JUR-566")
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.String() != "https://www.javbus.com/JUR-566" {
			t.Fatalf("详情页请求不符合预期：%s %s", req.Method, req.URL)
		}
		language := req.Header.Get("Accept-Language")
		if strings.Split(language, ",")[0] != "zh-CN" {
			t.Errorf("页面请求应优先使用中文，实际 Accept-Language=%q", language)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(fixture)),
			Request:    req,
		}, nil
	})}

	body, pageURL, err := (Provider{}).Fetch(context.Background(), code, client)
	if err != nil {
		t.Fatalf("抓取详情页失败：%v", err)
	}
	meta, err := (Provider{}).Parse(code, body, pageURL)
	if err != nil || meta.Code != code {
		t.Fatalf("抓取结果应能解析为对应 CODE：meta.Code=%q err=%v", meta.Code, err)
	}
}

func TestFetch_VerificationRedirect(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "JUR-566.html"))
	if err != nil {
		t.Fatalf("读取详情页 fixture 失败：%v", err)
	}
	code, _ := domain.ParseCode("JUR-566")
	location := "https://www.javbus.com/doc/driver-verify?referer=https%3A%2F%2Fwww.javbus.com%2FJUR-566"
	tests := []struct {
		name    string
		body    string
		blocked bool
	}{
		{name: "空正文", blocked: true},
		{name: "两个空格", body: "  ", blocked: true},
		{name: "混合空白", body: "\r\n\t ", blocked: true},
		{name: "成年确认页", body: `<div id="ageVerify">确认成年</div>`, blocked: true},
		{name: "验证入口链接", body: `<a href="/doc/driver-verify">验证</a>`, blocked: true},
		{name: "完整详情页", body: string(fixture)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if requests > 1 {
					t.Fatalf("Fetch 应直接处理 302 正文，实际请求了 %s", req.URL)
				}
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{location}},
					Body:       io.NopCloser(strings.NewReader(tt.body)),
					Request:    req,
				}, nil
			})}

			body, pageURL, err := (Provider{}).Fetch(context.Background(), code, client)
			if tt.blocked {
				var blocked *providerx.BlockedError
				if !errors.As(err, &blocked) {
					t.Fatalf("验证重定向应返回 BlockedError，实际 body=%q err=%v", body, err)
				}
				if blocked.Reason != "driver-verify" || blocked.URL != location {
					t.Fatalf("验证受阻原因不符合预期：%+v", blocked)
				}
				return
			}
			if err != nil || string(body) != tt.body {
				t.Fatalf("302 完整详情页应原样返回：err=%v", err)
			}
			meta, err := (Provider{}).Parse(code, body, pageURL)
			if err != nil || meta.Code != code {
				t.Fatalf("302 详情页应能解析为对应 CODE：meta.Code=%q err=%v", meta.Code, err)
			}
		})
	}
}

func TestPrepareImageRequest_AddsJavBusHeaders(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://www.javbus.com/pic.jpg", nil)
	if err != nil {
		t.Fatalf("创建请求失败：%v", err)
	}

	Provider{}.PrepareImageRequest(req, domain.MovieMeta{Website: "https://www.javbus.com/CAWD-895"})

	if req.Header.Get("Referer") != "https://www.javbus.com/CAWD-895" {
		t.Fatalf("Referer 不符合预期：%q", req.Header.Get("Referer"))
	}
	if req.Header.Get("Cookie") != "age=verified" {
		t.Fatalf("Cookie 不符合预期：%q", req.Header.Get("Cookie"))
	}
}

func TestParse_Golden(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatalf("读取 testdata 失败：%v", err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatalf("未找到任何 fixture（testdata/*.html）")
	}

	update := os.Getenv("UPDATE_GOLDEN") == "1"
	if update {
		if err := os.MkdirAll("golden", 0o755); err != nil {
			t.Fatalf("创建 golden 目录失败：%v", err)
		}
	}

	for _, name := range names {
		base := strings.TrimSuffix(name, ".html")
		code, ok := domain.ParseCode(base)
		if !ok {
			t.Fatalf("fixture 文件名不是合法 CODE：%s", name)
		}

		html, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatalf("读取 fixture 失败：%v", err)
		}
		pageURL := canonicalURLFromHTML(t, html)
		if pageURL == "" {
			pageURL = "https://www.javbus.com/" + base
		}

		meta, err := Provider{}.Parse(code, html, pageURL)
		if err != nil {
			t.Fatalf("Parse 失败：code=%s fixture=%s err=%v", code, name, err)
		}

		got, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			t.Fatalf("json.Marshal 失败：%v", err)
		}
		got = append(got, '\n')

		goldenPath := filepath.Join("golden", base+".json")
		if update {
			if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
				t.Fatalf("写入 golden 失败：%v", err)
			}
			continue
		}

		want, err := os.ReadFile(goldenPath)
		if err != nil {
			t.Fatalf("读取 golden 失败：%s err=%v（可用 UPDATE_GOLDEN=1 生成）", goldenPath, err)
		}
		if string(want) != string(got) {
			t.Fatalf("golden 不匹配：%s（重新生成：UPDATE_GOLDEN=1 go test ./internal/provider/javbus）", goldenPath)
		}
	}
}

func canonicalURLFromHTML(t *testing.T, html []byte) string {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(html))
	if err != nil {
		t.Fatalf("解析 fixture HTML 失败：%v", err)
	}
	href, _ := doc.Find("link[rel='canonical']").First().Attr("href")
	return strings.TrimSpace(href)
}
