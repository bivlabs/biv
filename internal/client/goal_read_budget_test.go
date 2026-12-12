package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalPlanningReusesBoundedOriginalHistoryWithinOneDecision(t *testing.T) {
	f := newGoalFixture(t, true)
	plan := f.expect("submit")
	id := f.submit(plan, goalPlanReply, false)
	f.events[id][1]["extension"] = strings.Repeat("x", 400<<10)
	build := f.expect("submit")
	var request protocol.Request
	if err := json.Unmarshal(build.Payload, &request); err != nil {
		t.Fatal(err)
	}
	if request.Mode != "work" || request.SourceRunID != id || request.SourceSequence != 2 {
		t.Fatalf("bounded plan did not produce its exact Work source: %+v", request)
	}

	f.events[id][1]["message"] = map[string]any{"role": "assistant", "content": "No plan"}
	f.expect("hold")
}

func TestGoalHistoryReuseKeepsExactCutoffsAndRejectsMissingTail(t *testing.T) {
	f := newGoalFixture(t, true)
	plan := f.expect("submit")
	id := f.submit(plan, goalPlanReply, false)
	reader := &Client{http: f.client.http, prefixes: make(map[string][]protocol.Event)}
	for _, cutoff := range []uint64{2, 3, 1} {
		events, err := reader.intentSubjectPrefix(t.Context(), protocol.IntentEvidenceRef{RunID: id, Sequence: cutoff})
		if err != nil || uint64(len(events)) != cutoff || events[len(events)-1].Sequence != cutoff {
			t.Fatalf("source cutoff %d changed: %+v %v", cutoff, events, err)
		}
	}
	if _, err := reader.intentSubjectPrefix(t.Context(), protocol.IntentEvidenceRef{RunID: id, Sequence: 4}); err == nil {
		t.Fatal("missing original event was accepted as a complete extension")
	}
	if _, err := reader.intentSubjectPrefix(t.Context(), protocol.IntentEvidenceRef{RunID: "other", Sequence: 1}); err == nil {
		t.Fatal("history from another run satisfied a missing source")
	}
	events, err := reader.intentSubjectPrefix(t.Context(), protocol.IntentEvidenceRef{RunID: id, Sequence: 3})
	if err != nil || len(events) != 3 {
		t.Fatalf("failed extension changed the original prefix: %+v %v", events, err)
	}
}
