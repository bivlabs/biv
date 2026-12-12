package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/cli"
	"github.com/bivlabs/biv/core/internal/core"
)

type observingWriter struct {
	bytes.Buffer
	seen chan struct{}
	once sync.Once
}

func (w *observingWriter) Write(data []byte) (int, error) {
	var event core.Event
	if json.Unmarshal(data, &event) == nil && event.Kind == "text_delta" {
		w.once.Do(func() { close(w.seen) })
	}
	return w.Buffer.Write(data)
}

func TestDetachAndReattachDoNotCancelOrDuplicateTheRun(t *testing.T) {
	release, started := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) != 1 {
			t.Error("reattach resubmitted a model request")
		}
		send(t, w, `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"Working"}`)
		close(started)
		select {
		case <-release:
			send(t, w, `{"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Working done"}]}]}}`)
		case <-r.Context().Done():
		}
	})
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	output, err := h.run(ctx, "run", "--provider", "openai", "--auth", "api-key", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "Work.", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	var run core.Run
	if err := json.Unmarshal(output, &run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("detached run never reached provider")
	}
	attachCtx, detach := context.WithCancel(ctx)
	first := &observingWriter{seen: make(chan struct{})}
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- cli.Run(attachCtx, []string{"--data-dir", h.directory, "attach", string(run.ID)},
			cli.Streams{In: bytes.NewReader(nil), Out: first, Err: &bytes.Buffer{}})
	}()
	select {
	case <-first.seen:
		detach()
	case <-ctx.Done():
		t.Fatal("first observer did not receive saved output")
	}
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("detach returned %v", err)
	}
	second := &observingWriter{seen: make(chan struct{})}
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- cli.Run(ctx, []string{"--data-dir", h.directory, "attach", string(run.ID)},
			cli.Streams{In: bytes.NewReader(nil), Out: second, Err: &bytes.Buffer{}})
	}()
	select {
	case <-second.seen:
		close(release)
	case <-ctx.Done():
		t.Fatal("reconnected observer did not replay saved output")
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("reattached run failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("model calls = %d", calls.Load())
	}
}

func TestCancelStopsProviderRequestAndRecordsCancelledState(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	h := newHarness(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		close(started)
		<-r.Context().Done()
		close(stopped)
	})
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	output, err := h.run(ctx, "run", "--provider", "openai", "--auth", "oauth", "--model", "fixture",
		"--workspace", t.TempDir(), "--prompt", "Wait.", "--detach")
	if err != nil {
		t.Fatal(err)
	}
	var run core.Run
	if err := json.Unmarshal(output, &run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("provider request never started")
	}
	if _, err := h.run(ctx, "cancel", string(run.ID)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("provider request survived cancellation")
	}
	if _, err := h.run(ctx, "attach", string(run.ID)); err == nil {
		t.Fatal("cancelled run appeared completed")
	}
	status, err := h.run(ctx, "status", string(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(status, &run); err != nil || run.State != core.Cancelled {
		t.Fatalf("cancellation was not recorded: %+v %v", run, err)
	}
}

func TestProtectedCommandUsesTheOperatorKeyWithoutTheFlag(t *testing.T) {
	h := newHarness(t, func(http.ResponseWriter, *http.Request) {
		t.Error("listing runs contacted a provider")
	})
	for _, flags := range [][]string{nil, {"--operator"}} {
		var out bytes.Buffer
		args := append(append([]string{"--data-dir", h.directory}, flags...), "status")
		if err := cli.Run(t.Context(), args, cli.Streams{In: bytes.NewReader(nil), Out: &out, Err: &bytes.Buffer{}}); err != nil {
			t.Fatalf("status %v was refused: %v", flags, err)
		}
		if !json.Valid(out.Bytes()) {
			t.Fatalf("status %v printed %q", flags, out.Bytes())
		}
	}
}

func TestUninitializedDataDirAnswersHealthWithoutACapability(t *testing.T) {
	directory, err := os.MkdirTemp("/tmp", "biv-core-uninitialized-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Error(err)
		}
	})
	listener, err := net.Listen("unix", filepath.Join(directory, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 2)
	host := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path + " " + r.Header.Get("Authorization")
		var body any = []any{}
		if r.URL.Path == "/v1/health" {
			body = map[string]any{"product": "biv-core", "version": 1, "pid": os.Getpid()}
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}))
	if err := host.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	host.Listener = listener
	host.Start()
	t.Cleanup(host.Close)
	for _, command := range []string{"health", "status"} {
		var out bytes.Buffer
		if err := cli.Run(t.Context(), []string{"--data-dir", directory, command},
			cli.Streams{In: bytes.NewReader(nil), Out: &out, Err: &bytes.Buffer{}}); err != nil {
			t.Fatalf("%s failed before init: %v", command, err)
		}
	}
	got := []string{<-requests, <-requests}
	if !slices.Equal(got, []string{"/v1/health ", "/v1/runs "}) {
		t.Fatalf("requests before init = %q, want no capability", got)
	}
}
