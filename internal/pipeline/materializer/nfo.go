package materializer

import (
	"encoding/xml"
	"strings"

	"github.com/John-Robertt/AVMC/internal/protocol"
)

const (
	defaultCountry = "JP"
	defaultMPAA    = "R18+"
)

type nfoMovie struct {
	XMLName xml.Name `xml:"movie"`

	Title     string `xml:"title"`
	SortTitle string `xml:"sorttitle"`

	Studios  []string `xml:"studio,omitempty"`
	Director string   `xml:"director,omitempty"`

	Set *nfoSet `xml:"set,omitempty"`

	Premiered string `xml:"premiered,omitempty"`
	Year      int    `xml:"year,omitempty"`
	Runtime   int    `xml:"runtime,omitempty"`

	MPAA    string `xml:"mpaa,omitempty"`
	Country string `xml:"country,omitempty"`

	Thumbs []nfoThumb `xml:"thumb,omitempty"`
	Fanart *nfoFanart `xml:"fanart,omitempty"`

	Ratings *nfoRatings `xml:"ratings,omitempty"`

	Actors []nfoActor `xml:"actor,omitempty"`
	Tags   []string   `xml:"tag,omitempty"`
	Genres []string   `xml:"genre,omitempty"`

	UniqueIDs []nfoUniqueID `xml:"uniqueid,omitempty"`
}

type nfoSet struct {
	Name string `xml:"name"`
}

type nfoThumb struct {
	Aspect string `xml:"aspect,attr,omitempty"`
	URL    string `xml:",chardata"`
}

type nfoFanart struct {
	Thumbs []nfoThumb `xml:"thumb"`
}

type nfoRatings struct {
	Rating []nfoRatingEntry `xml:"rating"`
}

type nfoRatingEntry struct {
	Name    string  `xml:"name,attr"`
	Max     int     `xml:"max,attr"`
	Default bool    `xml:"default,attr,omitempty"`
	Value   float64 `xml:"value"`
	Votes   int     `xml:"votes"`
}

type nfoUniqueID struct {
	Type string `xml:"type,attr"`
	ID   string `xml:",chardata"`
}

type nfoActor struct {
	Name  string `xml:"name"`
	Role  string `xml:"role,omitempty"`
	Order int    `xml:"order"`
}

// encodeNFO 将标准化 WorkMetadata 编码为 Kodi/Jellyfin/Emby/Plex 可识别的 XML NFO 字节流。
func encodeNFO(meta protocol.WorkMetadata) ([]byte, error) {
	code := strings.TrimSpace(meta.Code)
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = code
	} else if code != "" && !strings.HasPrefix(title, code) {
		title = code + " " + title
	}

	actors := uniqueStrings(meta.Actors)
	tagSrc := make([]string, 0, len(meta.Tags)+len(actors))
	tagSrc = append(tagSrc, meta.Tags...)
	tagSrc = append(tagSrc, actors...)

	m := nfoMovie{
		Title:     title,
		SortTitle: code,
		Studios:   uniqueStrings([]string{meta.Studio, meta.Label}),
		Director:  strings.TrimSpace(meta.Director),
		Premiered: strings.TrimSpace(meta.ReleaseDate),
		Year:      meta.Year,
		Runtime:   meta.RuntimeMinutes,
		MPAA:      defaultMPAA,
		Country:   defaultCountry,
		Tags:      uniqueStrings(tagSrc),
		Genres:    uniqueStrings(meta.Genres),
	}

	if s := strings.TrimSpace(meta.Series); s != "" {
		m.Set = &nfoSet{Name: s}
	}
	if w := strings.TrimSpace(meta.Website); w != "" {
		m.UniqueIDs = append(m.UniqueIDs, nfoUniqueID{Type: "url", ID: w})
	}
	if c := strings.TrimSpace(meta.CoverURL); c != "" {
		m.Thumbs = append(m.Thumbs, nfoThumb{Aspect: "poster", URL: c})
	}
	if meta.Fanart != nil {
		if f := strings.TrimSpace(meta.Fanart.URL); f != "" {
			m.Fanart = &nfoFanart{Thumbs: []nfoThumb{{URL: f}}}
		}
	}
	if meta.Rating != nil && (meta.Rating.Value > 0 || meta.Rating.Votes > 0) {
		// 外部 Kodi/Jellyfin/Emby NFO 契约固定评分源名称为 "javdb"（当前唯一评分来源）且满分 5。
		m.Ratings = &nfoRatings{Rating: []nfoRatingEntry{{
			Name:    "javdb",
			Max:     5,
			Default: true,
			Value:   meta.Rating.Value,
			Votes:   meta.Rating.Votes,
		}}}
	}
	if len(actors) > 0 {
		m.Actors = make([]nfoActor, 0, len(actors))
		for i, a := range actors {
			m.Actors = append(m.Actors, nfoActor{Name: a, Role: a, Order: i})
		}
	}

	b, err := xml.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	const header = `<?xml version="1.0" encoding="UTF-8" standalone="yes" ?>` + "\n"
	return append([]byte(header), b...), nil
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
