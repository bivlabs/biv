package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func readStream(t *testing.T, client *http.Client, url string) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var records []string
	err = ReadSSE(ctx, response.Body, func(_ string, data []byte) error {
		records = append(records, string(data))
		return nil
	})
	return records, err
}

func TestQuietResponseBodyEndsAsAnIdleIncompleteStream(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	records, err := readStream(t, newHTTPClient(50*time.Millisecond, time.Hour), server.URL)
	if !errors.Is(err, ErrStreamIdle) || !errors.Is(err, ErrIncompleteStream) || len(records) != 1 || records[0] != "first" {
		t.Fatalf("quiet stream ended with %v after %q", err, records)
	}
	if failure := Classify(err); failure.Category != "incomplete_stream" || !failure.Retryable {
		t.Fatalf("an idle stream is classified %+v", failure)
	}
}

func TestSteadyResponseBodyOutlastsTheIdleLimit(t *testing.T) {
	const chunks, gap, idle = 20, 25 * time.Millisecond, 300 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range chunks {
			fmt.Fprintf(w, "data: %d\n\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(gap)
		}
	}))
	t.Cleanup(server.Close)
	records, err := readStream(t, newHTTPClient(idle, time.Hour), server.URL)
	if err != nil || len(records) != chunks {
		t.Fatalf("a stream that kept sending for %s ended with %v after %d records", chunks*gap, err, len(records))
	}
}

func TestKeepAlivesAloneEndTheResponseAtTheirLimit(t *testing.T) {
	for _, test := range []struct {
		name  string
		chunk string
		idle  bool
	}{
		{"comments", ": keep-alive\n\n", true},
		{"pings", "event: ping\ndata: {\"type\": \"ping\"}\n\n", true},
		{"content", "data: {\"type\":\"response.output_text.delta\"}\n\n", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for range 60 {
					if _, err := io.WriteString(w, test.chunk); err != nil {
						return
					}
					w.(http.Flusher).Flush()
					select {
					case <-time.After(10 * time.Millisecond):
					case <-r.Context().Done():
						return
					}
				}
			}))
			t.Cleanup(server.Close)
			_, err := readStream(t, newHTTPClient(time.Hour, 300*time.Millisecond), server.URL)
			if errors.Is(err, ErrStreamIdle) != test.idle {
				t.Fatalf("%s ended with %v", test.name, err)
			}
		})
	}
}

func TestARetryAfterAStallMustStartWithinItsLimit(t *testing.T) {
	for _, test := range []struct {
		name  string
		first time.Duration
		idle  bool
	}{
		{"silent start", time.Hour, true},
		{"prompt start, later pause", 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				for _, wait := range []time.Duration{test.first, 300 * time.Millisecond} {
					select {
					case <-time.After(wait):
					case <-r.Context().Done():
						return
					}
					_, _ = io.WriteString(w, "data: chunk\n\n")
					w.(http.Flusher).Flush()
				}
			}))
			t.Cleanup(server.Close)
			ctx, cancel := context.WithTimeout(WithStartLimit(t.Context(), 100*time.Millisecond), 10*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			response, err := newHTTPClient(time.Hour, time.Hour).Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			err = ReadSSE(ctx, response.Body, func(string, []byte) error { return nil })
			if errors.Is(err, ErrStreamIdle) != test.idle {
				t.Fatalf("%s ended with %v", test.name, err)
			}
		})
	}
}
