package core_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestWorkAuditWithoutDurableCompletedStateCannotBecomePendingAfterRestart(t *testing.T) {
	var calls atomic.Int32
	config := core.Config{Directory: t.TempDir(), Credentials: credentials{},
		Backends: map[provider.Name]provider.Backend{provider.OpenAI: backend{func(context.Context, provider.Input) (provider.Turn, error) {
			calls.Add(1)
			return pendingCandidate(), nil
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
	input := request(t)
	input.WorkDisposition = core.WorkDispositionRequest{Version: 1}
	run, err := engine.Submit(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	_, events, _, auditSequence := workResult(t, engine, run.ID)
	item := pendingItem(t, engine, input.Workspace)
	var prefix bytes.Buffer
	for _, event := range events {
		if event.Sequence > auditSequence {
			break
		}
		if err := json.NewEncoder(&prefix).Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	engine = nil
	if err := os.WriteFile(filepath.Join(config.Directory, "runs", string(run.ID)+".jsonl"), prefix.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	engine, err = newTestEngine(t, t.Context(), config)

	if err != nil {
		t.Fatal(err)
	}
	current, _, err := engine.Status(run.ID)
	if err != nil || current.State != core.Interrupted {
		t.Fatalf("crash after audit was promoted to completed: %+v %v", current, err)
	}
	pending, err := engine.PendingWork(t.Context(), input.Workspace, 50, "", core.WorkAccess{})
	if err != nil || len(pending.Items) != 0 {
		t.Fatalf("unsettled audit created a durable obligation: %+v %v", pending, err)
	}
	input.RequestID, input.WorkDisposition.Resume = "resume-unsettled", &item.Ref
	_, err = engine.Submit(t.Context(), input)
	requireWorkCode(t, err, "work_pending_not_final")
	if calls.Load() != 1 {
		t.Fatalf("inspection or restart repeated original work: %d", calls.Load())
	}
}
