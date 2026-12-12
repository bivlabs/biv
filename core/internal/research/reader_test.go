package research

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	reader := New()
	reader.transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	reader.transport.TLSClientConfig.ServerName = address.Hostname()
	reader.transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	return reader
}

func TestFetchKeepsADocumentWholeWithinItsLimit(t *testing.T) {
	paper := []byte("%PDF-1.4\nfixture")
	var accept atomic.Value
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		accept.Store(r.Header.Get("Accept"))
		switch r.URL.Path {
		case "/paper":
			w.Header().Set("Content-Type", "application/pdf")
			w.Write(paper)
		case "/sheet":
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			w.Write([]byte("PK\x03\x04"))
		case "/huge":
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(make([]byte, MaxDocumentBytes+1))
		case "/feed":
			w.Header().Set("Content-Type", "application/vnd.api+json")
			w.Write([]byte(`{"data":[]}`))
		case "/clip":
			w.Header().Set("Content-Type", "video/mp4")
			w.Write([]byte("frames"))
		}
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/paper", Options{})
	if err != nil || !bytes.Equal(result.Document, paper) || result.Text != "" || !result.Complete || result.Truncated {
		t.Fatalf("a PDF: %+v %v", result, err)
	}
	if got, _ := accept.Load().(string); !strings.Contains(got, "application/*") || !strings.Contains(got, "image/*") {
		t.Fatalf("the request accepted only %q", got)
	}
	if result, err := reader.Fetch(t.Context(), "https://source.example.com/sheet", Options{}); err != nil || string(result.Document) != "PK\x03\x04" {
		t.Fatalf("an Excel workbook: %+v %v", result, err)
	}
	result, err = reader.Fetch(t.Context(), "https://source.example.com/huge", Options{})
	if !errors.Is(err, ErrTooLarge) || result.Document != nil || result.Complete || !result.Truncated {
		t.Fatalf("a document over the limit: %+v %v", result, err)
	}
	if result, err := reader.Fetch(t.Context(), "https://source.example.com/feed", Options{}); err != nil || result.Document != nil || result.Text != `{"data":[]}` {
		t.Fatalf("vendor JSON is text: %+v %v", result, err)
	}
	if _, err := reader.Fetch(t.Context(), "https://source.example.com/clip", Options{}); !errors.Is(err, ErrMediaType) {
		t.Fatalf("a video: %v", err)
	}
	result.Extracted("read text")
	if result.Text != "read text" || result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte("read text"))) {
		t.Fatalf("extracted text and its hash: %+v", result)
	}
}

func TestFetchRetainsSourceAndDoesNotForwardCookiesAcrossRedirects(t *testing.T) {
	var calls atomic.Int32
	text := "Current source text.\n한국어 근거."
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("source request carried credentials or used another method")
		}
		if r.URL.Path == "/start" {
			w.Header().Set("Set-Cookie", "private=do-not-forward")
			w.Header().Set("Location", "/final")
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := fmt.Fprint(w, text); err != nil {
			t.Error(err)
		}
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/start", Options{})
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	if err != nil || result.Text != text || !result.Complete || result.Truncated ||
		result.SHA256 != want || result.StatusCode != 200 || calls.Load() != 2 ||
		result.FinalURL != "https://source.example.com/final" || result.FetchedAt.IsZero() {
		t.Fatalf("source observation changed: %+v %v", result, err)
	}
}

func TestFetchRejectsPrivateRedirectWithoutAnotherRequest(t *testing.T) {
	var calls atomic.Int32
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Location", "https://127.0.0.1/private")
		w.WriteHeader(http.StatusFound)
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/start", Options{})
	if !errors.Is(err, ErrDestination) || calls.Load() != 1 || result.Complete || result.StatusCode != 302 {
		t.Fatalf("private redirect followed or labelled complete: calls=%d result=%+v err=%v", calls.Load(), result, err)
	}
}

func TestFetchBoundsUTF8WithoutClaimingAnOmittedSuffixWasRead(t *testing.T) {
	prefix := strings.Repeat("a", MaxBytes-1)
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if _, err := fmt.Fprint(w, prefix+"한글 beyond the limit"); err != nil {
			t.Error(err)
		}
	})
	result, err := reader.Fetch(t.Context(), "https://source.example.com/doc", Options{})
	if err != nil || result.Text != prefix || result.Complete || !result.Truncated ||
		result.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(prefix))) {
		t.Fatalf("UTF-8 truncation was lost: bytes=%d complete=%t truncated=%t err=%v",
			len(result.Text), result.Complete, result.Truncated, err)
	}
}

func TestFetchFailuresKeepMetadataWithoutClaimingReadSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, encoding string
		status                      int
		want                        error
	}{
		{"missing", "text/plain", "", 404, ErrHTTPStatus},
		{"partial", "text/plain", "", 206, ErrHTTPStatus},
		{"binary", "video/mp4", "", 200, ErrMediaType},
		{"encoding", "text/plain; charset=x-unknown", "", 200, ErrEncoding},
		{"compressed", "text/plain", "gzip", 200, ErrEncoding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				if tc.encoding != "" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				w.WriteHeader(tc.status)
				if _, err := fmt.Fprint(w, "not accepted as source text"); err != nil {
					t.Error(err)
				}
			})
			result, err := reader.Fetch(t.Context(), "https://source.example.com/doc", Options{})
			if !errors.Is(err, tc.want) || result.Complete || result.Text != "" ||
				result.StatusCode != tc.status || result.ContentType != tc.contentType {
				t.Fatalf("failed source appeared read: %+v %v", result, err)
			}
		})
	}
}

func TestFetchCancellationStopsTheInFlightRequest(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	reader := fixtureReader(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := reader.Fetch(ctx, "https://source.example.com/slow", Options{})
		if result.Complete {
			done <- errors.New("cancelled source was labelled complete")
			return
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach the fixture")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("source request ignored cancellation")
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled request retained its server connection")
	}
}
