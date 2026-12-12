package core

import (
	"testing"
	"testing/synctest"

	"github.com/bivlabs/biv/core/internal/provider"
)

func TestToolJournalCompatPreviewsBeforeApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j, f := deltaJournal(t)
		e := &Engine{runs: map[RunID]*activeRun{"delta": {journal: j, ctx: t.Context()}}}
		tools := runTools{engine: e, run: j.run}
		call := provider.ToolCall{ID: "print", Name: "run_command", Arguments: []byte(`{"argv":["printf","ok"]}`)}
		atSync := make(chan chan struct{})
		unblock := make(chan struct{})
		defer close(unblock)
		f.sync = func() error {
			if f.syncs <= 2 {
				release := make(chan struct{})
				select {
				case atSync <- release:
				case <-unblock:
					return f.File.Sync()
				}
				select {
				case <-release:
				case <-unblock:
				}
			}
			return f.File.Sync()
		}
		for _, text := range []string{"one", "two"} {
			if err := j.stageDelta("text_delta", text); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- tools.awaitApproval(t.Context(), call, nil) }()
		preview := <-atSync
		marks, _ := j.commits.Drain()
		if len(marks) != 0 {
			t.Errorf("published before preview sync: %+v", marks)
		}
		close(preview)
		request := <-atSync
		marks, wake := j.commits.Drain()
		if marks["delta"].Through != 3 {
			t.Errorf("while approval sync is blocked want only previews through 3; got %+v", marks)
		}
		close(request)
		<-wake
		_, events, _, err := j.snapshot(1)
		if err != nil || len(events) != 3 || events[0].Kind != "text_delta" || events[0].Text != "one" ||
			events[1].Kind != "text_delta" || events[1].Text != "two" || events[2].Kind != "approval_requested" || events[2].Approval == nil {
			t.Fatalf("synced preview group and approval: %+v, %v", events, err)
		}
		a := events[2].Approval
		d, err := e.DecideApproval(t.Context(), "delta", ApprovalDecision{RequestID: "allow", ApprovalID: a.ID,
			RequestedSequence: events[2].Sequence, SHA256: a.SHA256, Decision: "approve"})
		if err != nil || d.Sequence != 5 || d.Kind != "approval_decided" {
			t.Fatalf("decision after synced request: %+v, %v", d, err)
		}
		if err := <-done; err != nil || f.syncs != 3 {
			t.Fatalf("approval wait returned %v after %d syncs; want success after 3", err, f.syncs)
		}
	})
}
