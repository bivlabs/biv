package core_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/evidence"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkResolutionCannotHideUnresolvedEffectsByOmittingEvidence(t *testing.T) {
	for _, scenario := range []string{"unobserved file", "failed then successful command", "unknown tool", "read failure then success", "folded read", "classified command"} {
		t.Run(scenario, func(t *testing.T) {
			input := request(t)
			input.WorkDisposition, input.MaxTurns = core.WorkDispositionRequest{Version: 1}, 3
			if err := os.WriteFile(filepath.Join(input.Workspace, "anchor.txt"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			var tools []provider.ToolCall
			want := ""
			switch scenario {
			case "unobserved file":
				input.AllowWrite, input.Evidence = true, &evidence.Scope{Paths: []string{"anchor.txt"}}
				if err := os.Symlink("anchor.txt", filepath.Join(input.Workspace, "alias.txt")); err != nil {
					t.Fatal(err)
				}
				tools = []provider.ToolCall{{ID: "write", Name: "write_file",
					Arguments: json.RawMessage(`{"path":"alias.txt","content":"actually applied"}`)}}
				want = "file_effect_unresolved"
			case "failed then successful command":
				input.AllowExec = true
				tools = []provider.ToolCall{
					{ID: "failed", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 7"],"timeout_seconds":5}`)},
					{ID: "passed", Name: "run_command", Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 0"],"timeout_seconds":5}`)},
				}
				want = "external_effect_unresolved"
			case "unknown tool":
				tools = []provider.ToolCall{{ID: "unknown", Name: "future_effect", Arguments: json.RawMessage(`{}`)}}
				want = "evidence_incomplete"
			case "folded read":
				tools, _ = readsOf(t, input.Workspace, 600_000)
			case "classified command":
				input.AllowExec = true
				tools = []provider.ToolCall{{ID: "make", Name: "run_command",
					Arguments: json.RawMessage(`{"argv":["/bin/sh","-c","exit 0; make build"],"timeout_seconds":5}`)}}
			default:
				tools = []provider.ToolCall{
					{ID: "missing", Name: "read_file", Arguments: json.RawMessage(`{"path":"missing.txt"}`)},
					{ID: "read", Name: "read_file", Arguments: json.RawMessage(`{"path":"anchor.txt"}`)},
				}
			}
			var calls atomic.Int32
			engine := budgetEngine(t, lookupBackend{window: 200_000, describes: new(atomic.Int32), backend: backend{func(context.Context, provider.Input) (provider.Turn, error) {
				switch calls.Add(1) {
				case 1:
					return provider.Turn{ToolCalls: tools}, nil
				case 2:
					return pendingCandidate(), nil
				default:
					candidate := workCandidate("completed", "The remaining item is complete.")
					candidate.ResolvesQuote = "The remaining item is complete."
					return provider.Turn{Text: "The remaining item is complete.", WorkDisposition: candidate}, nil
				}
			}}})
			original, err := engine.Submit(t.Context(), input)
			if err != nil {
				t.Fatal(err)
			}
			_, sourceEvents, _, _ := workResult(t, engine, original.ID)
			if scenario == "unobserved file" {
				data, err := os.ReadFile(filepath.Join(input.Workspace, "alias.txt"))
				if err != nil || string(data) != "actually applied" ||
					!slices.ContainsFunc(sourceEvents, func(event core.Event) bool { return event.Kind == "file_write_unobserved" }) {
					t.Fatalf("fixture did not produce the actual unobserved write: %q %v", data, err)
				}
			}
			if scenario == "folded read" &&
				(!slices.ContainsFunc(sourceEvents, func(event core.Event) bool { return event.Kind == "tool_results_folded" }) ||
					!slices.ContainsFunc(sourceEvents, func(event core.Event) bool { return event.Kind == "model_window" })) {
				t.Fatal("fixture did not fold the large read by its journaled window")
			}
			if scenario == "failed then successful command" &&
				!slices.ContainsFunc(sourceEvents, func(event core.Event) bool {
					return event.Message != nil && event.Message.ToolCallID == "passed" && !event.Message.IsError
				}) {
				t.Fatal("fixture did not retain the later successful command")
			}
			if scenario == "classified command" &&
				!slices.ContainsFunc(sourceEvents, func(event core.Event) bool { return event.Kind == "action_classified" }) {
				t.Fatal("fixture did not classify the command")
			}
			item := pendingItem(t, engine, input.Workspace)
			input.RequestID, input.WorkDisposition.Resume = "resume", &item.Ref

			run, err := engine.Submit(t.Context(), input)

			if err != nil {
				t.Fatal(err)
			}
			_, _, result, _ := workResult(t, engine, run.ID)
			if result == nil || result.Kind != "completed" || result.Resolution == nil || len(result.Evidence) != 0 ||
				calls.Load() != 3 {
				t.Fatalf("result or ordinary work was blocked: %+v calls=%d", result, calls.Load())
			}
			if want == "" {
				if result.Resolution.State != "reported_resolved" {
					t.Fatalf("%s permanently blocked completion: %+v", scenario, result.Resolution)
				}
			} else {
				if result.Resolution.State != "pending" ||
					!slices.ContainsFunc(result.Resolution.Blockers, func(block core.WorkResolutionBlock) bool { return block.Code == want }) {
					t.Fatalf("omitting evidence hid a real unresolved effect: %+v; want %s", result.Resolution, want)
				}
				if pendingItem(t, engine, input.Workspace).Ref != item.Ref {
					t.Fatal("unconfirmed attempt replaced the original obligation")
				}
			}
		})
	}
}
