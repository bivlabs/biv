package research

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/unicode"
)

var utf16LE = unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM)

func encoded(t *testing.T, charset encoding.Encoding, text string) string {
	t.Helper()
	out, err := charset.NewEncoder().String(text)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type served struct{ contentType, body string }

func legacyReader(t *testing.T, pages map[string]served) *Reader {
	return fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		page, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", page.contentType)
		if _, err := fmt.Fprint(w, page.body); err != nil {
			t.Error(err)
		}
	})
}

func TestFetchDecodesLegacyCharsetsToUTF8(t *testing.T) {
	korean949 := "서울특별시 날씨: 맑음, 기온 12도."
	japaneseText := "東京の天気は晴れです。"
	latin := "Café crème, naïve façade — 50 €."
	reader := legacyReader(t, map[string]served{
		"/euc-kr":     {"text/plain; charset=EUC-KR", encoded(t, korean.EUCKR, korean949)},
		"/sjis":       {"text/plain; charset=Shift_JIS", encoded(t, japanese.ShiftJIS, japaneseText)},
		"/latin":      {"text/plain; charset=windows-1252", encoded(t, charmap.Windows1252, latin)},
		"/mislabel":   {"text/plain; charset=iso-8859-1", korean949},
		"/utf16":      {"text/plain", "\xFF\xFE" + encoded(t, utf16LE, japaneseText)},
		"/meta":       {"text/html", `<html><head><meta charset="euc-kr"><title>t</title></head><body><p>` + encoded(t, korean.EUCKR, korean949) + `</p></body></html>`},
		"/equiv":      {"text/html", `<html><head><meta http-equiv="Content-Type" content="text/html; charset=Shift_JIS"></head><body><p>` + encoded(t, japanese.ShiftJIS, japaneseText) + `</p></body></html>`},
		"/header":     {"text/html; charset=euc-kr", `<meta charset="shift_jis"><p>` + encoded(t, korean.EUCKR, korean949) + `</p>`},
		"/undefined":  {"text/plain; charset=euc-kr", "ok \xC9\x41 end"},
		"/unknown":    {"text/plain; charset=x-unknown-charset", "anything"},
		"/stateful":   {"text/plain; charset=iso-2022-kr", "anything"},
		"/meta-bad":   {"text/html", `<meta charset="x-unknown-charset"><p>text</p>`},
		"/undeclared": {"text/html", `<p>` + encoded(t, korean.EUCKR, korean949) + `</p>`},
	})
	for _, tc := range []struct{ path, want string }{
		{"/euc-kr", korean949}, {"/sjis", japaneseText}, {"/latin", latin}, {"/mislabel", korean949},
		{"/utf16", japaneseText}, {"/meta", korean949}, {"/equiv", japaneseText}, {"/header", korean949},
	} {
		result, err := reader.Fetch(t.Context(), "https://source.example.com"+tc.path, Options{})
		if err != nil || result.Text != tc.want || !result.Complete || result.Truncated ||
			result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(tc.want))) {
			t.Errorf("%s: %q complete=%t truncated=%t %v", tc.path, result.Text, result.Complete, result.Truncated, err)
		}
	}
	for _, path := range []string{"/undefined", "/unknown", "/stateful", "/meta-bad", "/undeclared"} {
		result, err := reader.Fetch(t.Context(), "https://source.example.com"+path, Options{})
		if !errors.Is(err, ErrEncoding) || result.Complete || strings.ContainsRune(result.Text, utf8.RuneError) ||
			path != "/undefined" && result.Text != "" || path == "/undefined" && result.Text != "ok " {
			t.Errorf("%s was passed on: %q complete=%t %v", path, result.Text, result.Complete, err)
		}
	}
}

func TestFetchDropsOnlyACharacterCutAtTheReadLimit(t *testing.T) {
	body := "a" + strings.Repeat(encoded(t, korean.EUCKR, "가"), MaxResponseBytes/2)
	reader := legacyReader(t, map[string]served{"/long": {"text/plain; charset=euc-kr", body}})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/long", Options{})
	if err != nil || result.Complete || !result.Truncated || len(result.Text) > MaxBytes ||
		!utf8.ValidString(result.Text) || !strings.HasPrefix(result.Text, "a가가") || strings.ContainsRune(result.Text, utf8.RuneError) {
		t.Fatalf("a long legacy text: bytes=%d complete=%t truncated=%t %v", len(result.Text), result.Complete, result.Truncated, err)
	}
}

const articlePage = `<!doctype html><html><head><title>Guide</title>
<style>body { color: red } .secret-style {}</style>
<script>var secretScript = "do not read";</script>
</head><body>
<nav><a href="/">Home</a> <a href="/pricing">Pricing</a> nav-only-link</nav>
<main><h1>Install the CLI</h1>
<p>Read the <a href="../api/reference.html">API reference</a> or the <a href="https://other.example.org/x">other site</a>.</p>
<h2>Steps</h2>
<ul><li>Download it</li><li>Run <code>tool --init</code></li></ul>
<ol><li>First</li><li>Second</li></ol>
<table><tr><th>Flag</th><th>Meaning</th></tr><tr><td>-v</td><td>verbose</td></tr></table>
<pre><code class="language-sh">tool --init
tool run
</code></pre>
<img src="data:image/png;base64,QUJDREVGRw==" alt="diagram"><img src="pic.png" alt="photo">
</main><noscript>enable javascript</noscript><svg><text>svg-label</text></svg></body></html>`

func TestFetchReturnsAPageAsMarkdownWithAbsoluteLinks(t *testing.T) {
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Location", "/docs/guide/install.html")
			w.WriteHeader(http.StatusFound)
		case "/docs/guide/install.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, articlePage)
		case "/deep":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, strings.Repeat("<div>", 600)+"deep text")
		case "/based":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head><base href="https://cdn.example.net/v2/"></head><body><a href="intro">Intro</a></body></html>`)
		}
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/start", Options{})
	if err != nil || !result.Complete || result.Truncated || result.ContentType != "text/html; charset=utf-8" {
		t.Fatalf("page read: %+v %v", result, err)
	}
	for _, want := range []string{
		"# Install the CLI", "## Steps",
		"[API reference](https://source.example.com/docs/api/reference.html)",
		"[other site](https://other.example.org/x)",
		"- Download it", "- Run `tool --init`", "1. First", "2. Second",
		"| Flag | Meaning |", "| -v   | verbose |",
		"```sh\ntool --init\ntool run\n```",
		"diagram", "![photo](https://source.example.com/docs/guide/pic.png)",
	} {
		if !strings.Contains(result.Text, want) {
			t.Errorf("Markdown lacks %q:\n%s", want, result.Text)
		}
	}
	for _, unwanted := range []string{"secretScript", "secret-style", "nav-only-link", "Pricing", "Guide", "enable javascript", "svg-label", "base64", "<p>", "<h1>", "<!--"} {
		if strings.Contains(result.Text, unwanted) {
			t.Errorf("Markdown kept %q:\n%s", unwanted, result.Text)
		}
	}
	if result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text))) {
		t.Fatalf("sha256 %s does not hash the returned text", result.SHA256)
	}
	based, err := reader.Fetch(t.Context(), "https://source.example.com/based", Options{})
	if err != nil || !strings.Contains(based.Text, "[Intro](https://cdn.example.net/v2/intro)") {
		t.Fatalf("a <base href> page: %q %v", based.Text, err)
	}
	deep, err := reader.Fetch(t.Context(), "https://source.example.com/deep", Options{})
	if !errors.Is(err, ErrMarkup) || deep.Text != "" || deep.Complete {
		t.Fatalf("a page too deep to convert: %q %v", deep.Text, err)
	}
	if deep, err = reader.Fetch(t.Context(), "https://source.example.com/deep", Options{Markup: true}); err != nil || !strings.HasSuffix(deep.Text, "deep text") {
		t.Fatalf("the same page raw: %v", err)
	}
}

func TestFetchCapsThePageAfterConversion(t *testing.T) {
	script := "<script>" + strings.Repeat("x", MaxBytes) + "</script>"
	long := strings.Repeat("<p>"+strings.Repeat("word ", 200)+"</p>", MaxBytes/1000+1)
	reader := legacyReader(t, map[string]served{
		"/scripted": {"text/html; charset=utf-8", "<html><head>" + script + "</head><body><h1>Late heading</h1><p>Article body.</p></body></html>"},
		"/long":     {"text/html; charset=utf-8", "<html><body>" + long + "</body></html>"},
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/scripted", Options{})
	if err != nil || !result.Complete || result.Truncated || result.Text != "# Late heading\n\nArticle body." {
		t.Fatalf("script bytes counted toward the text limit: %q complete=%t truncated=%t %v", result.Text, result.Complete, result.Truncated, err)
	}
	result, err = reader.Fetch(t.Context(), "https://source.example.com/long", Options{})
	if err != nil || result.Complete || !result.Truncated || len(result.Text) > MaxBytes || len(result.Text) < MaxBytes-utf8.UTFMax ||
		strings.Contains(result.Text, "<p>") || result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(result.Text))) {
		t.Fatalf("a long page: bytes=%d complete=%t truncated=%t %v", len(result.Text), result.Complete, result.Truncated, err)
	}
}

func TestFetchMarkupReturnsThePageItself(t *testing.T) {
	page := `<html><head><meta charset="euc-kr"><script>var s;</script></head><body><h1>` + encoded(t, korean.EUCKR, "공지사항") + `</h1></body></html>`
	reader := legacyReader(t, map[string]served{"/page": {"text/html", page}})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/page", Options{Markup: true})
	want := `<html><head><meta charset="euc-kr"><script>var s;</script></head><body><h1>공지사항</h1></body></html>`
	if err != nil || result.Text != want || !result.Complete || result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
		t.Fatalf("raw markup: %q %v", result.Text, err)
	}
	result, err = reader.Fetch(t.Context(), "https://source.example.com/page", Options{})
	if err != nil || result.Text != "# 공지사항" {
		t.Fatalf("the same page as Markdown: %q %v", result.Text, err)
	}
}
