package core_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestObservedCommandProgressCountsPreEffectFailuresAndPermitsGroundedCorrection(t *testing.T) {
	for _, corrected := range []bool{false, true} {
		t.Run(fmt.Sprint("corrected-", corrected), func(t *testing.T) {
			input := request(t)
			input.Mode, input.AllowExec, input.MaxTurns = "work", true, 6
			if err := os.Mkdir(filepath.Join(input.Workspace, "cache"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(input.Workspace, "rules.txt"), []byte("The build writes generated outputs under cache/.\n"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"cache/a", "cache/b"} {
				f, err := os.Create(filepath.Join(input.Workspace, path))
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(33 << 20); err != nil {
					t.Fatal(err)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
			}
			var calls atomic.Int32
			var basis uint64
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				n := calls.Add(1)
				if n == 1 {
					offered := false
					readingReceipt := false
					for _, tool := range in.Tools {
						if tool.Name == "run_command" {
							offered = strings.Contains(string(tool.Parameters), `"observe"`) &&
								strings.Contains(tool.Description, "result_sequence") && strings.Contains(tool.Description, "never guess")
						}
						if tool.Name == "read_file" {
							readingReceipt = strings.Contains(tool.Description, "result_sequence") &&
								strings.Contains(tool.Description, "never guess")
						}
					}
					if !offered || !readingReceipt {
						return provider.Turn{}, fmt.Errorf("command observation or exact reading-receipt guidance was not offered")
					}
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "basis", Name: "read_file",
						Arguments: json.RawMessage(`{"path":"rules.txt","offset_bytes":0,"limit_bytes":100}`)}}}, nil
				}
				last := in.Messages[len(in.Messages)-1]
				if n == 2 {
					var page struct {
						Sequence uint64 `json:"result_sequence"`
					}
					if last.IsError || json.Unmarshal([]byte(last.Content), &page) != nil || page.Sequence == 0 {
						return provider.Turn{}, fmt.Errorf("model cannot cite its read result: %s", last.Content)
					}
					basis = page.Sequence
				} else if n <= 4 {
					var rejected struct {
						Kind     string `json:"kind"`
						Sequence uint64 `json:"sequence"`
					}
					if !last.IsError || json.Unmarshal([]byte(last.Content), &rejected) != nil ||
						rejected.Kind != "command_observation_rejected" || rejected.Sequence == 0 {
						return provider.Turn{}, fmt.Errorf("pre-effect rejection lost structured reason: %s", last.Content)
					}
				} else {
					if !corrected || last.IsError {
						return provider.Turn{}, fmt.Errorf("unchanged admission loop continued or correction failed: %s", last.Content)
					}
					return provider.Turn{Text: "The evidenced alternative executed once."}, nil
				}
				plan := map[string]any{"required_inputs": []string{"rules.txt"}}
				if corrected && n == 4 {
					plan["artifact_paths"] = []string{"cache"}
				}
				observe := map[string]any{"paths": []string{"."}, "graph_plan": plan, "basis_sequences": []uint64{basis}}
				args, err := json.Marshal(map[string]any{
					"argv": []string{"/bin/sh", "-c", "printf done > marker"}, "timeout_seconds": n + 1, "observe": observe,
				})
				return provider.Turn{ToolCalls: []provider.ToolCall{{ID: fmt.Sprintf("attempt-%d", n), Name: "run_command", Arguments: args}}}, err
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			final := completed(t, engine, run.ID)
			if corrected {
				if final.State != core.Completed || calls.Load() != 5 {
					t.Fatalf("grounded correction failed: %+v calls=%d", final, calls.Load())
				}
			} else if final.State != core.Failed || final.Failure == nil || final.Failure.Category != "no_progress" || calls.Load() != 4 {
				t.Fatalf("cosmetic retries bypassed admission progress: %+v calls=%d", final, calls.Load())
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			started, failures := 0, 0
			for _, event := range events {
				switch event.Kind {
				case "workspace_baseline":
					t.Fatal("ordinary command created a global baseline")
				case "command_started":
					started++
				case "command_admission_failed":
					failures++
					if event.GraphAdmission == nil || event.GraphAdmission.ExecutionStarted {
						t.Fatal("preflight failure claimed process execution")
					}
				}
				if event.Sequence == basis {
					var page struct {
						Sequence uint64 `json:"result_sequence"`
					}
					if event.Message == nil || json.Unmarshal([]byte(event.Message.Content), &page) != nil ||
						page.Sequence != event.Sequence {
						t.Fatal("model basis was not its exact committed result")
					}
				}
			}
			wantStarts, wantFailures := 0, 3
			if corrected {
				wantStarts, wantFailures = 1, 2
			}
			if started != wantStarts || failures != wantFailures {
				t.Fatalf("execution/progress counts: starts=%d failures=%d", started, failures)
			}
			data, err := os.ReadFile(filepath.Join(input.Workspace, "marker"))
			if corrected && (err != nil || string(data) != "done") || !corrected && !os.IsNotExist(err) {
				t.Fatalf("wrong process effects: %q %v", data, err)
			}
		})
	}
}

func TestObservedCopyKeepsDestinationInSourceEvidence(t *testing.T) {
	for _, artifact := range []string{"", "night.txt"} {
		t.Run("artifact-"+artifact, func(t *testing.T) {
			input := request(t)
			input.Mode, input.AllowExec, input.MaxTurns = "work", true, 3
			const original = "ALPHA\n"
			if err := os.WriteFile(filepath.Join(input.Workspace, "route.txt"), []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
				switch calls.Add(1) {
				case 1:
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file",
						Arguments: json.RawMessage(`{"path":"route.txt","offset_bytes":0,"limit_bytes":100}`)}}}, nil
				case 2:
					last := in.Messages[len(in.Messages)-1]
					var page struct {
						Sequence uint64 `json:"result_sequence"`
					}
					if last.IsError || json.Unmarshal([]byte(last.Content), &page) != nil || page.Sequence == 0 {
						return provider.Turn{}, fmt.Errorf("missing source reading receipt: %s", last.Content)
					}
					artifacts := []string{}
					if artifact != "" {
						artifacts = append(artifacts, artifact)
					}
					args, err := json.Marshal(map[string]any{
						"argv": []string{"cp", "route.txt", "night.txt"},
						"observe": map[string]any{
							"paths": []string{"route.txt", "night.txt"},
							"graph_plan": map[string]any{
								"required_inputs": []string{"route.txt"}, "artifact_paths": artifacts,
							},
							"basis_sequences": []uint64{page.Sequence},
						},
					})
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "copy", Name: "run_command", Arguments: args}}}, err
				default:
					last := in.Messages[len(in.Messages)-1]
					if last.IsError != (artifact != "") {
						return provider.Turn{}, fmt.Errorf("unexpected copy outcome: %s", last.Content)
					}
					return provider.Turn{Text: "The copy outcome is recorded."}, nil
				}
			}})
			run, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			if final := completed(t, engine, run.ID); final.State != core.Completed {
				t.Fatalf("copy boundary failed: %+v", final)
			}
			data, err := os.ReadFile(filepath.Join(input.Workspace, "route.txt"))
			if err != nil || string(data) != original {
				t.Fatalf("copy changed its source: %q %v", data, err)
			}
			data, err = os.ReadFile(filepath.Join(input.Workspace, "night.txt"))
			if artifact == "" && (err != nil || string(data) != original) || artifact != "" && !os.IsNotExist(err) {
				t.Fatalf("wrong destination effect: %q %v", data, err)
			}
			_, events, _, err := engine.Snapshot(run.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			started, finished := 0, 0
			for _, event := range events {
				if event.Kind == "command_started" {
					started++
				}
				if event.Kind == "command_finished" {
					finished++
					if event.Command == nil || event.Command.After == nil ||
						!event.Command.After.Complete || len(event.Command.After.Entries) != 2 {
						t.Fatalf("copy lost source/destination evidence: %+v", event.Command)
					}
					for _, entry := range event.Command.After.Entries {
						if entry.Kind != "file" || entry.Size != int64(len(original)) {
							t.Fatalf("copy operand was not retained as source: %+v", entry)
						}
					}
				}
			}
			want := 1
			if artifact != "" {
				want = 0
			}
			if started != want || finished != want {
				t.Fatalf("copy launches: started=%d finished=%d want=%d", started, finished, want)
			}
		})
	}
}
