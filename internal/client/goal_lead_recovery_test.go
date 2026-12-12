package client

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func recoveryLead(t *testing.T) (*goalFixture, protocol.GoalDecision) {
	t.Helper()
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.MaxTasks, f.goal.Spec.Template.SessionID = 16, "original-session"
	f.goal.Spec.ModelSlots = []string{"plan", "work"}
	f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
	f.graphs, f.outputs = map[string][]map[string]any{}, map[string]string{}
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	return f, f.expect("submit")
}

func failedLead(f *goalFixture, d protocol.GoalDecision, category string, children ...string) string {
	f.t.Helper()
	id := f.submit(d, "", false, children...)
	seq := len(f.events[id])
	f.events[id][seq-2]["kind"] = "tool_started"
	delete(f.events[id][seq-2], "message")
	run := f.runs[id]
	run["state"], run["failure"] = protocol.Failed, &protocol.RunFailure{Category: category}
	if session := run["request"].(protocol.Request).SessionID; session != "" {
		run["session_id"] = session
	}
	f.events[id][0]["run"].(map[string]any)["session_id"] = run["session_id"]
	f.events[id][seq-1]["run"] = maps.Clone(run)
	f.goal.LastResult.Outcome = "failed"
	f.goal.LastResult.Receipt = goalRaw(map[string]any{"run_id": id, "sequence": seq, "state": "failed"})
	return id
}

func TestLeadRecoverySpendsOneRepairOnAFreshReadOnlyLead(t *testing.T) {
	for _, category := range []string{"deadline", "turn_limit", "output_limit", "context_limit", "unavailable", "incomplete_stream"} {
		t.Run(category, func(t *testing.T) {
			f, first := recoveryLead(t)
			f.goal.Usage.Repairs = f.goal.Limits.Repairs - 1
			old := failedLead(f, first, category)
			d := f.expect("submit")
			r, _ := f.leadTurn(d)
			if !d.Repair || r.SessionID != "" || r.SourceRunID != old || r.SourceSequence != uint64(len(f.events[old])) ||
				r.SourceContext || r.ReuseReads || r.AllowMemoryWrite || *r.Intent != f.goal.Intent.Reference() ||
				r.MaxTurns != f.goal.Spec.Template.MaxTurns || r.MaxTokens != f.goal.Spec.Template.MaxTokens || r.Timeout != f.goal.Spec.Template.Timeout {
				t.Fatalf("repair changed authority, budget or source: %+v", r)
			}
			failedLead(f, d, category)
			hold := f.expect("hold")
			var b protocol.GoalHoldOperation
			if json.Unmarshal(hold.Payload, &b) != nil || !b.Incomplete || !strings.Contains(b.Reason, "repair budget exhausted") {
				t.Fatalf("last repair did not exhaust the existing budget: %s", hold.Payload)
			}
		})
	}
}

func TestLeadRecoveryRequiresCommittedRootAdmissionAndFailure(t *testing.T) {
	for _, tc := range []string{"auth", "permission", "unknown", "paused", "cancelled", "snapshot only", "foreign root", "child admission", "changed original", "different end", "wrong receipt", "changed goal", "changed operation", "changed pin", "wrong workspace", "exec", "write", "memory write", "investigation", "unresolved approval", "denied approval"} {
		t.Run(tc, func(t *testing.T) {
			f, d := recoveryLead(t)
			id := failedLead(f, d, "deadline")
			events, run := f.events[id], f.runs[id]
			first := events[0]["run"].(map[string]any)
			last := events[len(events)-1]["run"].(map[string]any)
			r := run["request"].(protocol.Request)
			switch tc {
			case "auth", "permission", "unknown":
				run["failure"], last["failure"] = &protocol.RunFailure{Category: tc}, &protocol.RunFailure{Category: tc}
			case "paused":
				f.goal.State = "paused"
			case "cancelled":
				f.goal.LastResult.Outcome = "cancelled"
			case "snapshot only":
				last["failure"] = &protocol.RunFailure{Category: "permission"}
			case "foreign root":
				for _, v := range []map[string]any{first, last, run} {
					v["root_run_id"] = "other"
				}
			case "child admission":
				first["parent_run_id"] = "other"
			case "changed original":
				first["request"] = map[string]any{"extra": "changed"}
			case "different end":
				last["id"] = "other"
			case "wrong receipt":
				f.goal.LastResult.Receipt = goalRaw(map[string]any{"run_id": id, "sequence": len(events), "state": "completed"})
			case "changed goal":
				r.Goal.ID = "other"
			case "changed operation":
				r.Goal.OperationID = "other"
			case "changed pin":
				r.Intent.ID = "other"
			case "wrong workspace", "exec", "write", "memory write", "investigation":
				switch tc {
				case "wrong workspace":
					r.Workspace = "/other"
					var record map[string]json.RawMessage
					var change protocol.IntentChange
					if err := json.Unmarshal(goalRaw(f.goal.Intent), &record); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(record["change"], &change); err != nil {
						t.Fatal(err)
					}
					change.Workspace = r.Workspace
					record["change"] = goalRaw(change)
					events[0]["intent"] = record
				case "exec":
					r.AllowExec = true
				case "write":
					r.AllowWrite = true
				case "memory write":
					r.AllowMemoryWrite = true
				case "investigation":
					r.Investigation = true
				}
				for _, v := range []map[string]any{first, last, run} {
					v["request"] = r
				}
			case "unresolved approval":
				events[1]["kind"], events[1]["approval"] = "approval_requested", map[string]any{"id": "approval"}
			case "denied approval":
				events[1]["kind"], events[1]["approval_decision"] = "approval_decided", map[string]any{"approval_id": "approval", "decision": "deny"}
			}
			f.expect("hold")
		})
	}
}

func TestLeadRecoveryHonorsProviderHoldsWithinUnavailable(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"reason", "usage_limit_reached"}, {"http_status", 429}, {"failure_reason", "auth_revoked"},
		{"failure_reason", "model_entitlement"}, {"failure_action", "stop_owner"}, {"reset_at", "2027-01-01T00:00:00Z"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			f, d := recoveryLead(t)
			id := failedLead(f, d, "unavailable")
			failure := map[string]any{"category": "unavailable", tc.field: tc.value}
			f.runs[id]["failure"] = failure
			f.events[id][len(f.events[id])-1]["run"].(map[string]any)["failure"] = failure
			f.expect("hold")
		})
	}
}

func TestLeadRecoveryKeepsFailedWriterEffectsWithoutGraphs(t *testing.T) {
	f, d := recoveryLead(t)
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	d = f.expect("submit")
	child := f.leadChild(time.Unix(1, 0), protocol.Failed)
	f.outputs[child] = "Two writes completed; verify the retained baseline."
	failedLead(f, d, "deadline", child)
	recovery := f.expect("submit")
	r, cp := f.leadTurn(recovery)
	if cp.Build != nil || !strings.Contains(r.Prompt, f.outputs[child]) || !strings.Contains(r.Prompt, `"state":"failed"`) {
		t.Fatalf("failed worker effects were lost or counted as a completed Work: %s", r.Prompt)
	}
	fresh := f.submit(recovery, leadEnd(`{"status":"continue"}`), false)
	next, _ := f.leadTurn(f.expect("submit"))
	if next.SessionID != f.runs[fresh]["session_id"] {
		t.Fatalf("graphless relay rejoined %q instead of its fresh session", next.SessionID)
	}
}

func TestLeadRecoveryFreezesTaskReceiptsWithoutReplayingBuild(t *testing.T) {
	f, d := recoveryLead(t)
	child := f.leadChild(time.Unix(1, 0), protocol.Completed)
	f.outputs[child] = "finished-file " + strings.Repeat("x", 1100) + "TOO-LONG"
	id := failedLead(f, d, "deadline", child)
	r := f.runs[child]["request"].(protocol.Request)
	r.Goal = f.runs[id]["request"].(protocol.Request).Goal
	for _, view := range []map[string]any{f.runs[child], f.events[child][0]["run"].(map[string]any), f.events[child][len(f.events[child])-1]["run"].(map[string]any)} {
		view["parent_run_id"], view["root_run_id"], view["request"] = id, id, r
	}
	f.graphs[id] = []map[string]any{f.workersView(id, "G1", workerNode{child, "documents", "build", "work", 1})}
	f.append(id, "task_result", map[string]any{"task_result": map[string]any{"run": f.runs[child], "output": "after-failure"}})
	repair := f.expect("submit")
	request, cp := f.leadTurn(repair)
	for _, value := range []string{request.Prompt, cp.RepairReason} {
		if !strings.Contains(value, `"graph_id":"G1"`) || !strings.Contains(value, `"run_id":"`+child+`","sequence":8`) || !strings.Contains(value, "finished-file") ||
			strings.Contains(value, "TOO-LONG") || strings.Contains(value, "after-failure") || strings.Contains(value, "go on with it") {
			t.Fatalf("bad frozen evidence: %s", value)
		}
	}
	fresh := f.submit(repair, leadEnd(`{"status":"continue"}`), false)
	next := f.expect("submit")
	rq, _ := f.leadTurn(next)
	if rq.SessionID != f.runs[fresh]["session_id"] || !strings.Contains(rq.Prompt, "different lead session") || strings.Contains(rq.Prompt, "go on with it") {
		t.Fatalf("later turn rejoined the old team: %s, %s", rq.SessionID, rq.Prompt)
	}
	f.submit(next, leadEnd(`{"status":"done"}`), false)
	check := f.expect("check")
	var op protocol.GoalCheckOperation
	if json.Unmarshal(check.Payload, &op) != nil || op.RunID != child {
		t.Fatalf("original completed Work was not used for verification: %s", check.Payload)
	}
}
