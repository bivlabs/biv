package core_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestGoalRecoveryIncludesActualReadToolsAndReauthorizesEveryChild(t *testing.T) {
	f := newGoalRecoveryFixtureCase(t, nil, func(input *core.Request) {
		input.MaxTasks, input.TaskTurns = 1, 1
		if err := os.WriteFile(filepath.Join(input.Workspace, "large.txt"), []byte(largeText(600_000)), 0o600); err != nil {
			t.Fatal(err)
		}
	}, []provider.ToolCall{
		{ID: "search", Name: "search", Arguments: json.RawMessage(`{"path":".","pattern":"original"}`)},
		{ID: "routes", Name: "route_map", Arguments: json.RawMessage(`{"path":".","prefix":"/v1"}`)},
		{ID: "large", Name: "read_file", Arguments: json.RawMessage(`{"path":"large.txt"}`)},
		{ID: "child", Name: "task_spawn", Arguments: json.RawMessage(`{"request_id":"child","prompt":"recovery-child","mode":"plan","allow_write":false,"allow_exec":false,"allow_delegate":false,"max_turns":1,"max_tokens":64,"timeout_seconds":5}`)},
		{ID: "write", Name: "write_file", Arguments: json.RawMessage(`{"path":"recovery-private.txt","content":"applied\n"}`)},
	}, func(config *core.Config) {
		config.Backends[provider.OpenAI] = lookupBackend{backend: config.Backends[provider.OpenAI].(backend), window: 200_000, describes: new(atomic.Int32)}
	})
	var child core.RunID
	for _, run := range f.engine.List() {
		if run.ParentRunID == f.goal.UncertainRun {
			child = run.ID
		}
	}
	if child == "" || f.calls.Load() != 3 {
		t.Fatalf("fixture did not execute one real child: child=%s calls=%d", child, f.calls.Load())
	}
	if decisions := foldDecisions(t, f.engine, f.goal.UncertainRun); len(decisions) != 1 || decisions[0].ToolCallID != "large" ||
		modelWindowOf(t, f.engine, f.goal.UncertainRun) == nil {
		t.Fatalf("fixture did not fold the large read by its journaled window: %+v", decisions)
	}
	request := core.GoalRecoveryRequest{RequestID: "lineage", ExpectedControl: f.goal.ControlRevision, UncertainRun: f.goal.UncertainRun}
	denied := core.GoalRecoveryAccess{Run: func(id core.RunID) bool { return id != child }}
	if _, err := f.engine.ReviewGoal(t.Context(), f.goal.ID, request, denied); !errors.Is(err, core.ErrGoalRecoveryPermission) {
		t.Fatalf("new inspection bypassed child authority: %v", err)
	}

	review := f.review(t, request.RequestID)

	if !slices.Equal(review.AllowedActions, []string{"defer", "resume"}) || len(review.Unconfirmed) != 0 {
		t.Fatalf("known read tools, a window, a folded result or completed child prevented closed-file recovery: %+v", review)
	}
	if _, err := f.engine.ReviewGoal(t.Context(), f.goal.ID, request, denied); !errors.Is(err, core.ErrGoalRecoveryPermission) {
		t.Fatalf("historical receipt bypassed child authority: %v", err)
	}
	if _, err := f.engine.ChangeGoalWithAccess(t.Context(), f.goal.ID, f.resume("consume", review.ReviewID), denied); !errors.Is(err, core.ErrGoalRecoveryPermission) {
		t.Fatalf("consumption bypassed child authority: %v", err)
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	f.engine = nil
	if err := os.Remove(filepath.Join(f.config.Directory, "runs", string(child)+".jsonl")); err != nil {
		t.Fatal(err)
	}
	f.reopen(t, false)
	missing := f.review(t, "missing-child")
	if !slices.Equal(missing.AllowedActions, []string{"defer"}) ||
		!slices.ContainsFunc(missing.Unconfirmed, func(limit core.GoalRecoveryLimit) bool { return limit.Kind == "unavailable_lineage" }) ||
		f.calls.Load() != 3 {
		t.Fatalf("missing admitted child was treated as complete evidence: %+v calls=%d", missing, f.calls.Load())
	}
}

func TestGoalRecoveryKeepsActualUnobservedWriteAndExportUnconfirmed(t *testing.T) {
	f := newGoalRecoveryFixtureCase(t, nil, func(input *core.Request) {
		path := filepath.Join(input.Workspace, "recovery-private.txt")
		if err := os.Rename(path, filepath.Join(input.Workspace, "original.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("original.txt", path); err != nil {
			t.Fatal(err)
		}
	}, nil)
	data, err := os.ReadFile(f.path)
	if err != nil || string(data) != "applied\n" {
		t.Fatalf("previously supported leaf replacement was refused: %q %v", data, err)
	}
	_, events, _, err := f.engine.Snapshot(f.goal.UncertainRun, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Kind != "file_write_unobserved" {
			continue
		}
		count++
		raw, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		var roundtrip core.Event
		if err := json.Unmarshal(raw, &roundtrip); err != nil || roundtrip.File == nil || roundtrip.File.Outcome == "applied" {
			t.Fatalf("actual opaque effect failed record export: %s %v", raw, err)
		}
		t.Logf("UNOBSERVED_EVENT=%s", raw)
	}
	if count != 2 {
		t.Fatalf("unobserved start/outcome pair lost: %d", count)
	}

	review := f.review(t, "unobserved")

	if !slices.Equal(review.AllowedActions, []string{"defer"}) || len(review.Confirmed) != 0 ||
		!slices.ContainsFunc(review.Unconfirmed, func(limit core.GoalRecoveryLimit) bool { return limit.Kind == "file_outcome_unknown" }) {
		t.Fatalf("unobserved write became positive recovery proof: %+v", review)
	}
	_, err = f.engine.ChangeGoal(t.Context(), f.goal.ID, f.resume("consume", review.ReviewID))
	requireRecoveryCode(t, err, "recovery_effects_unconfirmed")
	if f.calls.Load() != 2 {
		t.Fatalf("inspection executed work: %d", f.calls.Load())
	}
}
