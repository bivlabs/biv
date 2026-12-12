package core_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/protocol"
)

const onceAsked = "once-instruction-fixture-9"

func TestOnceHelperInheritsIt(t *testing.T) {
	var seen maskSeen
	e := budgetEngine(t, backend{func(_ context.Context, in provider.Input) (provider.Turn, error) {
		seen.record(in)
		if len(in.Messages) == 1 && in.Messages[0].Content == "delegate" {
			return leadCall("spawn", "task_spawn", `{"request_id":"child","prompt":"read only","mode":"plan","max_turns":1,"timeout_seconds":5}`), nil
		}
		return provider.Turn{Text: "done"}, nil
	}})
	r := request(t)
	r.Prompt, r.MaxTurns, r.MaxTasks, r.TaskTurns = "delegate", 4, 1, 2
	r.Once = &core.OnceInstruction{Text: onceAsked}
	parent := offerRun(t, e, r)
	children := slotChildren(e, parent.ID)
	if parent.State != core.Completed || len(children) != 1 {
		t.Fatalf("delegation: %s, %d children", parent.State, len(children))
	}
	child := children[0]
	if child.Request.Once == nil || child.Request.Once.Text != onceAsked {
		t.Fatalf("child once %+v", child.Request.Once)
	}
	for _, id := range []core.RunID{parent.ID, child.ID} {
		calls := seen.of(id)
		if len(calls) == 0 {
			t.Fatalf("%s made no model call", id)
		}
		for _, in := range calls {
			if !strings.Contains(in.System, onceAsked) {
				t.Fatalf("%s system lacks the instruction", id)
			}
		}
	}
}

func TestOnceParseRefusesWhatNoTurnCanCarry(t *testing.T) {
	for _, text := range []string{"", "two\nlines", " padded", strings.Repeat("a", protocol.MaxTurnInstruction+1)} {
		r := request(t)
		r.Once = &core.OnceInstruction{Text: text}
		if _, err := core.ParseRequest(r); !errors.Is(err, core.ErrInvalid) {
			t.Fatalf("%q: %v", text, err)
		}
	}
	r := request(t)
	r.Once = &core.OnceInstruction{Text: onceAsked}
	if parsed, err := core.ParseRequest(r); err != nil || parsed.Once == nil || parsed.Once.Text != onceAsked {
		t.Fatalf("%+v %v", parsed.Once, err)
	}
}

func TestOnceNeverReachesAMemorySource(t *testing.T) {
	f := newRecordFixture(t)
	run := f.submit(t, func(r *core.Request) {
		r.Prompt, r.OwnerInput, r.Once = "fix the login", &core.OwnerInput{}, &core.OnceInstruction{Text: onceAsked}
	})
	if final := completed(t, f.engine, run.ID); final.State != core.Completed {
		t.Fatalf("source run ended %s: %s", final.State, final.Error)
	}
	_, events, _, err := f.engine.Snapshot(run.ID, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("%d events: %v", len(events), err)
	}
	span := utf8.RuneCountInString(onceAsked)
	for i, ev := range events {
		change := proposed("add", "intent", fmt.Sprintf("intent-once-%d", i), "workspace", "explicit", onceAsked,
			memory.ExtractionSource{RunID: string(run.ID), Sequence: ev.Sequence, Start: 0, End: span})
		decision, err := f.engine.DecideMemory(t.Context(), core.MemoryDecisionRequest{RunID: f.extraction(t, change)}, core.MemoryAccess{})
		if err != nil {
			continue
		}
		for _, item := range decision.Items {
			if item.Status != "adopted" || item.Entry == nil || item.Entry.Metadata == nil {
				continue
			}
			for _, source := range item.Entry.Metadata.Sources {
				if strings.Contains(source.Quote, onceAsked) {
					t.Fatalf("event %d (%s) gave memory the instruction: %+v", ev.Sequence, ev.Kind, source)
				}
			}
		}
	}
}
