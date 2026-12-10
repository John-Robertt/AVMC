package metadata

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/cachestore"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJavBusAndJavDBOfflineFixturesFullFields(t *testing.T) {
	// 1. JavBus 3 份真实 HTML 样本全字段验证（含 JUR-566 完整契约断言与防盗链请求头）。
	for _, code := range []string{"JUR-566", "KUM-013", "SNOS-052"} {
		html, err := os.ReadFile(filepath.Join("testdata", "javbus", code+".html"))
		if err != nil {
			t.Fatalf("读取 javbus fixture %s 失败: %v", code, err)
		}
		meta, err := parseSiteHTML(javbusSite{}, "javbus", code, html, "")
		if err != nil {
			t.Fatalf("javbus Parse(%s) 失败: %v", code, err)
		}
		if meta.Code != code || meta.Title == "" || meta.Fanart == nil || meta.Fanart.URL == "" {
			t.Fatalf("javbus(%s) 关键字段缺失: %#v", code, meta)
		}
		if meta.Fanart.Headers["Referer"] != meta.Website || meta.Fanart.Headers["Cookie"] != "age=verified" {
			t.Fatalf("javbus(%s) Fanart.Headers 不符合防盗链约定: %#v", code, meta.Fanart.Headers)
		}
		if code == "JUR-566" {
			if meta.Director != "加州夏" || meta.Studio != "マドンナ" || meta.Label != "Madonna" ||
				meta.ReleaseDate != "2025-12-04" || meta.Year != 2025 || meta.RuntimeMinutes != 123 ||
				meta.Rating != nil || meta.Website != "https://www.javbus.com/JUR-566" ||
				meta.CoverURL != "https://www.javbus.com/pics/cover/bul6_b.jpg" ||
				!reflect.DeepEqual(meta.Actors, []string{"沖宮那美"}) ||
				!reflect.DeepEqual(meta.Genres, []string{"成熟的女人", "單體作品", "已婚婦女", "處男", "巨乳", "中出", "DMM獨家", "4K", "高畫質"}) {
				t.Fatalf("javbus JUR-566 全字段与契约不符: %#v", meta)
			}
		}
	}

	// 2. JavDB 搜索跳转 + 3 份样本全字段（origin-title 优先、男性演员过滤、评分/千分位投票数）。
	searchHTML, err := os.ReadFile(filepath.Join("testdata", "javdb", "search.html"))
	if err != nil {
		t.Fatal(err)
	}
	href, err := findJavDBDetailHref(searchHTML, "SNOS-052")
	if err != nil || href != "/v/ve39eW" {
		t.Fatalf("findJavDBDetailHref(SNOS-052) = (%q, %v), want (/v/ve39eW, nil)", href, err)
	}

	checkJavDB := func(code string) protocol.WorkMetadata {
		t.Helper()
		html, err := os.ReadFile(filepath.Join("testdata", "javdb", code+".html"))
		if err != nil {
			t.Fatal(err)
		}
		meta, err := parseSiteHTML(javdbSite{}, "javdb", code, html, "")
		if err != nil {
			t.Fatalf("javdb Parse(%s) 失败: %v", code, err)
		}
		return meta
	}

	jur := checkJavDB("JUR-566")
	if jur.Studio != "マドンナ(Madonna)" || jur.Director != "加州夏" || jur.RuntimeMinutes != 120 ||
		jur.Year != 2025 || jur.Rating == nil || jur.Rating.Value != 4.3 || jur.Rating.Votes != 783 ||
		!reflect.DeepEqual(jur.Actors, []string{"沖宮那美"}) {
		t.Fatalf("javdb JUR-566 全字段不符: %#v", jur)
	}

	snos := checkJavDB("SNOS-052")
	if snos.Studio != "S1 NO.1 STYLE" || snos.RuntimeMinutes != 160 ||
		snos.Rating == nil || snos.Rating.Value != 4.39 || snos.Rating.Votes != 1158 ||
		!reflect.DeepEqual(snos.Actors, []string{"東実果"}) || // 应已过滤男演员
		snos.Website != "https://javdb.com/v/ve39eW" {
		t.Fatalf("javdb SNOS-052 全字段不符: %#v", snos)
	}

	kum := checkJavDB("KUM-013")
	if kum.Title != "潜入女捜査官02" || kum.Series != "潜入女捜査官" ||
		kum.Rating == nil || kum.Rating.Value != 4.1 || kum.Rating.Votes != 99 ||
		!reflect.DeepEqual(kum.Actors, []string{"君島みお", "森沢かな"}) {
		t.Fatalf("javdb KUM-013 全字段不符（origin-title 优先）: %#v", kum)
	}
}

func TestJavBusRedirectVerificationAndNormal301Follow(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "javbus", "JUR-566.html"))
	if err != nil {
		t.Fatal(err)
	}
	verifyLoc := "https://www.javbus.com/doc/driver-verify?referer=https%3A%2F%2Fwww.javbus.com%2FJUR-566"

	// 1. 302 到 driver-verify 但正文是完整详情页 -> 不跟随并直接成功解析。
	clientOK := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(r.Header.Get("Accept-Language"), "zh-CN") {
			t.Errorf("期望中文 Accept-Language，实际 %q", r.Header.Get("Accept-Language"))
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{verifyLoc}},
			Body:       io.NopCloser(bytes.NewReader(fixture)),
			Request:    r,
		}, nil
	})}
	fOK, _ := New(Config{WorkspaceRoot: t.TempDir(), HTTPClient: clientOK})
	env := fOK.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "JUR-566",
		ProviderChain: []string{"javbus"},
		CachePolicy:   protocol.CacheReadOnly,
	})
	if env.Status != protocol.StatusOK || env.Payload == nil || env.Payload.Metadata == nil {
		t.Fatalf("302 完整详情页应成功，实际 %#v", env)
	}

	// 2. 302 到 driver-verify 且正文是验证页 -> 返回 ErrFetchFailed（driver-verify）。
	clientBlocked := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{verifyLoc}},
			Body:       io.NopCloser(strings.NewReader(`<div id="ageVerify">verify</div>`)),
			Request:    r,
		}, nil
	})}
	fBlocked, _ := New(Config{WorkspaceRoot: t.TempDir(), HTTPClient: clientBlocked})
	env2 := fBlocked.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "JUR-566",
		ProviderChain: []string{"javbus"},
		CachePolicy:   protocol.CacheReadOnly,
	})
	if env2.Status != protocol.StatusFailed || env2.Diagnostic.Code != protocol.ErrFetchFailed ||
		!strings.Contains(env2.Diagnostic.Message, "driver-verify") ||
		env2.Payload == nil || len(env2.Payload.Attempts) != 1 {
		t.Fatalf("driver-verify 失败信封不符合预期: %#v", env2)
	}

	// 3. 合法 301 跳转（非 driver-verify）-> 正常跟随并拿到最终详情页。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/JUR-566" {
			http.Redirect(w, r, "/canonical/JUR-566", http.StatusMovedPermanently)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fixture)
	}))
	defer srv.Close()

	// 把请求重定向到本地测试服务器模拟正常 301 跟随。
	rewriteClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		clone := r.Clone(r.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return srv.Client().Transport.RoundTrip(clone)
	})}
	f301, _ := New(Config{WorkspaceRoot: t.TempDir(), HTTPClient: rewriteClient})
	env301 := f301.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "JUR-566",
		ProviderChain: []string{"javbus"},
		CachePolicy:   protocol.CacheReadOnly,
	})
	if env301.Status != protocol.StatusOK || !strings.HasSuffix(env301.Payload.Metadata.Website, "/canonical/JUR-566") {
		t.Fatalf("合法 301 重定向应自动跟随并更新 Website: %#v", env301)
	}
}

func TestFallbackSymmetricCacheCorruptJSONRecoveryAndCancel(t *testing.T) {
	root := t.TempDir()
	javdbSearch, err := os.ReadFile(filepath.Join("testdata", "javdb", "search.html"))
	if err != nil {
		t.Fatal(err)
	}
	javdbDetail, err := os.ReadFile(filepath.Join("testdata", "javdb", "SNOS-052.html"))
	if err != nil {
		t.Fatal(err)
	}

	netCalls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		netCalls++
		switch {
		case strings.Contains(r.URL.Host, "javbus"):
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("403")), Request: r}, nil
		case strings.Contains(r.URL.Path, "/search"):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(javdbSearch)), Request: r}, nil
		default:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(javdbDetail)), Request: r}, nil
		}
	})}
	f, err := New(Config{WorkspaceRoot: root, HTTPClient: client})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 首选 403 -> 降级 javdb 成功并写回缓存。
	env := f.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "SNOS-052",
		ProviderChain: []string{"javbus", "javdb"},
		CachePolicy:   protocol.CacheReadWrite,
	})
	if env.Status != protocol.StatusOK || env.Payload.Metadata.ProviderUsed != "javdb" {
		t.Fatalf("期望降级到 javdb 成功，实际 %#v", env)
	}

	// 2. 残缺 JSON 缓存（空 Title）不应误命中，应自动回退使用同目录 HTML 快照离线解析并在 read_write 下修复写回 JSON！
	prevCalls := netCalls
	if err := cachestore.New(root, false).WriteJSON("javdb", "SNOS-052", []byte(`{"code":"SNOS-052","title":""}`)); err != nil {
		t.Fatal(err)
	}
	envRepaired := f.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "SNOS-052",
		ProviderChain: []string{"javbus", "javdb"},
		CachePolicy:   protocol.CacheReadWrite,
	})
	if envRepaired.Status != protocol.StatusOK || envRepaired.Payload.Metadata.Title == "" || netCalls != prevCalls {
		t.Fatalf("残缺 JSON 应回退 HTML 离线解析且零网络请求: calls=%d->%d env=%#v", prevCalls, netCalls, envRepaired)
	}
	repairedJSON, ok, _ := cachestore.New(root, true).ReadJSON("javdb", "SNOS-052")
	if !ok || !strings.Contains(string(repairedJSON), "東実果") {
		t.Fatalf("read_write 下应已修复写回完整 JSON 缓存: %q", string(repairedJSON))
	}

	// 3. 预取消 ctx 即使命中已缓存 CODE 也必须立即返回 ErrFetchFailed，不读/写缓存也不发网络请求。
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	envCanceled := f.Fetch(canceledCtx, protocol.MetadataRequest{
		Code:          "SNOS-052",
		ProviderChain: []string{"javbus", "javdb"},
		CachePolicy:   protocol.CacheReadWrite,
	})
	if envCanceled.Status != protocol.StatusFailed || envCanceled.Diagnostic.Code != protocol.ErrFetchFailed || netCalls != prevCalls {
		t.Fatalf("已取消 ctx 不应命中缓存或发网络请求: calls=%d->%d env=%#v", prevCalls, netCalls, envCanceled)
	}

	// 4. 非法 JavDBBaseURL（含认证凭据或查询参数）在 New 阶段即被拦截。
	for _, bad := range []string{"ftp://example.com", "https://", "not-a-url", "https://alice:secret@mirror.example.com", "https://mirror.example.com?a=1"} {
		if _, err := New(Config{WorkspaceRoot: root, JavDBBaseURL: bad}); err == nil {
			t.Errorf("非法 JavDBBaseURL %q 应当在 New 报错", bad)
		}
	}
}

func TestJavDBDetailRedirectAndEmpty200Body(t *testing.T) {
	detailHTML, err := os.ReadFile(filepath.Join("testdata", "javdb", "SNOS-052.html"))
	if err != nil {
		t.Fatal(err)
	}
	searchHTML := []byte(`<div class="movie-list"><div class="item"><a class="box" href="/v/old-slug"><div class="video-title"><strong>SNOS-052</strong></div></a></div></div>`)

	var returnEmpty bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(searchHTML)
		case "/v/old-slug":
			http.Redirect(w, r, "/v/canonical-slug", http.StatusFound)
		case "/v/canonical-slug":
			w.WriteHeader(http.StatusOK)
			if !returnEmpty {
				_, _ = w.Write(detailHTML)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	f, err := New(Config{
		WorkspaceRoot: t.TempDir(),
		JavDBBaseURL:  srv.URL,
		HTTPClient:    srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 重定向后 Website 必须记录最终落点 URL。
	env := f.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "SNOS-052",
		ProviderChain: []string{"javdb"},
		CachePolicy:   protocol.CacheReadOnly,
	})
	if env.Status != protocol.StatusOK || env.Payload.Metadata.Website != srv.URL+"/v/canonical-slug" {
		t.Fatalf("JavDB 详情重定向后 Website 应为最终 URL，实际 %#v", env)
	}

	// 200 空响应体必须在 fetch 阶段失败（与 javbus 对齐）。
	returnEmpty = true
	envEmpty := f.Fetch(context.Background(), protocol.MetadataRequest{
		Code:          "SNOS-052",
		ProviderChain: []string{"javdb"},
		CachePolicy:   protocol.CacheReadOnly,
	})
	if envEmpty.Status != protocol.StatusFailed || envEmpty.Diagnostic.Code != protocol.ErrFetchFailed {
		t.Fatalf("JavDB 200 空响应体期望 ErrFetchFailed，实际 %#v", envEmpty)
	}
}
