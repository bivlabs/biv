package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCorruptIndividualJournalDoesNotBlockUnrelatedWorkspace(t *testing.T) {
	for _, brokenKind := range []string{"run", "process"} {
		t.Run(brokenKind, func(t *testing.T) {
			directory := t.TempDir()
			healthyWorkspace, brokenWorkspace := t.TempDir(), t.TempDir()
			for _, folder := range []string{"runs", "processes"} {
				if err := os.MkdirAll(filepath.Join(directory, folder), 0700); err != nil {
					t.Fatal(err)
				}
			}
			request := Request{RequestID: "healthy-request", Workspace: healthyWorkspace,
				Provider: provider.OpenAI, Auth: provider.OAuth, Model: "fixture", Mode: "work",
				Prompt: "recorded only", MaxTurns: 1, MaxTokens: 16, Timeout: 10}
			healthy := Run{ID: "healthy", SessionID: "healthy-session", SessionIndex: 1, State: Completed, Request: request}
			healthyRaw, err := json.Marshal(Event{Sequence: 1, RunID: healthy.ID, Kind: "state", Run: &healthy})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "runs", "healthy.jsonl"), append(healthyRaw, '\n'), 0600); err != nil {
				t.Fatal(err)
			}
			var brokenRaw []byte
			var brokenPath string
			if brokenKind == "run" {
				request.RequestID, request.Workspace = "broken-request", brokenWorkspace
				broken := Run{ID: "z-broken", SessionID: "broken-session", SessionIndex: 1, State: Running, Request: request}
				brokenRaw, err = json.Marshal(Event{Sequence: 1, RunID: broken.ID, Kind: "state", Run: &broken})
				brokenPath = filepath.Join(directory, "runs", "z-broken.jsonl")
			} else {
				broken := processes.Record{ID: "z-broken", State: processes.Running,
					Owner:   processes.Owner{RunID: "broken-run", Workspace: brokenWorkspace},
					Request: processes.Start{RequestID: "broken-process", Argv: []string{"must-not-execute"}, Timeout: 10}}
				brokenRaw, err = json.Marshal(processes.Event{Sequence: 1, ProcessID: broken.ID, Kind: "state", Process: &broken})
				brokenPath = filepath.Join(directory, "processes", "z-broken.jsonl")
			}
			if err != nil {
				t.Fatal(err)
			}
			brokenRaw = append(brokenRaw, []byte("\n{\"sequence\":2,\"broken\":\n")...)
			if err := os.WriteFile(brokenPath, brokenRaw, 0600); err != nil {
				t.Fatal(err)
			}
			preservedPath, removed := "", false
			t.Cleanup(func() {
				if removed {
					return
				}
				preserved, err := os.ReadFile(brokenPath)
				if errors.Is(err, os.ErrNotExist) && preservedPath != "" {
					preserved, err = os.ReadFile(preservedPath)
				}
				if err != nil || !bytes.Equal(preserved, brokenRaw) {
					t.Errorf("committed corruption was changed or discarded: %v", err)
				}
			})
			engine, err := newTestEngine(t, t.Context(), Config{Directory: directory})
			if err != nil {
				t.Fatalf("one corrupt %s journal blocked an unrelated workspace: %v", brokenKind, err)
			}
			t.Cleanup(func() {
				if err := engine.Close(); err != nil {
					t.Error(err)
				}
			})
			actual, _, err := engine.Status(healthy.ID)
			if err != nil || actual.State != Completed || actual.Request.Workspace != healthyWorkspace {
				t.Fatalf("unrelated completed history was not available: %+v, %v", actual, err)
			}
			holds := engine.WorkspaceHolds(brokenWorkspace)
			if !holds.Held || len(holds.Holds) != 1 || holds.Holds[0].Kind != brokenKind || holds.Holds[0].ID != "z-broken" {
				t.Fatalf("holds did not name the damaged record: %+v", holds)
			}
			receipt, err := engine.ReleaseRecovery(RecoveryReleaseRequest{RequestID: "release", Workspace: brokenWorkspace,
				Kind: brokenKind, ID: "z-broken", OwnerInput: &OwnerInput{}}, "owner")
			sum := sha256.Sum256(brokenRaw)
			if err != nil || receipt.Held || receipt.Release.SHA256 != hex.EncodeToString(sum[:]) ||
				receipt.Release.File != filepath.Join(filepath.Base(filepath.Dir(brokenPath)), "z-broken.jsonl") {
				t.Fatalf("release receipt: %+v %v", receipt, err)
			}
			preservedPath = filepath.Join(directory, receipt.Release.Preserved)
			reserved := func(stage string) {
				t.Helper()
				var err error
				if brokenKind == "run" {
					_, _, err = engine.Status("z-broken")
				} else {
					_, _, err = engine.Processes.Status("z-broken")
				}
				if !errors.Is(err, ErrQuarantined) {
					t.Fatalf("%s: the released record's ID became usable: %v", stage, err)
				}
				if err := engine.CheckExecutionWorkspace(brokenWorkspace); err != nil {
					t.Fatalf("%s: the released record still holds its workspace: %v", stage, err)
				}
				if len(engine.Recovery()) != 0 || len(engine.Processes.Problems()) != 0 {
					t.Fatalf("%s: the released record is still a held problem", stage)
				}
			}
			reserved("released")
			restart := func(stage string) []ReleasedRecord {
				t.Helper()
				if err := engine.Close(); err != nil {
					t.Fatal(err)
				}
				engine, err = newTestEngine(t, t.Context(), Config{Directory: directory})
				if err != nil {
					t.Fatalf("%s: a released record stopped the engine: %v", stage, err)
				}
				reserved(stage)
				return engine.Releases()
			}
			if records := restart("restart"); len(records) != 1 || records[0].ReleaseState != (ReleaseState{}) {
				t.Fatalf("restart lost the release: %+v", records)
			}
			if err := os.Rename(preservedPath, brokenPath); err != nil {
				t.Fatal(err)
			}
			if records := restart("interrupted move"); records[0].ReleaseState != (ReleaseState{}) {
				t.Fatalf("interrupted move was reported instead of finished: %+v", records)
			}
			if _, err := os.Stat(brokenPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("startup left the interrupted move unfinished: %v", err)
			}
			if err := os.WriteFile(brokenPath, brokenRaw, 0600); err != nil {
				t.Fatal(err)
			}
			if records := restart("reappeared"); records[0].Reappeared != receipt.Release.File {
				t.Fatalf("a released record back in place was not reported: %+v", records)
			}
			removed = true
			if err := errors.Join(os.Remove(brokenPath), os.Remove(preservedPath)); err != nil {
				t.Fatal(err)
			}
			if records := restart("preserved missing"); !records[0].PreservedMissing {
				t.Fatalf("a missing preserved copy was not reported: %+v", records)
			}
		})
	}
}
