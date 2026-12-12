package processes_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
)

func alive(t *testing.T, m *processes.Manager, id string) error {
	t.Helper()
	_, err := m.Write(t.Context(), id, processes.Input{RequestID: "probe", Data: []byte("x")})
	return err
}

func TestKeepIsRecordedReloadedAndPartOfRetransmission(t *testing.T) {
	directory := t.TempDir()
	m, err := processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	owner := processes.Owner{RunID: "run", SessionID: "session", Workspace: workspace}
	kept := processes.Start{RequestID: "kept", Argv: []string{"/bin/cat"}, Timeout: 20, Keep: true}
	record, err := m.Start(t.Context(), owner, kept)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := json.Marshal(record); err != nil || !strings.Contains(string(data), `"keep":true`) {
		t.Fatalf("record does not show keep: %s %v", data, err)
	}
	changed := kept
	changed.Keep = false
	if _, err := m.Start(t.Context(), owner, changed); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("a retransmission without keep matched the kept start: %v", err)
	}
	if again, err := m.Start(t.Context(), owner, kept); err != nil || again.ID != record.ID {
		t.Fatalf("an identical retransmission did not return the record: %+v %v", again, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := processes.New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	if list := reopened.List(); len(list) != 1 || !list[0].Request.Keep {
		t.Fatalf("keep was not reloaded: %+v", list)
	}
}

func TestEndRunStopsOnlyTheRunsProcessesWithoutKeep(t *testing.T) {
	m := manager(t)
	workspace := t.TempDir()
	owner := processes.Owner{RunID: "ended", SessionID: "session", Workspace: workspace}
	start := func(owner processes.Owner, id string, keep bool) processes.Record {
		t.Helper()
		record, err := m.Start(t.Context(), owner, processes.Start{RequestID: id, Argv: []string{"/bin/cat"}, Timeout: 20, Keep: keep})
		if err != nil {
			t.Fatal(err)
		}
		return record
	}
	kept, plain := start(owner, "kept", true), start(owner, "plain", false)
	other := start(processes.Owner{RunID: "other", SessionID: "session", Workspace: workspace}, "plain", false)
	m.EndRun("ended")
	if err := alive(t, m, plain.ID); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("a process without keep outlived its run: %v", err)
	}
	if err := alive(t, m, kept.ID); err != nil {
		t.Fatalf("a kept process stopped with its run: %v", err)
	}
	if err := alive(t, m, other.ID); err != nil {
		t.Fatalf("another run's process stopped: %v", err)
	}
	if view := observe(t, m, plain.ID, func(v processes.View) bool { return v.Process.State != processes.Running }); view.Process.State != processes.Cancelled {
		t.Fatalf("stopped process ended as %+v", view.Process)
	}
}

func TestAStartRacingTheRunsEndLeavesNothingRunning(t *testing.T) {
	m := manager(t)
	owner := processes.Owner{RunID: "racing", SessionID: "session", Workspace: t.TempDir()}
	ending := func() (func(), error) {
		m.EndRun("racing")
		return func() {}, nil
	}
	_, err := m.StartGuarded(t.Context(), owner, processes.Start{RequestID: "plain", Argv: []string{"/bin/cat"}, Timeout: 20}, ending)
	if !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("a start racing its run's end was accepted: %v", err)
	}
	if _, err := m.Start(t.Context(), owner, processes.Start{RequestID: "later", Argv: []string{"/bin/cat"}, Timeout: 20}); !errors.Is(err, processes.ErrConflict) {
		t.Fatalf("a start after its run ended was accepted: %v", err)
	}
	for _, record := range m.List() {
		if !record.Request.Keep {
			t.Fatalf("a process without keep was left behind: %+v", record)
		}
	}
	kept, err := m.Start(t.Context(), owner, processes.Start{RequestID: "kept", Argv: []string{"/bin/cat"}, Timeout: 20, Keep: true})
	if err != nil || alive(t, m, kept.ID) != nil {
		t.Fatalf("a kept start was refused after the end: %v", err)
	}
}
