package processes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/store/recordlog"
)

func quarantineRecord(id, workspace string) Record {
	return Record{ID: id, State: Completed,
		Owner:   Owner{RunID: id + "-run", SessionID: "session", Workspace: workspace},
		Request: Start{RequestID: id + "-start", Argv: []string{"/bin/cat"}, Timeout: 10}}
}

func processLine(t *testing.T, event Event) []byte {
	t.Helper()
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func TestProcessQuarantinePreservesCompleteCorruptionAcrossReopen(t *testing.T) {
	for _, kind := range []string{"json", "sequence", "first-sequence", "filename", "owner", "request", "event-id", "opaque-first", "missing-owner", "missing-id"} {
		t.Run(kind, func(t *testing.T) {
			directory := t.TempDir()
			record := quarantineRecord("broken", t.TempDir())
			first := Event{Sequence: 1, Kind: "state", Process: &record}
			body := processLine(t, first)
			code, sequence, attributed := problemInvalidJSON, uint64(2), true
			switch kind {
			case "json":
				body = append(body, []byte("{\"malformed-secret-value\":\n")...)
			case "sequence":
				body = append(body, processLine(t, Event{Sequence: 9, Kind: "future"})...)
				code = problemSequenceGap
			case "first-sequence":
				first.Sequence = 9
				body = processLine(t, first)
				code, sequence, attributed = problemSequenceGap, 1, false
			case "filename":
				record.ID = "different"
				body = processLine(t, first)
				code, sequence, attributed = problemIdentityMismatch, 1, false
			case "owner", "request":
				changed := record
				if kind == "owner" {
					changed.Owner.Workspace = t.TempDir()
				} else {
					changed.Request.RequestID = "different"
				}
				body = append(body, processLine(t, Event{Sequence: 2, Kind: "state", Process: &changed})...)
				code, attributed = problemIdentityMismatch, false
			case "event-id":
				body = append(body, processLine(t, Event{Sequence: 2, Kind: "future", ProcessID: "different"})...)
				code, attributed = problemIdentityMismatch, false
			case "opaque-first":
				body = processLine(t, Event{Sequence: 1, Kind: "future", Data: []byte("malformed-secret-value")})
				code, sequence, attributed = problemAdmissionMissing, 1, false
			case "missing-owner":
				record.Owner.RunID = ""
				body = processLine(t, first)
				code, sequence, attributed = problemAdmissionMissing, 1, false
			case "missing-id":
				record.ID = ""
				body = processLine(t, first)
				code, sequence, attributed = problemAdmissionMissing, 1, false
			}
			body = append(body, []byte("{\"uncommitted-secret-tail\"")...)
			path := filepath.Join(directory, "broken.jsonl")
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				m, err := New(t.Context(), directory)
				if err != nil {
					t.Fatal(err)
				}
				problems := m.Problems()
				if len(problems) != 1 || problems[0].Kind != "process" || problems[0].ID != "broken" ||
					problems[0].File != path || problems[0].Code != code || problems[0].Sequence != sequence ||
					problems[0].Attributed != attributed || len(m.List()) != 0 || len(m.starts) != 0 {
					t.Fatalf("quarantine classification changed: %+v usable=%+v", problems, m.List())
				}
				problem := problems[0]
				if attributed {
					if problem.Workspace != record.Owner.Workspace || problem.RequestID != record.Request.RequestID ||
						problem.OwnerRunID != record.Owner.RunID || problem.SessionID != record.Owner.SessionID {
						t.Fatalf("validated admission attribution lost: %+v", problem)
					}
				} else if problem.Workspace != "" || problem.RequestID != "" || problem.OwnerRunID != "" || problem.SessionID != "" {
					t.Fatalf("conflicting or missing admission was attributed: %+v", problem)
				}
				if err := m.Close(); err != nil {
					t.Fatal(err)
				}
				actual, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(actual, body) {
					t.Fatalf("quarantine modified or removed original bytes: %v", err)
				}
			}
			if _, err := loadSession(path); err == nil {
				t.Fatal("corrupt load unexpectedly succeeded")
			} else if corruption, ok := err.(*recordlog.Corruption); !ok || strings.Contains(corruption.Error(), "secret") {
				t.Fatalf("loader did not return a safe direct corruption: %T %v", err, err)
			}
		})
	}
}

func TestProcessQuarantineHoldsOnlyAffectedWorkspaceAndReservesRetry(t *testing.T) {
	directory, held, other := t.TempDir(), t.TempDir(), t.TempDir()
	broken := quarantineRecord("broken", held)
	brokenBytes := append(processLine(t, Event{Sequence: 1, Kind: "state", Process: &broken}), []byte("{bad-json}\n")...)
	if err := os.WriteFile(filepath.Join(directory, "broken.jsonl"), brokenBytes, 0600); err != nil {
		t.Fatal(err)
	}
	intact := quarantineRecord("intact", held)
	input := Input{RequestID: "accepted-input", Data: []byte("accepted")}
	intactBytes := append(processLine(t, Event{Sequence: 1, Kind: "state", Process: &intact}),
		processLine(t, Event{Sequence: 2, Kind: "input_queued", Input: &input})...)
	if err := os.WriteFile(filepath.Join(directory, "intact.jsonl"), intactBytes, 0600); err != nil {
		t.Fatal(err)
	}
	running := quarantineRecord("running", other)
	running.State = Running
	if err := os.WriteFile(filepath.Join(directory, "running.jsonl"), processLine(t, Event{Sequence: 1, Kind: "state", Process: &running}), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := New(t.Context(), directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	if state, _, err := m.Status(running.ID); err != nil || state.State != Interrupted || state.PID != 0 {
		t.Fatalf("intact running process replayed or disappeared: %+v %v", state, err)
	}
	if receipt, err := m.Write(t.Context(), intact.ID, input); err != nil || receipt.Sequence != 2 {
		t.Fatalf("held workspace lost an accepted receipt: %+v %v", receipt, err)
	}
	if receipt, err := m.Start(t.Context(), intact.Owner, intact.Request); err != nil || receipt.ID != intact.ID {
		t.Fatalf("held workspace lost an accepted start: %+v %v", receipt, err)
	}
	for _, owner := range []Owner{broken.Owner, {RunID: broken.Owner.RunID, Workspace: other}, {RunID: "new-run", Workspace: held}} {
		if _, err := m.Start(t.Context(), owner, broken.Request); !errors.Is(err, ErrQuarantined) {
			t.Fatalf("quarantined retry or workspace executed: owner=%+v error=%v", owner, err)
		}
	}
	m.CancelRun(broken.Owner.RunID)
	if _, err := m.Start(t.Context(), broken.Owner, broken.Request); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("run cancellation erased quarantine identity: %v", err)
	}
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 3 || len(m.List()) != 2 {
		t.Fatalf("quarantined start created a journal or process: %v %v", files, err)
	}
	request := Start{RequestID: "allowed", Argv: []string{"/bin/sh", "-c", "printf AVAILABLE"}, Timeout: 10}
	created, err := m.Start(t.Context(), Owner{RunID: "allowed-run", Workspace: other}, request)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		state, changed, err := m.Status(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if state.State != Running {
			if state.State != Completed {
				t.Fatalf("other workspace was held: %+v", state)
			}
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal("other workspace did not finish")
		}
	}
	view, _, err := m.Snapshot(created.ID, 0)
	var output []byte
	for _, event := range view.Events {
		output = append(output, event.Data...)
	}
	if err != nil || string(output) != "AVAILABLE" {
		t.Fatalf("other workspace process did not execute: %q %v", output, err)
	}
}
