package core_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/intents"
	"github.com/bivlabs/biv/core/internal/provider"
)

func proposalSource(t *testing.T, engine *core.Engine) (core.Run, core.ProposalReport) {
	t.Helper()
	input := request(t)
	intent, err := engine.Intents.Apply(t.Context(), intents.Change{ID: "intent",
		Workspace: input.Workspace, RequestID: "create",
		Document: json.RawMessage(`{"version":1,"original":{"text":"Keep this task bounded"},"caller":{"kind":"human"}}`)})
	if err != nil {
		t.Fatal(err)
	}
	ref := intent.Reference()
	input.Intent = &ref
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	run = completed(t, engine, run.ID)
	_, events, _, err := engine.Snapshot(run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.Assistant {
			data, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			return run, core.ProposalReport{RequestID: "separate-report", Intent: ref,
				SourceSequence: event.Sequence, SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
				Items: []core.Proposal{{ID: "later", Title: "A separate improvement",
					Detail: "Consider this later.", Rationale: "It is outside the current task."}}}
		}
	}
	t.Fatal("fixture produced no assistant event")
	return core.Run{}, core.ProposalReport{}
}

func TestProposalReportPersistsWithoutChangingIntentGrantsOrQueue(t *testing.T) {
	var calls atomic.Int32
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{
			func(context.Context, provider.Input) (provider.Turn, error) {
				calls.Add(1)
				return provider.Turn{Text: "A separate improvement may be useful later."}, nil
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
	run, input := proposalSource(t, engine)
	recorded, err := engine.RecordProposals(t.Context(), run.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	original, err := json.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	after, _, _, err := engine.Snapshot(run.ID, 0)
	if err != nil || after.State != run.State || after.UpdatedAt != run.UpdatedAt ||
		after.Request.AllowWrite || after.Request.AllowExec || len(engine.List()) != 1 || calls.Load() != 1 {
		t.Fatalf("report changed execution or grants: %+v %v", after, err)
	}
	current, err := engine.Intents.Get(t.Context(), run.Request.Workspace, input.Intent.ID, 0)
	if err != nil || current.Reference() != input.Intent {
		t.Fatal("proposal changed the current intent")
	}
	queue, events, _, err := engine.Queue(core.QueueKey{Workspace: run.Request.Workspace, SessionID: run.SessionID}, 0)
	if err != nil || queue.Revision != 0 || len(queue.Items) != 0 || len(events) != 0 {
		t.Fatalf("proposal became queued work: %+v %v", queue, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	engine, err = newTestEngine(t, t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := engine.RecordProposals(t.Context(), run.ID, input)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := json.Marshal(repeated)
	if err != nil || !bytes.Equal(original, replay) {
		t.Fatalf("restart changed the original report: %s %v", replay, err)
	}
	list, err := engine.ProposalReports(t.Context(), run.ID)
	if err != nil || len(list) != 1 || list[0].Sequence != recorded.Sequence || calls.Load() != 1 {
		t.Fatalf("report retry duplicated storage or work: %+v %v", list, err)
	}
	input.Items[0].Title = "Different report under the same request"
	if _, err := engine.RecordProposals(t.Context(), run.ID, input); !errors.Is(err, core.ErrConflict) {
		t.Fatalf("changed retry accepted: %v", err)
	}
}

func TestProposalReportRejectsAnotherIntentOrSource(t *testing.T) {
	engine := budgetEngine(t, backend{func(context.Context, provider.Input) (provider.Turn, error) {
		return provider.Turn{Text: "A suggestion for later."}, nil
	}})
	run, valid := proposalSource(t, engine)
	for _, tc := range []struct {
		name string
		edit func(*core.ProposalReport)
		want error
	}{
		{"other intent", func(r *core.ProposalReport) { r.Intent.ID = "other" }, core.ErrConflict},
		{"omitted intent", func(r *core.ProposalReport) { r.Intent = intents.Reference{} }, core.ErrConflict},
		{"changed source", func(r *core.ProposalReport) { r.SourceSHA256 = strings.Repeat("0", 64) }, core.ErrConflict},
		{"absent source", func(r *core.ProposalReport) { r.SourceSequence = run.Sequence + 1 }, core.ErrInvalid},
		{"state as source", func(r *core.ProposalReport) { r.SourceSequence = 1 }, core.ErrInvalid},
		{"duplicate item", func(r *core.ProposalReport) { r.Items = append(r.Items, r.Items[0]) }, core.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := valid
			input.Items = append([]core.Proposal(nil), valid.Items...)
			tc.edit(&input)
			if _, err := engine.RecordProposals(t.Context(), run.ID, input); !errors.Is(err, tc.want) {
				t.Fatalf("invalid report admitted: %v", err)
			}
		})
	}
	list, err := engine.ProposalReports(t.Context(), run.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("rejected reports were recorded: %+v %v", list, err)
	}
}
