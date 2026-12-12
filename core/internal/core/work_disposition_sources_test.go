package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkDecisionReferencesOnlyAppliedDirectOwnerInput(t *testing.T) {
	for _, pasted := range []bool{false, true} {
		name := "direct"
		if pasted {
			name = "pasted"
		}
		t.Run(name, func(t *testing.T) {
			candidate := workCandidate("answered", "Explained.")
			candidate.Decisions = []provider.WorkDecision{{Source: "owner_input", Quote: "Please explain."}}
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				return provider.Turn{Text: "Explained.", WorkDisposition: candidate}, nil
			}})
			input := request(t)
			input.Prompt, input.OwnerInput = "Please explain.", &core.OwnerInput{}
			input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
			if pasted {
				input.OwnerInput.Pasted = []memory.Span{{Start: 0, End: len([]rune(input.Prompt))}}
			}

			run, err := engine.Submit(t.Context(), input)

			if err != nil {
				t.Fatal(err)
			}
			_, events, result, _ := workResult(t, engine, run.ID)
			if pasted {
				if result != nil {
					t.Fatalf("pasted text was accepted as direct input: %+v", result)
				}
				return
			}
			if result == nil || len(result.Decisions) != 1 {
				t.Fatalf("direct input reference missing: %+v", result)
			}
			decision := result.Decisions[0]
			raw, err := json.Marshal(events[decision.Ref.Sequence-1])
			if err != nil || decision.Ref.RunID != run.ID || decision.Ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) ||
				decision.Provenance != "owner_screen_declaration" || decision.Field != "text" || decision.Text != input.Prompt {
				t.Fatalf("decision provenance or source digest changed: %+v %v", decision, err)
			}
		})
	}
}

func TestWorkEvidenceBindsActualFileReceiptAndRejectsReusedCallIdentity(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		name := "unique"
		if repeated {
			name = "reused"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				step := calls.Add(1)
				if step == 1 || repeated && step == 2 {
					return provider.Turn{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file",
						Arguments: json.RawMessage(`{"path":"note.txt","content":"saved"}`)}}}, nil
				}
				candidate := workCandidate("completed", "Saved note.")
				candidate.Evidence = []provider.WorkEvidence{{ToolCallID: "write"}}
				return provider.Turn{Text: "Saved note.", WorkDisposition: candidate}, nil
			}})
			input := request(t)
			input.AllowWrite, input.MaxTurns, input.WorkDisposition = true, 3, core.WorkDispositionRequest{Version: 1}

			run, err := engine.Submit(t.Context(), input)

			if err != nil {
				t.Fatal(err)
			}
			_, events, result, _ := workResult(t, engine, run.ID)
			data, err := os.ReadFile(filepath.Join(input.Workspace, "note.txt"))
			if err != nil || string(data) != "saved" {
				t.Fatalf("actual file effect was lost: %q %v", data, err)
			}
			if repeated {
				if result != nil {
					t.Fatalf("reused ID picked an arbitrary effect receipt: %+v", result)
				}
				return
			}
			if result == nil || len(result.Evidence) != 1 {
				t.Fatalf("actual file receipt not bound: %+v", result)
			}
			proof := result.Evidence[0]
			finished := events[proof.Ref.Sequence-1]
			raw, err := json.Marshal(finished)
			if err != nil || proof.Started == nil || proof.Kind != "file_write" || proof.Outcome != "applied" ||
				finished.Kind != "file_write_finished" || finished.File.StartedSequence != proof.Started.Sequence ||
				proof.Ref.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) {
				t.Fatalf("effect proof was fabricated rather than linked: %+v %v", proof, err)
			}
		})
	}
}
