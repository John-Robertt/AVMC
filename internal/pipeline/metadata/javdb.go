package metadata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/John-Robertt/AVMC/internal/protocol"
	"github.com/John-Robertt/AVMC/internal/support/httpx"
)

type javdbSite struct {
	baseURL string
}

func (s javdbSite) effectiveBaseURL() string {
	u := strings.TrimSpace(s.baseURL)
	if u == "" {
		return "https://javdb.com"
	}
	return strings.TrimRight(u, "/")
}

func (s javdbSite) DefaultPageURL(code string) string {
	return s.effectiveBaseURL() + "/v/" + url.PathEscape(code)
}

func (s javdbSite) Fetch(ctx context.Context, code string, c *http.Client) ([]byte, string, error) {
	if c == nil {
		return nil, "", errors.New("http client 不能为空")
	}
	base := s.effectiveBaseURL()
	searchURL := base + "/search?q=" + url.QueryEscape(code) + "&f=all"
	searchHTML, searchFinalURL, err := fetchSimpleHTML(ctx, c, searchURL)
	if err != nil {
		return nil, "", err
	}

	href, err := findJavDBDetailHref(searchHTML, code)
	if err != nil {
		return nil, "", err
	}

	pageURL := resolveURL(searchFinalURL, href)
	return fetchSimpleHTML(ctx, c, pageURL)
}

func (javdbSite) Parse(code string, doc *goquery.Document, pageURL string) (protocol.WorkMetadata, error) {
	info := doc.Find("nav.movie-panel-info").First()
	if info.Length() == 0 {
		return protocol.WorkMetadata{}, errors.New("未找到详情信息区（疑似返回了登录页/非详情页内容）")
	}

	var (
		pageCode string
		release  string
		runtimeM int
		director string
		studio   string
		label    string
		series   string
		actors   []string
		tags     []string
		ratingV  float64
		votes    int
	)

	info.Find(".panel-block").Each(func(_ int, s *goquery.Selection) {
		switch normHeader(s.Find("strong").First().Text()) {
		case "番號", "番号", "ID", "Code":
			if pageCode == "" {
				pageCode = strings.Join(strings.Fields(strings.ToUpper(s.Find("span.value").First().Text())), "")
			}
		case "日期", "Date":
			if release == "" {
				release = strings.TrimSpace(s.Find("span.value").First().Text())
			}
		case "時長", "时长", "Length", "Duration":
			if runtimeM == 0 {
				runtimeM = firstInt(s.Find("span.value").First().Text())
			}
		case "導演", "导演", "Director":
			if director == "" {
				director = strings.TrimSpace(s.Find("span.value a").First().Text())
			}
		case "片商", "Maker", "Studio", "Manufacturer":
			if studio == "" {
				studio = strings.TrimSpace(s.Find("span.value a").First().Text())
			}
		case "發行", "发行", "Publisher", "Label":
			if label == "" {
				label = strings.TrimSpace(s.Find("span.value a").First().Text())
			}
		case "系列", "Series":
			if series == "" {
				series = strings.TrimSpace(s.Find("span.value a").First().Text())
			}
		case "演員", "演员", "Actor", "Actors", "Actress", "Cast":
			actors = append(actors, parseJavDBActors(s)...)
		case "類別", "类别", "Tag", "Tags", "Genre", "Genres", "Category", "Categories":
			s.Find("span.value a").Each(func(_ int, a *goquery.Selection) {
				tags = append(tags, strings.TrimSpace(a.Text()))
			})
		case "評分", "评分", "Rating", "Score":
			if ratingV == 0 && votes == 0 {
				ratingV, votes = parseJavDBRatingText(s.Find("span.value").First().Text())
			}
		}
	})

	if pageCode == "" {
		return protocol.WorkMetadata{}, errors.New("未找到番號（疑似返回了登录页/非详情页内容）")
	}
	if !strings.EqualFold(pageCode, code) {
		return protocol.WorkMetadata{}, errors.New("番號不匹配（疑似搜索结果/详情页返回了其它影片）")
	}

	// 优先取隐藏的原标题（origin-title），缺失时回退显示标题（current-title）。
	title := normSpace(doc.Find("h2.title span.origin-title").First().Text())
	if title == "" {
		title = normSpace(doc.Find("h2.title strong.current-title").First().Text())
	}
	if title == "" {
		return protocol.WorkMetadata{}, errors.New("标题为空（疑似返回了登录页/非详情页内容）")
	}

	actors = normList(actors)
	tags = normList(tags)

	coverURL := ""
	if href, ok := doc.Find(".column-video-cover a[data-fancybox='gallery']").First().Attr("href"); ok {
		coverURL = resolveURL(pageURL, href)
	}
	if coverURL == "" {
		if src, ok := doc.Find(".column-video-cover img.video-cover").First().Attr("src"); ok {
			coverURL = resolveURL(pageURL, src)
		}
	}

	var rating *protocol.Rating
	if ratingV > 0 || votes > 0 {
		rating = &protocol.Rating{Value: ratingV, Votes: votes}
	}

	var fanart *protocol.RemoteResource
	if coverURL != "" {
		fanart = &protocol.RemoteResource{URL: coverURL}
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
		RuntimeMinutes: runtimeM,
		Rating:         rating,
		Actors:         actors,
		Genres:         tags,
		Tags:           tags,
		CoverURL:       coverURL,
		Fanart:         fanart,
	}, nil
}

func fetchSimpleHTML(ctx context.Context, c *http.Client, targetURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, targetURL, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, targetURL, err
	}
	defer resp.Body.Close()

	finalURL := stripURLUser(targetURL)
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = stripURLUser(resp.Request.URL.String())
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, finalURL, httpStatusError(resp.StatusCode)
	}
	b, err := httpx.ReadAllBounded(resp.Body, httpx.MaxHTMLBytes)
	if err != nil {
		return nil, finalURL, err
	}
	if len(b) == 0 {
		return nil, finalURL, errors.New("empty response body")
	}
	return b, finalURL, nil
}

func findJavDBDetailHref(searchHTML []byte, code string) (string, error) {
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(searchHTML))
	if err != nil {
		return "", err
	}
	want := strings.ToUpper(code)
	var (
		href string
		ok   bool
	)
	doc.Find("div.movie-list div.item a.box").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		got := strings.ToUpper(strings.TrimSpace(s.Find("div.video-title strong").First().Text()))
		if got != want {
			return true
		}
		href, ok = s.Attr("href")
		return false
	})
	if !ok || strings.TrimSpace(href) == "" {
		return "", fmt.Errorf("搜索结果中未找到匹配的详情页：%s", want)
	}
	return href, nil
}

func parseJavDBActors(s *goquery.Selection) []string {
	actors := make([]string, 0, 4)
	s.Find("span.value a").Each(func(_ int, a *goquery.Selection) {
		name := strings.TrimSpace(a.Text())
		if name == "" {
			return
		}
		if isMaleActorSymbol(a.NextFiltered("strong.symbol")) {
			return
		}
		actors = append(actors, name)
	})
	return actors
}

func isMaleActorSymbol(symbol *goquery.Selection) bool {
	if symbol == nil || symbol.Length() == 0 {
		return false
	}
	className, _ := symbol.Attr("class")
	className = strings.ToLower(className)
	text := strings.TrimSpace(symbol.Text())
	if strings.Contains(className, "female") || text == "♀" {
		return false
	}
	return strings.Contains(className, "male") || text == "♂"
}

var (
	reJavDBRatingValue = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*分`)
	reJavDBRatingVotes = regexp.MustCompile(`由\s*([0-9][0-9,\s，]*)\s*人`)
)

func parseJavDBRatingText(s string) (float64, int) {
	var rating float64
	var votes int
	if m := reJavDBRatingValue.FindStringSubmatch(s); len(m) == 2 {
		rating, _ = strconv.ParseFloat(m[1], 64)
	}
	if m := reJavDBRatingVotes.FindStringSubmatch(s); len(m) == 2 {
		voteText := strings.ReplaceAll(m[1], ",", "")
		voteText = strings.ReplaceAll(voteText, "，", "")
		voteText = strings.Join(strings.Fields(voteText), "")
		votes, _ = strconv.Atoi(voteText)
	}
	return rating, votes
}
