package browser

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBrowserRejectsLocalURLsAndProfileOriginExpansion(t *testing.T) {
	m := New(t.TempDir())
	for _, raw := range []string{
		"file:///etc/passwd", "http://example.com", "https://user:pass@example.com",
		"https://127.0.0.1", "https://10.1.2.3", "https://[::1]", "https://machine.local",
	} {
		if err := m.checkURL(raw, nil); err == nil {
			t.Errorf("accepted forbidden URL %s", raw)
		}
	}
	if err := m.checkURL("https://example.com/page", []string{"https://example.com"}); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"https://other.example.com/page", "https://example.com.evil.org", "https://example.com:9443"} {
		if err := m.checkURL(raw, []string{"https://example.com"}); err == nil {
			t.Errorf("profile scope expanded to %s", raw)
		}
	}
}

func TestRenderedTextTruncationRetainsUTF8AndHonestCompleteness(t *testing.T) {
	result := Result{Text: strings.Repeat("x", MaxTextBytes-1) + "\ud55c\uae00", Settled: true}
	trimResult(&result)
	if len(result.Text) > MaxTextBytes || !utf8.ValidString(result.Text) || !result.Truncated || result.Complete {
		t.Fatalf("invalid truncation: bytes=%d complete=%t", len(result.Text), result.Complete)
	}
	result = Result{Text: "rendered", Settled: true, Blocked: 1}
	trimResult(&result)
	if result.Complete || result.Truncated {
		t.Fatal("blocked requests were presented as a complete read")
	}
}

func TestPublicPageRequestGate(t *testing.T) {
	m := New(t.TempDir())
	defer m.Close()
	const origin = "https://example.com"
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE", "get", ""} {
		want := method == "GET" || method == "HEAD"
		if got := m.allowRequest(method, origin+"/page", nil); got != want {
			t.Errorf("public page method %q: allowed = %t, want %t", method, got, want)
		}
	}
	for _, tc := range []struct {
		url     string
		origins []string
		want    bool
	}{
		{origin + "/page", []string{origin}, true},
		{"https://other.example.com/page", []string{origin}, false},
		{"https://other.example.com/page", nil, true},
		{"http://example.com/page", nil, false},
		{"wss://example.com/socket", nil, false},
		{"https://127.0.0.1/page", nil, false},
		{"https://user@example.com/page", nil, false},
	} {
		if got := m.allowRequest("GET", tc.url, tc.origins); got != tc.want {
			t.Errorf("GET %s (origins %v): allowed = %t, want %t", tc.url, tc.origins, got, tc.want)
		}
	}
}
