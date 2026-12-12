package core

import (
	"testing"
)

func TestRenameConversationReplayChangesNothingTwice(t *testing.T) {
	workspace := t.TempDir()
	run := Run{ID: "lead", SessionID: "session", SessionIndex: 1, State: Running, Request: Request{Workspace: workspace, Loop: LoopRequest{Version: 1}}}
	j := aarJournal(t, run)
	e := &Engine{runs: map[RunID]*activeRun{run.ID: {journal: j}}}
	rename := renameConversation(e, run)
	var first uint64
	for range 2 {
		if err := rename(t.Context(), "call", "Shop page"); err != nil {
			t.Fatal(err)
		}
		if labels, _ := e.SessionLabels(workspace); first == 0 {
			first = labels[0].Revision
		} else if labels[0].Revision != first {
			t.Fatalf("replay moved the revision from %d to %d", first, labels[0].Revision)
		}
	}
	labels, err := e.SessionLabels(workspace)
	if err != nil || len(labels) != 1 || labels[0].Label != "Shop page" {
		t.Fatalf("labels = %+v, %v", labels, err)
	}
	if err := rename(t.Context(), "second-call", "Next"); err != nil {
		t.Fatal(err)
	}
	if labels, _ = e.SessionLabels(workspace); labels[0].Label != "Next" || labels[0].Revision <= first {
		t.Fatalf("second call = %+v", labels)
	}
}
