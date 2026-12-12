package research

import (
	"encoding/json"
	"slices"
	"strings"
)

type Lookup struct {
	Text        string
	URLs        []string
	Usable      bool
	Publication Publication
	Citations   []AnswerCitation
}

type AnswerCitation struct{ URL, Text string }

func LookupResult(name, content string) (o Lookup) {
	add := func(s string) {
		if s = SourceURL(s); s != "" && !slices.Contains(o.URLs, s) {
			o.URLs = append(o.URLs, s)
		}
	}
	switch name {
	case "read_source", "read_page", "search_web":
		var receipt struct {
			Result struct {
				Title, Text  string
				Publication  *Publication
				FinalURL     string `json:"final_url"`
				RequestedURL string `json:"requested_url"`
				Status       int    `json:"status_code"`
				Links        []struct{ URL string }
			}
			Error string
		}
		if json.Unmarshal([]byte(content), &receipt) != nil {
			return
		}
		p := receipt.Result
		if name == "search_web" {
			for _, link := range p.Links {
				add(link.URL)
			}
			o.Usable = receipt.Error == "" && len(o.URLs) > 0
			return
		}
		address := p.FinalURL
		if address == "" {
			address = p.RequestedURL
		}
		add(address)
		o.Text = p.Text
		o.Usable = receipt.Error == "" && (p.Status == 0 || p.Status >= 200 && p.Status < 300) &&
			strings.TrimSpace(o.Text) != "" && len(o.URLs) > 0
		if o.Usable {
			o.Publication = publicationOf(o.Text, strings.HasPrefix(strings.TrimSpace(o.Text), "<"))
			if p.Publication != nil {
				if p.Publication.Title != "" {
					o.Publication.Title = publicationTitle(p.Publication.Title)
				}
				if p.Publication.DateKind == "published" && publicationDate(p.Publication.Date) != "" {
					o.Publication.Date, o.Publication.DateKind = p.Publication.Date, "published"
				}
			}
			if p.Title != "" {
				o.Publication.Title = publicationTitle(p.Title)
			}
		}
	case "web_search":
		var result struct {
			Status string
			Action struct {
				URL     string
				Sources []struct{ URL string }
			}
			Citations []AnswerCitation
		}
		if json.Unmarshal([]byte(content), &result) != nil || result.Status != "completed" {
			return
		}
		add(result.Action.URL)
		for _, s := range result.Action.Sources {
			add(s.URL)
		}
		for _, s := range result.Citations {
			add(s.URL)
		}
		o.Citations = result.Citations
		o.Usable = len(o.URLs) > 0
	case "WebSearch", "WebFetch":
		o.Usable = strings.TrimSpace(content) != ""
		if name == "WebFetch" {
			o.Text = content
			o.Publication = publicationOf(content, strings.HasPrefix(strings.TrimSpace(content), "<"))
		}
	}
	return
}
