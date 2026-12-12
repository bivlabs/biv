package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func workCandidate(kind, summary string) *provider.WorkDisposition {
	return &provider.WorkDisposition{Kind: kind, SummaryQuote: summary, Remaining: []provider.WorkRemaining{},
		Decisions: []provider.WorkDecision{}, Evidence: []provider.WorkEvidence{}}
}

func workResult(t *testing.T, engine *core.Engine, id core.RunID) (core.Run, []core.Event, *core.WorkDisposition, uint64) {
	t.Helper()
	run := completed(t, engine, id)
	if run.State != core.Completed {
		t.Fatalf("ordinary execution did not complete: %+v", run)
	}
	_, events, _, err := engine.Snapshot(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Audit != nil && event.Audit.WorkDisposition != nil {
			return run, events, event.Audit.WorkDisposition, event.Sequence
		}
	}
	return run, events, nil, 0
}

func TestWorkDispositionBindsOnlyCurrentPublicAnswerWithoutExtraCalls(t *testing.T) {
	for _, mode := range []string{"work", "plan"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(_ context.Context, input provider.Input) (provider.Turn, error) {
				calls.Add(1)
				if !input.WorkDisposition {
					return provider.Turn{}, fmt.Errorf("ordinary %s work was not negotiated", mode)
				}
				return provider.Turn{Text: "확인: 설명을 마쳤습니다.", WorkDisposition: workCandidate("answered", "설명을 마쳤습니다.")}, nil
			}})
			input := request(t)
			input.Mode, input.WorkDisposition = mode, core.WorkDispositionRequest{Version: 1}

			run, err := engine.Submit(t.Context(), input)

			if err != nil {
				t.Fatal(err)
			}
			_, events, result, sequence := workResult(t, engine, run.ID)
			if result == nil || result.Kind != "answered" || result.Origin != "model" || calls.Load() != 1 {
				t.Fatalf("final result or call count changed: %+v calls=%d", result, calls.Load())
			}
			final := events[result.Final.Sequence-1]
			raw, err := json.Marshal(final)
			if err != nil || result.Final.RunID != run.ID || result.Final.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) ||
				result.Summary.Start != len([]rune("확인: ")) || result.Summary.End != len([]rune("확인: 설명을 마쳤습니다.")) ||
				events[sequence].Run == nil || events[sequence].Run.State != core.Completed ||
				final.Message.Content != "확인: 설명을 마쳤습니다." {
				t.Fatalf("result was not bound to its exact final body/completion: %+v error=%v", result, err)
			}
		})
	}
}

func TestWorkDispositionRejectsOptionalMetadataWithoutFailingPublicAnswer(t *testing.T) {
	for _, scenario := range []string{"missing quote", "ambiguous quote", "foreign evidence", "unapplied decision", "unnegotiated"} {
		t.Run(scenario, func(t *testing.T) {
			candidate := workCandidate("answered", "Answer")
			switch scenario {
			case "missing quote":
				candidate.SummaryQuote = "not in the answer"
			case "foreign evidence":
				candidate.Evidence = []provider.WorkEvidence{{RunID: "foreign", ToolCallID: "write"}}
			case "unapplied decision":
				candidate.Decisions = []provider.WorkDecision{{Source: "owner_input", Quote: "yes"}}
			}
			body := "Answer"
			if scenario == "ambiguous quote" {
				body = "Answer Answer"
			}
			var calls atomic.Int32
			engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return provider.Turn{Text: body, WorkDisposition: candidate}, nil
			}})
			input := request(t)
			if scenario != "unnegotiated" {
				input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
			}

			run, err := engine.Submit(t.Context(), input)

			if err != nil {
				t.Fatal(err)
			}
			_, events, result, _ := workResult(t, engine, run.ID)
			bodies := []string{}
			for _, event := range events {
				if event.Message != nil && event.Message.Role == provider.Assistant {
					bodies = append(bodies, event.Message.Content)
				}
			}
			if result != nil || !reflect.DeepEqual(bodies, []string{body}) || calls.Load() != 1 {
				t.Fatalf("metadata failure changed the public response: result=%+v bodies=%q calls=%d", result, bodies, calls.Load())
			}
		})
	}
}

func TestWorkDispositionRequestShapeKeepsOrdinaryPlanningAndLegacyOmission(t *testing.T) {
	base := request(t)
	raw, err := json.Marshal(base)
	if err != nil || strings.Contains(string(raw), "work_disposition") {
		t.Fatalf("legacy request gained a new field: %s %v", raw, err)
	}
	for _, body := range []string{`null`, `{}`, `{"version":2}`, `{"version":1,"unknown":true}`,
		`{"version":1,"resume":null}`, `{"version":1,"version":1}`,
		`{"version":1,"resume":{"run_id":"x","receipt_sequence":1,"receipt_sha256":"` + strings.Repeat("a", 64) + `"}}`} {
		t.Run(body, func(t *testing.T) {
			encoded := append(append([]byte(nil), raw[:len(raw)-1]...), []byte(`,"work_disposition":`+body+`}`)...)
			var input core.Request
			if err := json.Unmarshal(encoded, &input); err == nil {
				t.Fatalf("invalid explicit optional field became a legacy request: %s", encoded)
			}
		})
	}
	for _, mode := range []string{"work", "plan"} {
		input := base
		input.Mode, input.WorkDisposition = mode, core.WorkDispositionRequest{Version: 1}
		if _, err := core.ParseRequest(input); err != nil {
			t.Fatalf("ordinary %s refused: %v", mode, err)
		}
	}
}
