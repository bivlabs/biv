package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkspaceAdmissionIsPinnedBeforeExecutionAndAcrossRestart(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "existing"}[existing], func(t *testing.T) {
			input := request(t)
			input.Mode, input.ObserveWorkspace = "plan", true
			if existing {
				if err := os.WriteFile(filepath.Join(input.Workspace, "prior.txt"), []byte("existing project"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			seen := make(chan core.WorkspaceInspection, 1)
			config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
				Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{
					func(_ context.Context, in provider.Input) (provider.Turn, error) {
						calls.Add(1)
						parts := strings.Split(in.System, core.WorkspaceEntryHeader)
						if len(parts) != 2 {
							t.Error("admission data missing from actual model input")
							return provider.Turn{Text: "missing observation"}, nil
						}
						var entry struct {
							Observation  core.WorkspaceInspection `json:"observation"`
							SessionIndex int                      `json:"session_index"`
							Delegated    bool                     `json:"delegated"`
						}
						if err := json.Unmarshal([]byte(parts[1]), &entry); err != nil {
							t.Error(err)
						}
						if entry.SessionIndex != 1 || entry.Delegated {
							t.Errorf("wrong session entry: %+v", entry)
						}
						seen <- entry.Observation
						return provider.Turn{Text: "entry observed"}, nil
					}}}}
			engine, err := newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if engine != nil {
					if err := engine.Close(); err != nil {
						t.Error(err)
					}
				}
			})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("entry run failed: %+v", final)
			}
			var observation core.WorkspaceInspection
			select {
			case observation = <-seen:
			default:
				t.Fatal("model did not observe the admitted workspace")
			}
			wantKind, wantEntries := "empty", 0
			if existing {
				wantKind, wantEntries = "existing", 1
			}
			if observation.Kind != wantKind || observation.Entries != wantEntries ||
				observation.Workspace != input.Workspace || !observation.Complete {
				t.Fatalf("wrong workspace entry: %+v", observation)
			}
			if err := os.WriteFile(filepath.Join(input.Workspace, "later.txt"), []byte("later change"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := engine.Close(); err != nil {
				t.Fatal(err)
			}
			engine = nil
			engine, err = newTestEngine(t, t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			repeated, err := engine.Submit(t.Context(), input)
			if err != nil || repeated.ID != run.ID || calls.Load() != 1 {
				t.Fatalf("retry repeated work: %+v %v calls=%d", repeated, err, calls.Load())
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil || len(events) == 0 || events[0].WorkspaceEntry == nil ||
				!reflect.DeepEqual(*events[0].WorkspaceEntry, observation) || events[0].Kind != "state" {
				t.Fatalf("retry/restart changed the original admission: %v %+v", err, events)
			}
		})
	}
}
