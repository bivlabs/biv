package runtimes

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestDownloadsFailWhenTheyStallNotWhenTheyAreLong(t *testing.T) {
	if m, err := New(t.TempDir()); err != nil || m.client.Timeout != 0 {
		t.Fatalf("a whole-transfer limit: %v, %v", m.client.Timeout, err)
	}
	for _, tc := range []struct {
		name         string
		headers      bool
		header, idle time.Duration
	}{
		{"before the headers", false, 50 * time.Millisecond, time.Minute},
		{"in the body", true, time.Minute, 50 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			s := server(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.headers {
					w.Write([]byte("partial"))
					w.(http.Flusher).Flush()
				}
				select {
				case <-release:
				case <-r.Context().Done():
				}
			})
			t.Cleanup(func() { close(release) })
			m := fixtureManager(t, t.TempDir(), "uv", "tar.gz", []byte("never sent whole"), s)
			m.client = downloadClient(tc.header, tc.idle)
			ctx := bounded(t)
			path, notice, err := m.Ensure(ctx, "uv")
			if err == nil || path != "" || notice != nil || ctx.Err() != nil {
				t.Fatalf("a stalled download: %q, %v, %v, bound %v", path, notice, err, ctx.Err())
			}
			if tc.headers && !errors.Is(err, errDownloadStalled) {
				t.Fatalf("a stalled body: %v", err)
			}
			assertEmpty(t, m, "uv")
		})
	}
}
