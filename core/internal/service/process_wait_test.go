package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/processes"
)

type observedWait struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (w *observedWait) Done() <-chan struct{} {
	w.once.Do(func() { close(w.waiting) })
	return w.Context.Done()
}

func TestCleanupWaitObservesRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m, err := processes.New(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	r, err := m.Start(ctx, processes.Owner{RunID: "run", Workspace: t.TempDir()},
		processes.Start{RequestID: "cat", Argv: []string{"/bin/cat"}})
	if err != nil || r.State != processes.Running {
		t.Fatalf("start: %+v, %v", r, err)
	}
	request, stop := context.WithCancel(ctx)
	defer stop()
	w := &observedWait{Context: request, waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := awaitProcessEnd(w, m, r.ID)
		result <- err
	}()
	select {
	case <-w.waiting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("live process with cancelled request: %v", err)
	}
}
