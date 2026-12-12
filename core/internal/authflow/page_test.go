package authflow

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/provider"
	"golang.org/x/net/html"
)

func TestSignInPages(t *testing.T) {
	for _, language := range []string{"en", "ko", ""} {
		wantLang := language
		if wantLang == "" {
			wantLang = "en"
		}
		for _, tc := range []struct {
			state  string
			status int
		}{
			{pageAccepted, 200}, {pageCancelled, 200}, {pageFailed, 200}, {pageInvalid, 400}, {pageInvalid, 409}, {pageUnsaved, 503},
		} {
			t.Run(language+"/"+tc.state+"/"+strconv.Itoa(tc.status), func(t *testing.T) {
				w := httptest.NewRecorder()
				writePage(w, tc.status, tc.state, language)
				page := w.Body.String()
				if got := pageState(t, w.Header(), page, wantLang); got != tc.state || w.Code != tc.status {
					t.Fatalf("got %d %q; want %d %q", w.Code, got, tc.status, tc.state)
				}
				file := filepath.Join("testdata", "signin-"+wantLang+"-"+tc.state+".golden.html")
				want, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if page != string(want) {
					t.Errorf("rendered page differs from %s", file)
				}
				assertSelfContained(t, page)
			})
		}
	}
}

func assertSelfContained(t *testing.T, page string) {
	t.Helper()
	if regexp.MustCompile(`(?i)@import\b|\burl\s*\(|https?:|//`).MatchString(page) {
		t.Fatal("page contains a URL or a CSS resource reference")
	}
	z := html.NewTokenizer(strings.NewReader(page))
	for {
		switch z.Next() {
		case html.ErrorToken:
			if z.Err() != io.EOF {
				t.Fatal(z.Err())
			}
			return
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := z.Token()
			if tag.Data == "script" {
				t.Fatal("page contains a script")
			}
			for _, attr := range tag.Attr {
				switch attr.Key {
				case "href", "src", "srcset", "action", "poster", "data", "xlink:href":
					if tag.Data == "link" && attr.Key == "href" && strings.HasPrefix(attr.Val, "data:image/svg+xml,") {
						continue
					}
					t.Fatalf("unexpected resource reference: %s[%s]", tag.Data, attr.Key)
				}
			}
		}
	}
}

func callbackPage(t *testing.T, f *fixture, address, query, wantLang string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address+"?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := f.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, pageState(t, response.Header, string(body), wantLang)
}

func pageState(t *testing.T, header http.Header, page, wantLang string) string {
	t.Helper()
	if header.Get("Content-Security-Policy") != "default-src 'none'; style-src 'unsafe-inline'; img-src data:" ||
		header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" ||
		header.Get("Content-Type") != "text/html; charset=utf-8" || header.Get("Referrer-Policy") != "no-referrer" ||
		header.Get("Content-Length") != strconv.Itoa(len(page)) {
		t.Fatalf("page headers: %v", header)
	}
	const marker = `<body data-state="`
	if strings.Count(page, marker) != 1 || strings.Count(page, "<h1>") != 1 ||
		!strings.Contains(page, `<html lang="`+wantLang+`">`) {
		t.Fatal("page lost its single state, heading, or document language")
	}
	state, _, _ := strings.Cut(page[strings.Index(page, marker)+len(marker):], `"`)
	return state
}

func TestCallbackAnswersWithThePageForEachOutcome(t *testing.T) {
	release := make(chan struct{})
	backend := &fakeBackend{started: make(chan struct{}), release: release}
	f := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: backend})
	f.m.PageLanguage = func(context.Context) (string, error) { return "ko", nil }
	info := start(t, f, provider.OpenAI)
	address, state := callbackAddress(t, info)
	if status, shown := callbackPage(t, f, address, "state=wrong&code=fixture-code", "ko"); status != 400 || shown != pageInvalid {
		t.Fatalf("wrong state answered %d %q", status, shown)
	}
	if status, shown := callbackPage(t, f, address, "state="+state+"&code=fixture-code", "ko"); status != 200 || shown != pageAccepted {
		t.Fatalf("authorization answered %d %q", status, shown)
	}
	await(t, backend.started)
	if status, shown := callbackPage(t, f, address, "state="+state+"&code=second-code", "ko"); status != 409 || shown != pageInvalid {
		t.Fatalf("used link answered %d %q", status, shown)
	}
	close(release)
	if result := waitTerminal(t, f.m, info.LoginID); result.State != Completed {
		t.Fatalf("login did not complete: %+v", result)
	}

	denied := newFixture(t, map[provider.Name]provider.Backend{provider.OpenAI: &fakeBackend{}})
	refused := start(t, denied, provider.OpenAI)
	address, state = callbackAddress(t, refused)
	if status, shown := callbackPage(t, denied, address, "state="+state+"&error=access_denied", "en"); status != 200 || shown != pageCancelled {
		t.Fatalf("cancellation answered %d %q", status, shown)
	}
	if result := waitTerminal(t, denied.m, refused.LoginID); result.State != Failed {
		t.Fatalf("cancelled login ended as %+v", result)
	}
}
