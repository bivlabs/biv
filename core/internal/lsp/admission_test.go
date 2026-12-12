package lsp

import (
	"context"
	"errors"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
)

type startResult struct {
	server Server
	err    error
}

func admissionManager(t *testing.T, limits admission.Limits) *Manager {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	m := NewWithAdmission(t.Context(), admission.New(limits))
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func startAsync(ctx context.Context, m *Manager, request StartRequest) <-chan startResult {
	done := make(chan startResult, 1)
	go func() {
		server, err := m.Start(ctx, request)
		done <- startResult{server, err}
	}()
	return done
}

func awaitResult(t *testing.T, done <-chan startResult) startResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-boundedTestContext(t).Done():
		t.Fatal("start did not finish")
		return startResult{}
	}
}

func schedulingCounts(t *testing.T, m *Manager, active, waiting int) admission.Snapshot {
	t.Helper()
	ctx := boundedTestContext(t)
	for {
		snapshot, changed := m.Scheduling("")
		if len(snapshot.Active) == active && len(snapshot.Waiting) == waiting {
			return snapshot
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("scheduling active=%d waiting=%d; wanted %d/%d",
				len(snapshot.Active), len(snapshot.Waiting), active, waiting)
		}
	}
}

func TestAdmissionQueuesOneCreatorAndLeavesOtherWorkspacesAvailable(t *testing.T) {
	m := admissionManager(t, admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	request := StartRequest{RequestID: "first", Workspace: t.TempDir(),
		Argv: helperArgv("full", "-"), LanguageID: "go"}
	first, err := m.Start(boundedTestContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID = "queued"
	creator := startAsync(boundedTestContext(t), m, request)
	schedulingCounts(t, m, 1, 1)

	conflict := request
	conflict.LanguageID = "changed"
	if _, err := m.Start(boundedTestContext(t), conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("pending body conflict waited for capacity: %v", err)
	}
	snapshot := schedulingCounts(t, m, 1, 1)
	if snapshot.Waiting[0].RequestID != "queued" || snapshot.Waiting[0].Reason != "workspace_limit" {
		t.Fatalf("pending creator replaced: %+v", snapshot.Waiting)
	}
	other := request
	other.RequestID, other.Workspace = "other", t.TempDir()
	second, err := m.Start(boundedTestContext(t), other)
	if err != nil || second.State != "running" {
		t.Fatalf("another workspace blocked: %+v %v", second, err)
	}
	filtered, _ := m.Scheduling(other.Workspace)
	if len(filtered.Active) != 1 || len(filtered.Waiting) != 0 || filtered.Active[0].RequestID != "other" {
		t.Fatalf("workspace scheduling leaked: %+v", filtered)
	}
	observer := startAsync(boundedTestContext(t), m, request)
	if err := m.Stop(boundedTestContext(t), first.ID); err != nil {
		t.Fatal(err)
	}
	created, joined := awaitResult(t, creator), awaitResult(t, observer)
	if created.err != nil || joined.err != nil || created.server.ID != joined.server.ID || created.server.State != "running" {
		t.Fatalf("duplicate creation: %+v / %+v", created, joined)
	}
	if len(m.List()) != 3 {
		t.Fatalf("duplicate server accepted: %+v", m.List())
	}
	snapshot = schedulingCounts(t, m, 2, 0)
	acquired := 0
	for _, event := range snapshot.Recent {
		if event.State == "acquired" && event.Entry.RequestID == request.RequestID {
			acquired++
		}
	}
	if acquired != 1 {
		t.Fatalf("duplicate consumed %d leases", acquired)
	}
	if live, err := m.Snapshot(second.ID); err != nil || live.State != "running" {
		t.Fatalf("unrelated workspace was cancelled: %+v %v", live, err)
	}
}

func TestQueuedCreatorCancellationRemovesRequestAndAllowsRetry(t *testing.T) {
	m := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	request := StartRequest{RequestID: "first", Workspace: t.TempDir(),
		Argv: helperArgv("full", "-"), LanguageID: "go"}
	first, err := m.Start(boundedTestContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID = "retry"
	ctx, cancel := context.WithCancel(boundedTestContext(t))
	defer cancel()
	creator := startAsync(ctx, m, request)
	schedulingCounts(t, m, 1, 1)
	cancel()
	result := awaitResult(t, creator)
	if !errors.Is(result.err, context.Canceled) || result.server.ID != "" || len(m.List()) != 1 {
		t.Fatalf("cancelled creator was accepted: %+v", result)
	}
	schedulingCounts(t, m, 1, 0)
	request.LanguageID = "changed-after-cancel"
	retry := startAsync(boundedTestContext(t), m, request)
	schedulingCounts(t, m, 1, 1)
	if err := m.Stop(boundedTestContext(t), first.ID); err != nil {
		t.Fatal(err)
	}
	result = awaitResult(t, retry)
	if result.err != nil || result.server.State != "running" {
		t.Fatalf("cancelled request remained recorded: %+v", result)
	}
}

func TestCloseJoinsQueuedCreatorsAndAcceptedLeases(t *testing.T) {
	m := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 4, QueuePerWorkspace: 4})
	request := StartRequest{RequestID: "accepted", Workspace: t.TempDir(),
		Argv: helperArgv("full", "-"), LanguageID: "go"}
	server, err := m.Start(boundedTestContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	request.RequestID = "pending"
	pending := startAsync(boundedTestContext(t), m, request)
	schedulingCounts(t, m, 1, 1)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if got := awaitResult(t, pending); !errors.Is(got.err, ErrClosed) || got.server.ID != "" {
		t.Fatalf("close accepted pending work: %+v", got)
	}
	schedulingCounts(t, m, 0, 0)
	if got, err := m.Snapshot(server.ID); err != nil || got.State != "stopped" {
		t.Fatalf("close returned before accepted cleanup: %+v %v", got, err)
	}
	if _, err := m.Start(boundedTestContext(t), request); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed manager admitted: %v", err)
	}
}
