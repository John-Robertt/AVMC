package httpx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewClientProxyAndKeepAlivePolicy(t *testing.T) {
	// 1. 直连客户端允许 keep-alive，且不读系统环境变量代理。
	direct, err := NewClient("")
	if err != nil {
		t.Fatalf("NewClient 直连失败: %v", err)
	}
	trDirect := direct.Transport.(*transport)
	baseDirect := trDirect.base.(*http.Transport)
	if trDirect.disableKeepAlives || baseDirect.DisableKeepAlives || baseDirect.Proxy != nil {
		t.Fatalf("直连配置异常: disable=%v hasProxy=%v", baseDirect.DisableKeepAlives, baseDirect.Proxy != nil)
	}

	// 2. 代理模式必须禁用 keep-alive 与 HTTP/2 多路复用，避免并发共享同一代理隧道。
	proxied, err := NewClient("http://user:pass@127.0.0.1:8080")
	if err != nil {
		t.Fatalf("NewClient 代理模式失败: %v", err)
	}
	trProxied := proxied.Transport.(*transport)
	baseProxied := trProxied.base.(*http.Transport)
	if !trProxied.disableKeepAlives || !baseProxied.DisableKeepAlives || baseProxied.Proxy == nil {
		t.Fatalf("代理模式必须开启 Proxy 与 DisableKeepAlives")
	}
	if baseProxied.ForceAttemptHTTP2 || baseProxied.TLSNextProto == nil {
		t.Fatalf("代理模式必须禁用 HTTP/2 多路复用以保证逐请求换连接")
	}
	if baseProxied.TLSClientConfig == nil || slices.Contains(baseProxied.TLSClientConfig.NextProtos, "h2") {
		t.Fatalf("代理模式 ALPN 不可通告 h2，否则对端会返回 HTTP/2 SETTINGS 帧破坏 HTTP/1.1 传输: %#v", baseProxied.TLSClientConfig)
	}

	// 2b. 回归验证：经 CONNECT 代理访问启用 HTTP/2 的 TLS 服务端时，必须干净协商为 HTTP/1.1，绝不出现 HTTP/2 帧错配。
	h2Target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.Proto))
	}))
	h2Target.EnableHTTP2 = true
	h2Target.StartTLS()
	defer h2Target.Close()

	connectProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT supported", http.StatusMethodNotAllowed)
			return
		}
		dst, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = dst.Close()
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		clientConn, _, err := hj.Hijack()
		if err != nil {
			_ = dst.Close()
			return
		}
		_, _ = io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() {
			defer dst.Close()
			defer clientConn.Close()
			_, _ = io.Copy(dst, clientConn)
		}()
		go func() {
			defer clientConn.Close()
			defer dst.Close()
			_, _ = io.Copy(clientConn, dst)
		}()
	}))
	defer connectProxy.Close()

	proxyClient, err := NewClient(connectProxy.URL)
	if err != nil {
		t.Fatalf("NewClient(connectProxy) 失败: %v", err)
	}
	proxyBase := proxyClient.Transport.(*transport).base.(*http.Transport)
	proxyBase.TLSClientConfig.RootCAs = h2Target.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	resp, err := proxyClient.Get(h2Target.URL)
	if err != nil {
		t.Fatalf("代理访问 HTTP/2 TLS 服务端失败（疑似 ALPN 错配）: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Proto != "HTTP/1.1" || string(body) != "HTTP/1.1" {
		t.Fatalf("期望代理协商 HTTP/1.1 返回 200，实际 status=%d proto=%q body=%q", resp.StatusCode, resp.Proto, string(body))
	}

	// 3. 非法代理报错不可泄漏明文密码，并拦截空主机名。
	_, err = NewClient("socks5://alice:supersecret@127.0.0.1:1080")
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("非法协议应报错且不可泄漏密码: %v", err)
	}
	_, err = NewClient("http://alice:supersecret@:8080")
	if err == nil || strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("空主机名应报错且不可泄漏密码: %v", err)
	}
	_, err = NewClient("http://alice:p@ssword@127.0.0.1:badport")
	if err == nil || strings.Contains(err.Error(), "ssword") {
		t.Fatalf("密码含 @ 解析失败时不可泄漏后半段密码: %v", err)
	}
	_, err = NewClient("alice:secretpwd@127.0.0.1:8080")
	if err == nil || strings.Contains(err.Error(), "secretpwd") {
		t.Fatalf("缺少 scheme 时不可泄漏密码: %v", err)
	}
	for _, raw := range []string{
		"http://user:ab/cd@127.0.0.1:8080",
		"http://user:1234?s3cr3t@127.0.0.1:8080",
		"http://user:1234#s3cr3t@127.0.0.1:8080",
	} {
		_, err = NewClient(raw)
		if err == nil || strings.Contains(err.Error(), "cd@") || strings.Contains(err.Error(), "s3cr3t") {
			t.Fatalf("密码含 /?#/ 时应拦截且不可泄漏明文 (%q): %v", raw, err)
		}
	}
}

func TestTransportRetryBackoffAndStatusClassification(t *testing.T) {
	var attempts atomic.Int32
	var slept []time.Duration

	tr := &transport{
		retryMax:          2,
		backoffBase:       10 * time.Millisecond,
		disableKeepAlives: true,
		sleepFunc: func(ctx context.Context, d time.Duration) error {
			slept = append(slept, d)
			return nil
		},
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("User-Agent") == "" {
				t.Errorf("未自动填充随机 User-Agent")
			}
			if !r.Close {
				t.Errorf("代理模式应设置 Request.Close=true")
			}
			n := attempts.Add(1)
			if n == 1 {
				return nil, errors.New("temporary dial reset")
			}
			if n == 2 {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Body:       io.NopCloser(strings.NewReader("rate limit")),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	// 同时验证 req.Header == nil 不触发 panic 且支持 http.NoBody。
	u, _ := url.Parse("https://example.com/item")
	req := &http.Request{Method: http.MethodGet, URL: u, Body: http.NoBody}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("期望重试后成功，实际失败: %v", err)
	}
	defer resp.Body.Close()
	if attempts.Load() != 3 || len(slept) != 2 {
		t.Fatalf("期望 3 次尝试与 2 次退避，实际 attempts=%d slept=%v", attempts.Load(), slept)
	}
	if req.Header != nil {
		t.Fatalf("RoundTrip 不应污染原请求 Header")
	}

	// 耗尽重试后仍为 503 时应返回最终响应而非 nil。
	var exhaustCalls atomic.Int32
	trExhaust := &transport{
		retryMax: 2,
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			exhaustCalls.Add(1)
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: nil}, nil
		}),
	}
	req2, _ := http.NewRequest(http.MethodHead, "https://example.com/h", nil)
	resp2, err := trExhaust.RoundTrip(req2)
	if err != nil || resp2 == nil || resp2.StatusCode != http.StatusServiceUnavailable || exhaustCalls.Load() != 3 {
		t.Fatalf("耗尽重试应返回最后 503 响应: calls=%d resp=%v err=%v", exhaustCalls.Load(), resp2, err)
	}
}

func TestTransportRedirectAndCustomUAWithHTTPTest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "custom-agent/1.0" {
			t.Errorf("自定义 UA 被覆盖: %q", r.Header.Get("User-Agent"))
		}
		w.Header().Set("Location", "/doc/driver-verify")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("<html>detail-body</html>"))
	}))
	defer srv.Close()

	c, err := NewClient("")
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 javbus 浅拷贝 Client 禁用自动重定向并直读 302 正文。
	c2 := *c
	c2.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/CAWD-895", nil)
	req.Header.Set("User-Agent", "custom-agent/1.0")
	resp, err := c2.Do(req)
	if err != nil {
		t.Fatalf("302 请求失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("期望 302，实际 %d", resp.StatusCode)
	}
	body, err := ReadAllBounded(resp.Body, MaxHTMLBytes)
	if err != nil || string(body) != "<html>detail-body</html>" {
		t.Fatalf("302 正文读取异常: got=%q err=%v", string(body), err)
	}
}

func TestTransportDoesNotRetry403OrPOSTOrCanceledContext(t *testing.T) {
	var calls403 atomic.Int32
	tr403 := &transport{
		retryMax: 2,
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls403.Add(1)
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("blocked"))}, nil
		}),
	}
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	resp, err := tr403.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusForbidden || calls403.Load() != 1 {
		t.Fatalf("HTTP 403 应立即返回不重试: calls=%d err=%v", calls403.Load(), err)
	}
	_ = resp.Body.Close()

	var callsPost atomic.Int32
	trPost := &transport{
		retryMax: 2,
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			callsPost.Add(1)
			return nil, errors.New("net err")
		}),
	}
	postReq, _ := http.NewRequest(http.MethodPost, "https://example.com", strings.NewReader("body"))
	if _, err := trPost.RoundTrip(postReq); err == nil || callsPost.Load() != 1 {
		t.Fatalf("POST 请求不应重试: calls=%d err=%v", callsPost.Load(), err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	trWaitCancel := &transport{
		retryMax:    2,
		backoffBase: time.Hour,
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			go cancel()
			return nil, errors.New("transient err")
		}),
	}
	cReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
	if _, err := trWaitCancel.RoundTrip(cReq); !errors.Is(err, context.Canceled) {
		t.Fatalf("退避等待被取消期望 context.Canceled，实际 %v", err)
	}
}

func TestWaitBackoffOverflowAnd1nsBounds(t *testing.T) {
	var gotDelay time.Duration
	tr := &transport{
		backoffBase: 200 * time.Millisecond,
		sleepFunc: func(ctx context.Context, d time.Duration) error {
			gotDelay = d
			return nil
		},
	}
	// 大 attempt 值不得发生移位溢出或 panic，且受 maxBackoff 封顶。
	if err := tr.waitBackoff(context.Background(), 100); err != nil {
		t.Fatalf("大 attempt 不应失败: %v", err)
	}
	if gotDelay < maxBackoff/2 || gotDelay > maxBackoff {
		t.Fatalf("期望在 [%v, %v]，实际 %v", maxBackoff/2, maxBackoff, gotDelay)
	}

	// 1ns 退避不得退化为 0。
	tr1ns := &transport{
		backoffBase: time.Nanosecond,
		sleepFunc: func(ctx context.Context, d time.Duration) error {
			gotDelay = d
			return nil
		},
	}
	if err := tr1ns.waitBackoff(context.Background(), 1); err != nil || gotDelay != time.Nanosecond {
		t.Fatalf("1ns 退避期望 1ns，实际 (%v, %v)", gotDelay, err)
	}
}

func TestReadAllBoundedEdgeCases(t *testing.T) {
	if _, err := ReadAllBounded(nil, 10); err == nil {
		t.Fatalf("nil reader 应当报错")
	}
	if _, err := ReadAllBounded(bytes.NewReader(nil), 0); err == nil {
		t.Fatalf("maxBytes<=0 应当报错")
	}

	got, err := ReadAllBounded(bytes.NewReader([]byte("hello")), 5)
	if err != nil || string(got) != "hello" {
		t.Fatalf("边界相等应读取成功: got=%q err=%v", string(got), err)
	}
	if _, err := ReadAllBounded(bytes.NewReader([]byte("hello!")), 5); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("超出上限期望 ErrBodyTooLarge，实际 %v", err)
	}

	// math.MaxInt64 不得溢出回绕丢失数据。
	maxGot, err := ReadAllBounded(bytes.NewReader([]byte("ok")), math.MaxInt64)
	if err != nil || string(maxGot) != "ok" {
		t.Fatalf("math.MaxInt64 边界异常: got=%q err=%v", string(maxGot), err)
	}
}
