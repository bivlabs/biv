package processes_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/processes"
)

type startResult struct {
	record processes.Record
	err    error
}

func receive[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	select {
	case value := <-channel:
		return value
	case <-ctx.Done():
		t.Fatal("process fixture did not signal")
		var zero T
		return zero
	}
}

func admissionManager(t *testing.T, limits admission.Limits) (*processes.Manager, string) {
	t.Helper()
	directory := t.TempDir()
	m, err := processes.NewWithAdmission(t.Context(), directory, admission.New(limits), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, directory
}

func waitScheduling(t *testing.T, m *processes.Manager, ready func(admission.Snapshot) bool) admission.Snapshot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		snapshot, changed := m.Scheduling("")
		if ready(snapshot) {
			return snapshot
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("process scheduling did not reach expected state: %+v", snapshot)
		}
	}
}

type joinedContext struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (ctx *joinedContext) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.entered) })
	return ctx.Context.Done()
}

func TestPendingStartDeduplicatesAndJoinerCancellationDoesNotCancelCreator(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	owner := processes.Owner{RunID: "run", Workspace: t.TempDir()}
	request := processes.Start{RequestID: "creator", Argv: []string{"/bin/cat"}, Timeout: 10}
	holderRequest := request
	holderRequest.RequestID = "holder"
	holder, err := m.Start(t.Context(), owner, holderRequest)
	if err != nil {
		t.Fatal(err)
	}
	creatorCtx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	creator := make(chan startResult, 1)
	go func() {
		record, err := m.Start(creatorCtx, owner, request)
		creator <- startResult{record, err}
	}()
	waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
	conflict := request
	conflict.Argv = []string{"/bin/echo", "conflict"}
	bounded, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if _, err := m.Start(bounded, owner, conflict); !errors.Is(err, processes.ErrConflict) || errors.Is(err, admission.ErrQueueFull) {
		t.Fatalf("pending conflict queued or accepted: %v", err)
	}
	joinCtx, cancelJoin := context.WithCancel(t.Context())
	joined := &joinedContext{Context: joinCtx, entered: make(chan struct{})}
	joiner := make(chan startResult, 1)
	go func() {
		record, err := m.Start(joined, owner, request)
		joiner <- startResult{record, err}
	}()
	receive(t, joined.entered)
	cancelJoin()
	if result := receive(t, joiner); !errors.Is(result.err, context.Canceled) {
		t.Fatalf("joiner cancellation = %v", result.err)
	}
	observerCtx := &joinedContext{Context: t.Context(), entered: make(chan struct{})}
	go func() {
		record, err := m.Start(observerCtx, owner, request)
		joiner <- startResult{record, err}
	}()
	receive(t, observerCtx.entered)
	if _, err := m.Write(t.Context(), holder.ID, processes.Input{RequestID: "eof", EOF: true}); err != nil {
		t.Fatal(err)
	}
	created, observed := receive(t, creator), receive(t, joiner)
	if created.err != nil || observed.err != nil || created.record.ID != observed.record.ID || len(m.List()) != 2 {
		t.Fatalf("pending duplicate created extra process or lost creator: %+v %+v", created, observed)
	}
	disconnect()
	data := []byte("accepted process survives queued caller disconnect")
	if _, err := m.Write(t.Context(), created.record.ID, processes.Input{RequestID: "data", Data: data, EOF: true}); err != nil {
		t.Fatal(err)
	}
	view := observe(t, m, created.record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed || !bytes.Equal(output(view), data) {
		t.Fatalf("accepted lifetime followed caller: %+v %q", view.Process, output(view))
	}
}

func TestQueuedCreatorCancellationLeavesNoProcessOrJournal(t *testing.T) {
	for _, how := range []string{"caller", "run", "close"} {
		t.Run(how, func(t *testing.T) {
			m, directory := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
			owner := processes.Owner{RunID: "holder", Workspace: t.TempDir()}
			request := processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}
			if _, err := m.Start(t.Context(), owner, request); err != nil {
				t.Fatal(err)
			}
			owner.RunID = "queued"
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan startResult, 1)
			go func() {
				record, err := m.Start(ctx, owner, request)
				result <- startResult{record, err}
			}()
			waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
			want := context.Canceled
			switch how {
			case "caller":
				cancel()
			case "run":
				m.CancelRun(owner.RunID)
				want = processes.ErrConflict
			case "close":
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
				want = processes.ErrClosed
			}
			if got := receive(t, result); !errors.Is(got.err, want) {
				t.Fatalf("queued cancellation = %v, want %v", got.err, want)
			}
			snapshot := waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 0 })
			files, err := os.ReadDir(directory)
			if err != nil || len(files) != 1 || len(m.List()) != 1 {
				t.Fatalf("cancelled queue created a journal or process: %v %+v %v", files, m.List(), err)
			}
			if how == "close" && len(snapshot.Active) != 0 {
				t.Fatalf("close returned with active leases: %+v", snapshot)
			}
		})
	}
}

func TestCommandLookupFailureReleasesProcessAdmission(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "pipe", true: "pty"}[terminal], func(t *testing.T) {
			m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1})
			empty := ""
			owner := processes.Owner{RunID: "run", Workspace: t.TempDir(), ExecutionPath: &empty}
			request := processes.Start{RequestID: "missing", Argv: []string{"missing-command"}, Timeout: 5}
			if terminal {
				request.PTY, request.Cols, request.Rows = true, 80, 24
			}
			if _, err := m.Start(t.Context(), owner, request); err == nil {
				t.Fatal("missing command launched")
			}
			if snapshot, _ := m.Scheduling(""); len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
				t.Fatalf("lookup failure retained process capacity: %+v", snapshot)
			}
			request.RequestID, request.Argv = "valid", []string{"/usr/bin/printenv", "PWD"}
			record, err := m.Start(t.Context(), owner, request)
			if err != nil {
				t.Fatalf("lookup failure blocked the next command: %v", err)
			}
			view := observe(t, m, record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
			if view.Process.ExitCode == nil || *view.Process.ExitCode != 0 {
				t.Fatalf("next command failed: %+v", view.Process)
			}
		})
	}
}
