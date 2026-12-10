package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/cachestore"
	"github.com/John-Robertt/AVMC/internal/support/httpx"
)

// Config 是 metadata 模块初始化所需的独立命名空间配置。
type Config struct {
	WorkspaceRoot string
	ProxyURL      string
	JavDBBaseURL  string
	// HTTPClient 仅供单元测试注入本地模拟传输；生产路径留空由模块通过 support/httpx 创建。
	HTTPClient *http.Client
}

type siteAdapter interface {
	DefaultPageURL(code string) string
	Fetch(ctx context.Context, code string, c *http.Client) (html []byte, pageURL string, err error)
	Parse(code string, doc *goquery.Document, pageURL string) (protocol.WorkMetadata, error)
}

type httpStatusError int

func (code httpStatusError) Error() string {
	return fmt.Sprintf("HTTP %d", int(code))
}

var errDriverVerify = errors.New("driver-verify")

// Fetcher 封装本地快照缓存、多站点按序降级抓取与 HTML 解析，对外暴露单一的纯数据 Fetch 接口。
type Fetcher struct {
	root   string
	client *http.Client
	sites  map[string]siteAdapter
}

// New 根据模块配置初始化 metadata 供给器。
func New(cfg Config) (*Fetcher, error) {
	javdbBaseURL, err := validateOptionalHTTPBaseURL(cfg.JavDBBaseURL)
	if err != nil {
		return nil, err
	}
	c := cfg.HTTPClient
	if c == nil {
		c, err = httpx.NewClient(cfg.ProxyURL)
		if err != nil {
			return nil, err
		}
	}
	root := strings.TrimSpace(cfg.WorkspaceRoot)
	if root != "" {
		root = filepath.Clean(root)
	}
	return &Fetcher{
		root:   root,
		client: c,
		sites: map[string]siteAdapter{
			"javbus": javbusSite{},
			"javdb":  javdbSite{baseURL: javdbBaseURL},
		},
	}, nil
}

func validateOptionalHTTPBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "@") {
		return "", errors.New("非法的 javdb_base_url（要求不含查询/锚点的完整 http/https 主机地址）")
	}
	if u.User != nil {
		return "", errors.New("javdb_base_url 不支持携带认证凭据，请改用 proxy.url 配置代理认证")
	}
	return strings.TrimRight(raw, "/"), nil
}

// Fetch 按请求指定的站点链与缓存读写权限获取作品元数据：
// 1. 先按 provider_chain 顺序检索有效本地快照缓存（优先 JSON，缺失或损坏时尝试从本地 HTML 离线解析）；
// 2. 缓存均未命中时按 provider_chain 顺序联网抓取解析，并在 read_write 权限下写回缓存；
// 3. 全部失败时通过 FailWithPayload 带回已尝试的完整站点链路。
func (f *Fetcher) Fetch(ctx context.Context, req protocol.MetadataRequest) protocol.Envelope[protocol.MetadataResult] {
	code, ok := protocol.ParseCode(req.Code)
	if !ok {
		return protocol.Fail[protocol.MetadataResult](protocol.Diagnostic{
			Code:    protocol.ErrFetchFailed,
			Message: fmt.Sprintf("非法作品编号：%q", req.Code),
		})
	}
	chain := normalizeChain(req.ProviderChain)
	if len(chain) == 0 {
		return protocol.Fail[protocol.MetadataResult](protocol.Diagnostic{
			Code:    protocol.ErrFetchFailed,
			Message: "provider_chain 不能为空",
		})
	}
	if ctx.Err() != nil {
		return protocol.FailWithPayload(
			protocol.Diagnostic{
				Code:     protocol.ErrFetchFailed,
				Message:  humanizeFetchError(chain[0], ctx.Err()),
				Canceled: true,
			},
			protocol.MetadataResult{Attempts: []protocol.ProviderAttempt{}},
		)
	}

	readOnly := req.CachePolicy != protocol.CacheReadWrite
	store := cachestore.New(f.root, readOnly)

	// 第一步：按站点链对称检索本地快照缓存（优先 JSON，其次本地 HTML 单次 DOM 离线解析）。
	if f.root != "" {
		if meta, providerUsed, hit := f.lookupCache(store, chain, code, !readOnly); hit {
			return protocol.OK(protocol.MetadataResult{
				Metadata: &meta,
				Attempts: []protocol.ProviderAttempt{{
					Provider: providerUsed,
					Stage:    protocol.AttemptStageOK,
				}},
			})
		}
	}

	// 第二步：按站点链顺序联网抓取与解析。
	attempts := make([]protocol.ProviderAttempt, 0, len(chain))
	var (
		lastCode protocol.ErrorCode
		lastMsg  string
		canceled bool
	)

	for i, name := range chain {
		if ctx.Err() != nil {
			lastCode = protocol.ErrFetchFailed
			lastMsg = humanizeFetchError(name, ctx.Err())
			canceled = true
			break
		}
		site, exists := f.sites[name]
		if !exists {
			msg := fmt.Sprintf("未注册的站点：%q", name)
			attempts = append(attempts, protocol.ProviderAttempt{
				Provider:  name,
				Stage:     protocol.AttemptStageFetch,
				ErrorCode: protocol.ErrFetchFailed,
				ErrorMsg:  msg,
			})
			lastCode = protocol.ErrFetchFailed
			lastMsg = msg
			continue
		}

		html, pageURL, ferr := site.Fetch(ctx, code, f.client)
		if ferr != nil {
			msg := humanizeFetchError(name, ferr)
			attempts = append(attempts, protocol.ProviderAttempt{
				Provider:  name,
				Stage:     protocol.AttemptStageFetch,
				ErrorCode: protocol.ErrFetchFailed,
				ErrorMsg:  msg,
			})
			lastCode = protocol.ErrFetchFailed
			lastMsg = name + " " + msg
			// 仅当错误本身由调用方 ctx 取消/截止引起，或后续尚有备选站点被 ctx 截断时，才标记为 Canceled。
			if isContextCancelError(ctx, ferr) || (ctx.Err() != nil && i < len(chain)-1) {
				canceled = true
				break
			}
			continue
		}

		meta, perr := parseSiteHTML(site, name, code, html, pageURL)
		if perr != nil {
			msg := humanizeParseError(perr)
			attempts = append(attempts, protocol.ProviderAttempt{
				Provider:  name,
				Stage:     protocol.AttemptStageParse,
				ErrorCode: protocol.ErrParseFailed,
				ErrorMsg:  msg,
			})
			lastCode = protocol.ErrParseFailed
			lastMsg = name + " " + msg
			if ctx.Err() != nil && i < len(chain)-1 {
				canceled = true
				break
			}
			continue
		}

		if !readOnly && f.root != "" {
			_ = store.WriteHTML(name, code, html)
			if b, merr := json.Marshal(meta); merr == nil {
				_ = store.WriteJSON(name, code, b)
			}
		}

		attempts = append(attempts, protocol.ProviderAttempt{
			Provider: name,
			Stage:    protocol.AttemptStageOK,
		})
		return protocol.OK(protocol.MetadataResult{
			Metadata: &meta,
			Attempts: attempts,
		})
	}

	return protocol.FailWithPayload(
		protocol.Diagnostic{Code: lastCode, Message: lastMsg, Canceled: canceled},
		protocol.MetadataResult{Attempts: attempts},
	)
}

func isContextCancelError(ctx context.Context, err error) bool {
	if ctx.Err() == nil || err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (f *Fetcher) lookupCache(store cachestore.Store, chain []string, code string, allowWrite bool) (protocol.WorkMetadata, string, bool) {
	for _, name := range chain {
		// 1. 优先命中已解析 JSON 缓存（校验核心必填字段 Code 与 Title 避免残缺缓存阻断兜底）。
		if b, ok, err := store.ReadJSON(name, code); err == nil && ok {
			var meta protocol.WorkMetadata
			if json.Unmarshal(b, &meta) == nil && meta.Code == code && strings.TrimSpace(meta.Title) != "" {
				meta.ProviderUsed = name
				return meta, name, true
			}
		}

		// 2. JSON 缺失或损坏时，尝试使用本地 HTML 快照单次解析离线重建。
		site, exists := f.sites[name]
		if !exists {
			continue
		}
		if html, ok, err := store.ReadHTML(name, code); err == nil && ok && len(html) > 0 {
			if meta, perr := parseSiteHTML(site, name, code, html, ""); perr == nil {
				if allowWrite {
					if b, merr := json.Marshal(meta); merr == nil {
						_ = store.WriteJSON(name, code, b)
					}
				}
				return meta, name, true
			}
		}
	}
	return protocol.WorkMetadata{}, "", false
}

// parseSiteHTML 统一完成非空校验、单次 goquery DOM 构建、canonical URL 回退与 ProviderUsed 填充。
func parseSiteHTML(site siteAdapter, name, code string, html []byte, pageURL string) (protocol.WorkMetadata, error) {
	if len(html) == 0 {
		return protocol.WorkMetadata{}, errors.New("html 为空")
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(html))
	if err != nil {
		return protocol.WorkMetadata{}, err
	}
	pageURL = stripURLUser(pageURL)
	if pageURL == "" {
		if href, ok := doc.Find("link[rel='canonical']").First().Attr("href"); ok {
			pageURL = stripURLUser(href)
		}
		if pageURL == "" {
			pageURL = stripURLUser(site.DefaultPageURL(code))
		}
	}
	meta, err := site.Parse(code, doc, pageURL)
	if err != nil {
		return protocol.WorkMetadata{}, err
	}
	meta.ProviderUsed = name
	meta.Website = stripURLUser(meta.Website)
	meta.CoverURL = stripURLUser(meta.CoverURL)
	if meta.Fanart != nil {
		meta.Fanart.URL = stripURLUser(meta.Fanart.URL)
		if ref, ok := meta.Fanart.Headers["Referer"]; ok {
			meta.Fanart.Headers["Referer"] = stripURLUser(ref)
		}
	}
	return meta, nil
}

func normalizeChain(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		p := strings.ToLower(strings.TrimSpace(s))
		if p == "" {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func humanizeFetchError(providerName string, err error) string {
	if errors.Is(err, context.Canceled) {
		return "抓取已取消。"
	}
	if errors.Is(err, errDriverVerify) {
		return "被站点引导到验证页（driver-verify）。当前不支持绕过；建议配置 proxy.url 代理池或改用另一 provider。"
	}
	var hs httpStatusError
	if errors.As(err, &hs) {
		switch int(hs) {
		case 403, 429:
			return fmt.Sprintf("返回 HTTP %d（可能触发反爬/限流）。建议降低并发或配置 proxy.url。", int(hs))
		case 404:
			return "返回 HTTP 404（可能该 CODE 不存在/已下架）。"
		default:
			return fmt.Sprintf("返回 HTTP %d。", int(hs))
		}
	}
	low := strings.ToLower(err.Error())
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(low, "timeout") {
		return "抓取超时。建议检查网络/代理，或降低并发后重试。"
	}
	if strings.Contains(low, "tls") || strings.Contains(low, "handshake") || strings.Contains(low, "ssl") {
		if providerName == "javdb" {
			return "连接失败（TLS/SSL 握手异常或域名不可达）。可在 avmc.json 设置 javdb_base_url 指向可用域名，或配置 proxy.url。"
		}
		return "连接失败（TLS/SSL）。建议配置 proxy.url 或稍后重试。"
	}
	return fmt.Sprintf("抓取失败：%v", err)
}

func humanizeParseError(err error) string {
	return fmt.Sprintf("解析失败（站点结构可能变化或返回了非详情页内容）：%v", err)
}
