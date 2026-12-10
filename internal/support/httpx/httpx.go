package httpx

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultTimeout       = 20 * time.Second
	defaultRetryMax      = 2
	defaultBackoffBase   = 200 * time.Millisecond
	maxBackoff           = 30 * time.Second
	drainDiscardMaxBytes = 64 << 10 // 丢弃可重试错误响应体时的最大排空上限（64KB）

	// MaxHTMLBytes 与 MaxImageBytes 分别是网页抓取与图片下载的默认有界读取上限，防止异常响应耗尽内存。
	MaxHTMLBytes  int64 = 4 << 20  // 4 MiB
	MaxImageBytes int64 = 32 << 20 // 32 MiB
)

// ErrBodyTooLarge 表示响应体字节数超出了允许的安全上限。
var ErrBodyTooLarge = errors.New("httpx: response body exceeds size limit")

var defaultUAs = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 13_6) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.3 Safari/605.1.15",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36",
}

// transport 将代理短连接保险、无锁随机 UA 与带抖动指数退避重试封装在底层 RoundTripper 之上。
type transport struct {
	base              http.RoundTripper
	retryMax          int
	backoffBase       time.Duration
	disableKeepAlives bool
	sleepFunc         func(ctx context.Context, d time.Duration) error
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, errors.New("httpx: nil request")
	}
	if t.base == nil {
		return nil, errors.New("httpx: nil base transport")
	}

	canRetry := (req.Method == http.MethodGet || req.Method == http.MethodHead) &&
		(req.Body == nil || req.Body == http.NoBody)
	maxRetries := t.retryMax
	if maxRetries < 0 || !canRetry {
		maxRetries = 0
	}

	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			if err := t.waitBackoff(req.Context(), attempt); err != nil {
				return nil, err
			}
		}

		r := req.Clone(req.Context())
		if r.Header == nil {
			r.Header = make(http.Header)
		}
		if r.Header.Get("User-Agent") == "" {
			r.Header.Set("User-Agent", defaultUAs[rand.IntN(len(defaultUAs))])
		}
		if t.disableKeepAlives {
			r.Close = true
		}

		resp, err := t.base.RoundTrip(r)
		if err != nil {
			lastErr = err
			if req.Context().Err() != nil {
				return nil, lastErr
			}
			continue
		}

		if attempt < maxRetries && isRetryableStatus(resp.StatusCode) {
			if resp.Body != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainDiscardMaxBytes))
				_ = resp.Body.Close()
			}
			continue
		}
		return resp, nil
	}
	return nil, lastErr
}

func (t *transport) waitBackoff(ctx context.Context, attempt int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.backoffBase <= 0 || attempt <= 0 {
		return nil
	}
	delay := t.backoffBase
	for i := 1; i < attempt; i++ {
		if delay >= maxBackoff/2 {
			delay = maxBackoff
			break
		}
		delay *= 2
	}
	if delay > maxBackoff {
		delay = maxBackoff
	}

	// 加入 [50%, 100%] 抖动，避免高并发 worker 在超时后同时齐步重试。
	jittered := delay
	if delay > 1 {
		half := delay / 2
		jittered = half + time.Duration(rand.Int64N(int64(delay-half)+1))
	}
	if t.sleepFunc != nil {
		return t.sleepFunc(ctx, jittered)
	}
	timer := time.NewTimer(jittered)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// NewClient 构造统一传输策略的 HTTP 客户端：
// - proxyURL 为空：直连，保留连接复用与默认拨号超时；
// - proxyURL 非空：校验 http/https 地址，走该代理、强制 HTTP/1.1 短连接（禁用 HTTP/2 多路复用与 keep-alive，并锁定 ALPN 为 http/1.1），
//   保证并发请求下每次请求建立新代理隧道触发 IP 轮换。
func NewClient(proxyURL string) (*http.Client, error) {
	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	// 显式构造干净的 Transport（不克隆 http.DefaultTransport），避免 Clone 触发 onceSetNextProtoDefaults
	// 在 TLSClientConfig.NextProtos 中残留 "h2" 导致禁用 TLSNextProto 后出现 ALPN 协商 HTTP/2 帧错配。
	base := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}

	disableKeepAlives := false
	p := strings.TrimSpace(proxyURL)
	if p != "" {
		u, err := parseProxyURL(p)
		if err != nil {
			return nil, err
		}
		base.Proxy = http.ProxyURL(u)
		base.DisableKeepAlives = true
		base.ForceAttemptHTTP2 = false
		base.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
		base.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
		disableKeepAlives = true
	}

	return &http.Client{
		Transport: &transport{
			base:              base,
			retryMax:          defaultRetryMax,
			backoffBase:       defaultBackoffBase,
			disableKeepAlives: disableKeepAlives,
		},
		Timeout: defaultTimeout,
	}, nil
}

func parseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "@") {
		return nil, fmt.Errorf("无效 proxy.url：%q", redactRawURL(raw, u))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("proxy.url 仅支持 http/https：%q", u.Redacted())
	}
	return u, nil
}

func redactRawURL(raw string, parsed *url.URL) string {
	if parsed != nil && parsed.Host != "" && !strings.ContainsAny(parsed.Path+parsed.RawQuery+parsed.Fragment, "@") {
		return parsed.Redacted()
	}
	// 不按 /?# 提前截断，直接定位最末个 @ 脱敏，覆盖密码含 @、/、?、# 或缺少 scheme 的场景。
	prefix := ""
	rest := raw
	if schemeIdx := strings.Index(raw, "://"); schemeIdx >= 0 {
		prefix = raw[:schemeIdx+3]
		rest = raw[schemeIdx+3:]
	}
	if atIdx := strings.LastIndex(rest, "@"); atIdx >= 0 {
		return prefix + "***@" + rest[atIdx+1:]
	}
	return raw
}

// ReadAllBounded 在 maxBytes 上限内读取完整响应体；若超过上限则返回 ErrBodyTooLarge。
func ReadAllBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, errors.New("httpx: nil reader")
	}
	if maxBytes <= 0 {
		return nil, errors.New("httpx: maxBytes 必须大于 0")
	}
	if maxBytes == math.MaxInt64 {
		return io.ReadAll(r)
	}
	b, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%w (limit=%d bytes)", ErrBodyTooLarge, maxBytes)
	}
	return b, nil
}
