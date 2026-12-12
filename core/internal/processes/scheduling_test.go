package processes_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/processes"
)

func TestProcessQueueRotatesWorkspaces(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 3, QueuePerWorkspace: 2})
	request := processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}
	holder, err := m.Start(t.Context(), processes.Owner{RunID: "holder", Workspace: t.TempDir()}, request)
	if err != nil {
		t.Fatal(err)
	}
	a, b := t.TempDir(), t.TempDir()
	owners := []processes.Owner{
		{RunID: "a-first", Workspace: a},
		{RunID: "a-second", Workspace: a},
		{RunID: "b-first", Workspace: b},
	}
	results := make(chan startResult, len(owners))
	for i, owner := range owners {
		go func() {
			record, err := m.Start(t.Context(), owner, request)
			results <- startResult{record, err}
		}()
		waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == i+1 })
	}
	for _, wantRun := range []string{"a-first", "b-first", "a-second"} {
		if _, err := m.Write(t.Context(), holder.ID, processes.Input{RequestID: "eof", EOF: true}); err != nil {
			t.Fatal(err)
		}
		result := receive(t, results)
		if result.err != nil || result.record.Owner.RunID != wantRun {
			t.Fatalf("next accepted run = %+v, want %s", result, wantRun)
		}
		holder = result.record
	}
}

func TestWorkspaceQueueDoesNotBlockAnotherWorkspace(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 2, PerWorkspace: 1, QueueTotal: 2, QueuePerWorkspace: 2})
	request := processes.Start{RequestID: "start", Argv: []string{"/bin/cat"}, Timeout: 10}
	owner := processes.Owner{RunID: "first", Workspace: t.TempDir()}
	first, err := m.Start(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	owner.RunID = "queued"
	result := make(chan startResult, 1)
	go func() {
		record, err := m.Start(t.Context(), owner, request)
		result <- startResult{record, err}
	}()
	snapshot := waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
	if snapshot.Waiting[0].Reason != "workspace_limit" {
		t.Fatalf("queued reason = %s", snapshot.Waiting[0].Reason)
	}
	listener := processListener(t)
	otherOwner := processes.Owner{RunID: "other", Workspace: t.TempDir()}
	_, err = m.Start(t.Context(), otherOwner, processRequest(t, listener))
	if err != nil {
		t.Fatal(err)
	}
	other := acceptProcess(t, listener)
	filtered, _ := m.Scheduling(owner.Workspace)
	if len(filtered.Active) != 1 || len(filtered.Waiting) != 1 {
		t.Fatalf("workspace scheduling leaked another owner: %+v", filtered)
	}
	for _, event := range filtered.Recent {
		if event.Entry.Workspace != owner.Workspace {
			t.Fatalf("workspace history leaked another owner: %+v", event)
		}
	}
	if err := m.Cancel(first.ID); err != nil {
		t.Fatal(err)
	}
	if next := receive(t, result); next.err != nil || next.record.Owner != owner {
		t.Fatalf("workspace slot did not reach queued child: %+v", next)
	}
	other.alive(t)
}

func TestGuardRechecksCancellationAndCloseJoinsCreator(t *testing.T) {
	for _, how := range []string{"caller", "run", "close", "guard-error"} {
		t.Run(how, func(t *testing.T) {
			m, directory := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1})
			owner := processes.Owner{RunID: "guarded", Workspace: t.TempDir()}
			request := processes.Start{RequestID: "guarded", Argv: []string{"/bin/cat"}, Timeout: 10}
			entered, resume, unlocked := make(chan struct{}), make(chan struct{}), make(chan struct{})
			resumeGuard := sync.OnceFunc(func() { close(resume) })
			defer resumeGuard()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			denied := errors.New("run admission denied")
			result := make(chan startResult, 1)
			go func() {
				record, err := m.StartGuarded(ctx, owner, request, func() (func(), error) {
					m.List()
					close(entered)
					<-resume
					if how == "guard-error" {
						return nil, denied
					}
					return func() { close(unlocked) }, nil
				})
				result <- startResult{record, err}
			}()
			receive(t, entered)
			want := context.Canceled
			var closed chan error
			switch how {
			case "caller":
				cancel()
			case "run":
				m.CancelRun(owner.RunID)
				want = processes.ErrConflict
			case "close":
				_, changed := m.Scheduling("")
				closed = make(chan error, 1)
				go func() { closed <- m.Close() }()
				receive(t, changed)
				select {
				case err := <-closed:
					t.Fatalf("close passed a creator still holding its grant: %v", err)
				default:
				}
				want = processes.ErrClosed
			case "guard-error":
				want = denied
			}
			resumeGuard()
			if got := receive(t, result); !errors.Is(got.err, want) {
				t.Fatalf("guard cancellation = %v, want %v", got.err, want)
			}
			if how != "guard-error" {
				receive(t, unlocked)
			}
			if closed != nil {
				if err := receive(t, closed); err != nil {
					t.Fatal(err)
				}
			}
			snapshot, _ := m.Scheduling("")
			files, err := os.ReadDir(directory)
			if err != nil || len(files) != 0 || len(m.List()) != 0 || len(snapshot.Active) != 0 {
				t.Fatalf("rejected guard retained a process, journal or grant: %v %+v %+v %v", files, m.List(), snapshot, err)
			}
		})
	}
}

func TestLegacyProcessConstructorRetainsImmediateLimits(t *testing.T) {
	m := manager(t)
	snapshot, _ := m.Scheduling("")
	if snapshot.Limits != (admission.Limits{Total: 64, PerWorkspace: 64}) {
		t.Fatalf("legacy admission limits changed: %+v", snapshot.Limits)
	}
}
