package client

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestExtractMemoryStopsItsRunWhenTheCallerLeaves(t *testing.T) {
	core, c := newMemoryCore(t)
	waiting, stopped := make(chan struct{}), make(chan string, 1)
	core.handle = func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		switch {
		case r.URL.Path == "/v1/runs/X1/events":
			w.(http.Flusher).Flush()
			close(waiting)
			core.mu.Unlock()
			<-r.Context().Done()
			core.mu.Lock()
		case r.URL.Path == "/v1/runs/X1/cancel" && r.Method == http.MethodPost:
			stopped <- "X1"
			_, _ = w.Write([]byte("{}"))
		default:
			return false
		}
		return true
	}
	bound, unbound := context.WithTimeout(t.Context(), 10*time.Second)
	defer unbound()
	ctx, leave := context.WithCancel(bound)
	done := make(chan error, 1)
	go func() {
		_, err := c.ExtractMemory(ctx, memoryWorkspace, "S1")
		done <- err
	}()
	select {
	case <-waiting:
	case <-bound.Done():
		t.Fatal("the extraction run was never awaited")
	}
	leave()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("leaving reported %v", err)
		}
	case <-bound.Done():
		t.Fatal("the extraction did not end when the caller left")
	}
	select {
	case id := <-stopped:
		if id != "X1" {
			t.Fatalf("stopped %s", id)
		}
	default:
		t.Fatal("the extraction run kept running in the engine")
	}
	core.mu.Lock()
	defer core.mu.Unlock()
	if len(core.decided) != 0 || len(core.submitted) != 1 {
		t.Fatalf("decided %v after %d runs", core.decided, len(core.submitted))
	}
}
