package client

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestGoalRecallCarriesOnlySuccessfulOriginalSourcesAndDeduplicates(t *testing.T) {
	f := newGoalFixture(t, true)
	id := "prior"
	f.runs[id] = assessmentRun(id, protocol.Completed, 0, map[string]any{"workspace": "/work"})
	source := `{"records":[{"sequence":2,"event":{"message":{"role":"user","content":"Cedar title is LOCAL"},"native":9007199254740993}}]}`
	for i, name := range []string{"conversation_read", "conversation_read", "read_file", "memory_source"} {
		call := string(rune('a' + i))
		f.append(id, "tool_started", map[string]any{"tool_call": map[string]any{"id": call, "name": name}})
		f.append(id, "message", map[string]any{"message": map[string]any{
			"role": "tool", "tool_call_id": call, "content": source, "is_error": name == "memory_source"}})
	}
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": "unverified-summary"}})
	ref := protocol.IntentEvidenceRef{RunID: id, Sequence: uint64(len(f.events[id]))}
	context, err := f.client.goalRecallContext(t.Context(), ref, ref)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Sources []struct {
			Source protocol.GoalReceiptReference `json:"source"`
			Result json.RawMessage               `json:"result"`
		} `json:"sources"`
		Omitted bool `json:"omitted"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(context, goalRecallHeader)), &data); err != nil ||
		len(data.Sources) != 1 || data.Omitted || data.Sources[0].Source.Sequence != 2 ||
		string(data.Sources[0].Result) != source || !protocol.GoalDigest(data.Sources[0].Source.SHA256) {
		t.Fatalf("original source handoff changed: %s %v", context, err)
	}
	plan := f.expect("submit")
	f.submit(plan, goalPlanReply, false)
	var cp protocol.GoalCheckpoint
	if err := protocol.DecodeGoalJSON(f.goal.Checkpoint, &cp); err != nil {
		t.Fatal(err)
	}
	cp.Intake = &ref
	f.goal.Checkpoint = goalRaw(cp)
	build := f.expect("submit")
	var request protocol.Request
	if json.Unmarshal(build.Payload, &request) != nil || !request.ObserveWorkspace ||
		!strings.Contains(request.Prompt, source) || strings.Contains(request.Instructions, "Cedar title is LOCAL") {
		t.Fatalf("Work lost recalled originals or promoted them into policy: %+v", request)
	}
	if strings.Contains(request.Prompt, protocol.PlanReferenceHeader) || !request.SourceContext || request.SourceRunID == "" {
		t.Fatal("source handoff copied the plan into the prompt or lost the plan reference")
	}
}
