package lsp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

func TestPendingObserverCancellationLeavesCreatorQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := admission.New(admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
		release, err := pool.Acquire(t.Context(), admission.Owner{Workspace: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		m := NewWithAdmission(t.Context(), pool)
		t.Cleanup(func() {
			release()
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		})
		request := StartRequest{RequestID: "creator", Workspace: t.TempDir(),
			Argv: []string{filepath.Join(t.TempDir(), "missing")}, LanguageID: "go"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		creator := startAsync(ctx, m, request)
		synctest.Wait()
		observerCtx, cancelObserver := context.WithCancel(t.Context())
		defer cancelObserver()
		observer := startAsync(observerCtx, m, request)
		synctest.Wait()
		cancelObserver()
		if got := awaitResult(t, observer); !errors.Is(got.err, context.Canceled) || got.server.ID != "" {
			t.Fatalf("observer did not join pending creator: %+v", got)
		}
		snapshot, _ := m.Scheduling("")
		if len(snapshot.Waiting) != 1 || snapshot.Waiting[0].RequestID != request.RequestID {
			t.Fatalf("observer cancelled creator: %+v", snapshot)
		}
		cancel()
		if got := awaitResult(t, creator); !errors.Is(got.err, context.Canceled) {
			t.Fatalf("creator cancellation: %+v", got)
		}
		release()
	})
}

func TestConcurrentStartObserversReceiveLaunchFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := admission.New(admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
		release, err := pool.Acquire(t.Context(), admission.Owner{Workspace: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		m := NewWithAdmission(t.Context(), pool)
		t.Cleanup(func() {
			release()
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		})
		request := StartRequest{RequestID: "failure", Workspace: t.TempDir(),
			Argv: []string{filepath.Join(t.TempDir(), "missing")}, LanguageID: "go"}
		creator := startAsync(t.Context(), m, request)
		synctest.Wait()
		observer := startAsync(t.Context(), m, request)
		synctest.Wait()
		release()
		first, joined := awaitResult(t, creator), awaitResult(t, observer)
		if !errors.Is(first.err, os.ErrNotExist) || !errors.Is(joined.err, os.ErrNotExist) ||
			first.server.ID == "" || joined.server.ID != first.server.ID ||
			first.server.State != "failed" || joined.server.State != "failed" {
			t.Fatalf("concurrent failure hidden: %+v / %+v", first, joined)
		}
		schedulingCounts(t, m, 0, 0)
	})
}

func TestQueuedStartRetainsTwentySecondCallerBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pool := admission.New(admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
		release, err := pool.Acquire(t.Context(), admission.Owner{Workspace: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		m := NewWithAdmission(t.Context(), pool)
		t.Cleanup(func() {
			release()
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		})
		request := StartRequest{RequestID: "budget", Workspace: t.TempDir(),
			Argv: []string{filepath.Join(t.TempDir(), "missing")}, LanguageID: "go"}
		started := time.Now()
		got := <-startAsync(t.Context(), m, request)
		if !errors.Is(got.err, context.DeadlineExceeded) || got.server.ID != "" ||
			time.Since(started) != 20*time.Second {
			t.Fatalf("queued start budget: %+v after %s", got, time.Since(started))
		}
		snapshot, _ := m.Scheduling("")
		if len(snapshot.Waiting) != 0 || len(snapshot.Active) != 1 || len(m.List()) != 0 {
			t.Fatalf("expired queued start retained resources: %+v", snapshot)
		}
	})
}

func TestCancellationAfterGrantReleasesBeforeAcceptance(t *testing.T) {
	m := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	release, err := m.pool.Acquire(t.Context(), admission.Owner{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	request := StartRequest{RequestID: "cancel-grant", Workspace: t.TempDir(),
		Argv: helperArgv("full", "-"), LanguageID: "go"}
	ctx, cancel := context.WithCancel(boundedTestContext(t))
	defer cancel()
	creator := startAsync(ctx, m, request)
	schedulingCounts(t, m, 1, 1)
	var snapshot admission.Snapshot
	func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		release()
		snapshot = schedulingCounts(t, m, 1, 0)
		cancel()
	}()
	if snapshot.Active[0].RequestID != request.RequestID {
		t.Fatalf("grant not observed: %+v", snapshot)
	}
	if got := awaitResult(t, creator); !errors.Is(got.err, context.Canceled) || got.server.ID != "" {
		t.Fatalf("cancelled grant was accepted: %+v", got)
	}
	schedulingCounts(t, m, 0, 0)
	if len(m.List()) != 0 {
		t.Fatalf("cancelled grant registered a server: %+v", m.List())
	}
}
