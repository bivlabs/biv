package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestSourceContextRendersTheOriginalAnswerAndLeavesThePromptAlone(t *testing.T) {
	input := request(t)
	unreferenced := input
	unreferenced.SourceContext = true
	if _, err := core.ParseRequest(unreferenced); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("source context without a source was accepted: %v", err)
	}
	var referencing atomic.Bool
	seen := make(chan provider.Input, 1)
	engine := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		if referencing.Load() {
			select {
			case seen <- in:
			default:
			}
			return provider.Turn{Text: "built"}, nil
		}
		return provider.Turn{Text: "plan-answer-42 with \"quotes\"\nand a second line"}, nil
	}})
	source, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	final := completed(t, engine, source.ID)
	answer := runEvent(t, engine, source.ID, func(e core.Event) bool {
		return e.Message != nil && e.Message.Role == provider.Assistant
	})
	referencing.Store(true)
	build := input
	build.RequestID, build.Prompt = "build", "the user's words"
	build.SourceRunID, build.SourceSequence, build.SourceContext = source.ID, final.Sequence, true
	run, err := engine.Submit(t.Context(), build)
	if err != nil {
		t.Fatal(err)
	}
	if done := completed(t, engine, run.ID); done.State != core.Completed {
		t.Fatalf("referencing run did not complete: %+v", done)
	}
	in := <-seen
	at := strings.Index(in.System, core.SourceContextHeader)
	if at < 0 {
		t.Fatal("the model did not receive the referenced answer")
	}
	record, _, _ := strings.Cut(in.System[at+len(core.SourceContextHeader):], "\n")
	var got struct {
		RunID    core.RunID `json:"run_id"`
		Sequence uint64     `json:"sequence"`
		Content  string     `json:"content"`
	}
	if err := json.Unmarshal([]byte(record), &got); err != nil {
		t.Fatal(err)
	}
	if got.RunID != source.ID || got.Sequence != answer.Sequence || got.Content != answer.Message.Content {
		t.Fatalf("rendered %+v, want event %d of %s", got, answer.Sequence, source.ID)
	}
	if last := in.Messages[len(in.Messages)-1]; last.Role != provider.User || last.Content != "the user's words" {
		t.Fatalf("prompt was changed: %+v", last)
	}
	empty := input
	empty.RequestID, empty.Prompt = "empty", "nothing to cite"
	empty.SourceRunID, empty.SourceSequence, empty.SourceContext = source.ID, 1, true
	run, err = engine.Submit(t.Context(), empty)
	if err != nil {
		t.Fatal(err)
	}
	if failed := completed(t, engine, run.ID); failed.State != core.Failed || failed.Failure == nil ||
		failed.Failure.Category != "invalid_input" {
		t.Fatalf("a source prefix without an answer was not refused: %+v", failed)
	}
}
