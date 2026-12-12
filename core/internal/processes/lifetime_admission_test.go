package processes_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core/admission"
	"github.com/bivlabs/biv/core/internal/processes"
)

func TestQueueTimeDoesNotConsumeProcessExecutionTimeout(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	owner := processes.Owner{RunID: "run", Workspace: t.TempDir()}
	holder, err := m.Start(t.Context(), owner,
		processes.Start{RequestID: "holder", Argv: []string{"/bin/cat"}, Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan startResult, 1)
	go func() {
		record, err := m.Start(t.Context(), owner,
			processes.Start{RequestID: "queued", Argv: []string{"/bin/cat"}, Timeout: 1})
		result <- startResult{record, err}
	}()
	waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
	elapsed, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	<-elapsed.Done()
	if _, err := m.Write(t.Context(), holder.ID, processes.Input{RequestID: "eof", EOF: true}); err != nil {
		t.Fatal(err)
	}
	accepted := receive(t, result)
	if accepted.err != nil {
		t.Fatalf("queue consumed execution timeout: %v", accepted.err)
	}
	if _, err := m.Write(t.Context(), accepted.record.ID, processes.Input{RequestID: "eof", EOF: true}); err != nil {
		t.Fatal(err)
	}
	view := observe(t, m, accepted.record.ID, func(v processes.View) bool { return v.Process.State != processes.Running })
	if view.Process.State != processes.Completed {
		t.Fatalf("accepted execution did not receive its timeout budget: %+v", view.Process)
	}
}

func TestCloseJoinsPipeGroupAndQueuedCreatorBeforeDraining(t *testing.T) {
	m, _ := admissionManager(t, admission.Limits{Total: 1, PerWorkspace: 1, QueueTotal: 1, QueuePerWorkspace: 1})
	listener := processListener(t)
	owner := processes.Owner{RunID: "run", Workspace: t.TempDir()}
	request := processRequest(t, listener)
	record, err := m.Start(t.Context(), owner, request)
	if err != nil {
		t.Fatal(err)
	}
	leader := acceptProcess(t, listener)
	leader.command(t, "spawn")
	descendant := acceptProcess(t, listener)
	if _, err := m.Write(t.Context(), record.ID,
		processes.Input{RequestID: "blocked-input", Data: bytes.Repeat([]byte("x"), 64<<10)}); err != nil {
		t.Fatal(err)
	}
	request.RequestID = "queued"
	result := make(chan startResult, 1)
	go func() {
		record, err := m.Start(t.Context(), owner, request)
		result <- startResult{record, err}
	}()
	waitScheduling(t, m, func(s admission.Snapshot) bool { return len(s.Waiting) == 1 })
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	if err := receive(t, closed); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, result); !errors.Is(got.err, processes.ErrClosed) {
		t.Fatalf("queued creator survived close: %+v", got)
	}
	for _, peer := range []processPeer{leader, descendant} {
		var pid int
		if err := peer.decoder.Decode(&pid); !errors.Is(err, io.EOF) {
			t.Fatalf("close left a group member alive: %v", err)
		}
	}
	snapshot, _ := m.Scheduling("")
	if len(snapshot.Active) != 0 || len(snapshot.Waiting) != 0 {
		t.Fatalf("close left process admission owned: %+v", snapshot)
	}
	terminal, _, err := m.Status(record.ID)
	if err != nil || terminal.State != processes.Cancelled {
		t.Fatalf("close lost terminal journal receipt: %+v %v", terminal, err)
	}
}
