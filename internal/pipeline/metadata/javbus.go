package metadata

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/httpx"
)

type javbusSite struct{}

func (javbusSite) DefaultPageURL(code string) string {
	return "https://www.javbus.com/" + url.PathEscape(code)
}

func (s javbusSite) Fetch(ctx context.Context, code string, c *http.Client) ([]byte, string, error) {
	if c == nil {
		return nil, "", errors.New("http client 不能为空")
	}
	pageURL := s.DefaultPageURL(code)

	// JavBus 在未携带成年确认 cookie 时常返回 302 跳转至 /doc/driver-verify，
	// 但响应正文往往已包含完整详情页 HTML；仅拦截指向 driver-verify 的重定向以直读正文，其余合法跳转正常跟随。
	c2 := *c
	c2.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if strings.Contains(req.URL.Path, "/doc/driver-verify") {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, pageURL, err
	}
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := c2.Do(req)
	if err != nil {
		return nil, pageURL, err
	}
	defer resp.Body.Close()

	if resp.Request != nil && resp.Request.URL != nil {
		pageURL = stripURLUser(resp.Request.URL.String())
	}

	loc := strings.TrimSpace(resp.Header.Get("Location"))
	isDriverVerify3xx := resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.Contains(loc, "/doc/driver-verify")
	if !isDriverVerify3xx && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, pageURL, httpStatusError(resp.StatusCode)
	}

	b, err := httpx.ReadAllBounded(resp.Body, httpx.MaxHTMLBytes)
	if err != nil {
		return nil, pageURL, err
	}

	if isDriverVerify3xx {
		if len(bytes.TrimSpace(b)) == 0 || bytes.Contains(b, []byte(`id="ageVerify"`)) || bytes.Contains(b, []byte("/doc/driver-verify")) {
			return nil, pageURL, errDriverVerify
		}
		return b, pageURL, nil
	}
	if len(b) == 0 {
		return nil, pageURL, errors.New("empty response body")
	}
	return b, pageURL, nil
}

func (javbusSite) Parse(code string, doc *goquery.Document, pageURL string) (protocol.WorkMetadata, error) {
	var (
		id       string
		release  string
		runtimeS string
		director string
		studio   string
		label    string
		series   string
	)

	doc.Find("div.movie div.info p").Each(func(_ int, s *goquery.Selection) {
		rawHeader := normSpace(s.Find("span.header").First().Text())
		val := strings.TrimSpace(s.Find("a").First().Text())
		if val == "" {
			val = strings.TrimSpace(strings.TrimPrefix(normSpace(s.Text()), rawHeader))
		}
		switch normHeader(rawHeader) {
		case "識別碼", "识别码", "ID":
			if id == "" {
				id = val
			}
		case "發行日期", "发行日期", "Release Date", "発売日":
			if release == "" {
				release = val
			}
		case "長度", "长度", "Length", "時長", "时长", "Duration":
			if runtimeS == "" {
				runtimeS = val
			}
		case "導演", "导演", "Director":
			if director == "" {
				director = val
			}
		case "製作商", "制作商", "Studio", "Maker":
			if studio == "" {
				studio = val
			}
		case "發行商", "发行商", "Label", "Publisher":
			if label == "" {
				label = val
			}
		case "系列", "Series":
			if series == "" {
				series = val
			}
		}
	})

	if id == "" {
		return protocol.WorkMetadata{}, errors.New("未找到識別碼（疑似返回了验证页/非详情页内容）")
	}
	if !strings.EqualFold(id, code) {
		return protocol.WorkMetadata{}, errors.New("識別碼不匹配（疑似跳转/返回了其它页面）")
	}

	title := normSpace(doc.Find("h3").First().Text())
	if title == "" {
		return protocol.WorkMetadata{}, errors.New("标题为空（疑似返回了验证页/非详情页内容）")
	}
	if strings.HasPrefix(title, code) {
		title = strings.TrimSpace(strings.TrimPrefix(title, code))
	}

	actors := make([]string, 0, 8)
	doc.Find("div.star-name a").Each(func(_ int, s *goquery.Selection) {
		actors = append(actors, strings.TrimSpace(s.Text()))
	})
	actors = normList(actors)

	genres := parseJavBusKeywordTags(doc, code, studio, label, series)
	if len(genres) == 0 {
		doc.Find("a").Each(func(_ int, s *goquery.Selection) {
			href, _ := s.Attr("href")
			if strings.Contains(href, "/genre/") {
				genres = append(genres, strings.TrimSpace(s.Text()))
			}
		})
	}
	genres = normList(genres)

	coverURL := ""
	if href, ok := doc.Find("a.bigImage").First().Attr("href"); ok {
		coverURL = resolveURL(pageURL, href)
	}
	if coverURL == "" {
		if src, ok := doc.Find("div.screencap img").First().Attr("src"); ok {
			coverURL = resolveURL(pageURL, src)
		}
	}

	fanartURL := coverURL
	if fanartURL == "" {
		if href, ok := doc.Find("#sample-waterfall a.sample-box").First().Attr("href"); ok {
			fanartURL = resolveURL(pageURL, href)
		}
	}

	var fanart *protocol.RemoteResource
	if fanartURL != "" {
		fanart = &protocol.RemoteResource{
			URL: fanartURL,
			Headers: map[string]string{
				"Referer": pageURL,
				"Cookie":  "age=verified",
			},
		}
	}

	return protocol.WorkMetadata{
		Code:           code,
		Website:        pageURL,
		Title:          title,
		Director:       director,
		Studio:         studio,
		Label:          label,
		Series:         series,
		ReleaseDate:    release,
		Year:           yearFromRelease(release),
		RuntimeMinutes: firstInt(runtimeS),
		Actors:         actors,
		Genres:         genres,
		Tags:           genres,
		CoverURL:       coverURL,
		Fanart:         fanart,
	}, nil
}

func parseJavBusKeywordTags(doc *goquery.Document, code, studio, label, series string) []string {
	content, ok := doc.Find("meta[name='keywords']").First().Attr("content")
	if !ok {
		return nil
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	exclude := map[string]struct{}{}
	for _, s := range []string{studio, label, series} {
		if s != "" {
			exclude[s] = struct{}{}
		}
	}
	out := make([]string, 0, 16)
	for _, p := range strings.Split(content, ",") {
		s := strings.TrimSpace(p)
		if s == "" || strings.EqualFold(s, code) {
			continue
		}
		if _, skip := exclude[s]; skip {
			continue
		}
		out = append(out, s)
	}
	return out
}
