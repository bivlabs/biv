package research

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPublicationSurvivesMarkdownOnlyWhenRequested(t *testing.T) {
	const page = `<head><title>Coastal ice</title><meta itemprop="datePublished" content="2024-01-02T23:00:00-08:00"></head><p>Body</p>`
	for _, enabled := range []bool{true, false} {
		response := &http.Response{Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(page))}
		var result Result
		if err := readText(response, &result, Options{Publication: enabled}); err != nil {
			t.Fatal(err)
		}
		if result.Text != "Body" {
			t.Fatal(result.Text)
		}
		if !enabled {
			if result.Publication != nil {
				t.Fatal(result.Publication)
			}
		} else if p := result.Publication; p == nil || p.Title != "Coastal ice" || p.Date != "2024-01-02" || p.DateKind != "published" {
			t.Fatal(p)
		}
	}
}
