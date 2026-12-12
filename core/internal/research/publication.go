package research

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

type Publication struct {
	Title    string `json:"title,omitempty"`
	Date     string `json:"date,omitempty"`
	DateKind string `json:"date_kind"`
}

func publicationDate(s string) string {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.DateOnly, time.RFC3339, "2006/01/02", "January 2, 2006", "Jan 2, 2006"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format(time.DateOnly)
		}
	}
	return ""
}

func publicationOf(text string, markup bool) Publication {
	p := Publication{DateKind: "undated"}
	if markup {
		z := html.NewTokenizer(strings.NewReader(text))
		for {
			kind := z.Next()
			if kind == html.ErrorToken {
				break
			}
			if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
				continue
			}
			tag := z.Token()
			switch tag.Data {
			case "script":
				for _, attr := range tag.Attr {
					if attr.Key != "type" || !strings.EqualFold(attr.Val, "application/ld+json") || z.Next() != html.TextToken {
						continue
					}
					var article struct {
						Type                    string `json:"@type"`
						Headline, DatePublished string
					}
					if json.Unmarshal(z.Text(), &article) == nil {
						switch article.Type {
						case "Article", "NewsArticle", "BlogPosting", "ScholarlyArticle", "TechArticle", "WebPage":
							if p.Title == "" {
								p.Title = article.Headline
							}
							if p.Date == "" {
								p.Date = publicationDate(article.DatePublished)
							}
						}
					}
					break
				}
			case "title", "h1":
				if p.Title == "" && z.Next() == html.TextToken {
					p.Title = string(z.Text())
				}
			case "meta", "time":
				var key, value string
				for _, attr := range tag.Attr {
					switch attr.Key {
					case "name", "property", "itemprop":
						key = strings.ToLower(attr.Val)
					case "content", "datetime":
						value = attr.Val
					}
				}
				switch key {
				case "article:published_time", "datepublished", "citation_publication_date":
					if p.Date == "" {
						p.Date = publicationDate(value)
					}
				case "og:title", "citation_title":
					if p.Title == "" {
						p.Title = value
					}
				}
			}
		}
	} else {
		for line := range strings.SplitSeq(text, "\n") {
			line = strings.TrimSpace(line)
			if title, ok := strings.CutPrefix(line, "# "); ok && p.Title == "" {
				p.Title = title
			}
			key, value, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			switch strings.ToLower(key) {
			case "title":
				if p.Title == "" {
					p.Title = value
				}
			case "published", "publication date", "발행일":
				if p.Date == "" {
					p.Date = publicationDate(value)
				}
			}
		}
	}
	p.Title = publicationTitle(p.Title)
	if p.Date != "" {
		p.DateKind = "published"
	}
	return p
}

func publicationTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 1024 {
		return s[:runeStart(s, 1024)]
	}
	return s
}

func SourceURL(s string) string {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return ""
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = u.Host[:strings.LastIndexByte(u.Host, ':')]
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}
