package client

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func acceptedMemoryFixture(t *testing.T) *goalFixture {
	t.Helper()
	f := newGoalFixture(t, true)
	accept := f.compared()
	var op protocol.GoalAcceptOperation
	_ = json.Unmarshal(accept.Payload, &op)
	ref := f.append(op.RunID, "acceptance_recorded", map[string]any{"acceptance": map[string]any{
		"request_id": "accept-operation", "review_sequence": op.ReviewSequence, "target_sha256": strings.Repeat("b", 64),
		"source": "goal_policy", "human_identity": "unverified", "goal_id": f.goal.ID, "policy_sha256": f.goal.Policy.SHA256,
		"comparison_run_id": op.ComparisonRunID}})
	f.result(accept, "operation-accept", ref)
	f.goal.Completion = &protocol.GoalCompletion{Finish: protocol.GoalFinishOperation{
		RunID: ref.RunID, AcceptanceSequence: ref.Sequence, ComparisonRunID: op.ComparisonRunID}, PolicySHA256: f.goal.Policy.SHA256}
	f.goal.Grants.MemoryWrite, f.goal.Spec.Template.MemoryScope = true, "workspace"
	return f
}

func memoryFixtureSearch(f *goalFixture, entries []json.RawMessage) *int {
	f.t.Helper()
	base := f.client.http.Transport
	calls := 0
	f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet {
			f.t.Fatalf("memory policy wrote via HTTP: %s", r.Method)
		}
		if r.URL.Path != "/v1/memory" {
			return base.RoundTrip(r)
		}
		calls++
		if r.URL.Query().Get("scope") != "workspace" || r.URL.Query().Get("workspace") != f.goal.Spec.Template.Workspace ||
			r.URL.Query().Get("related") != "true" {
			f.t.Fatalf("a goal policy asked for memory it may not read: %s", r.URL)
		}
		if entries == nil {
			entries = []json.RawMessage{}
		}
		raw := goalRaw(map[string]any{"revision": 7, "entries": entries, "selection": map[string]any{
			"strategy": "lexical-v1", "purpose": "inspection", "query": r.URL.Query().Get("q"), "limit": 12, "byte_limit": 32 << 10,
			"bytes": len(goalRaw(entries)), "profile_entries": 0}})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw))), Request: r}, nil
	})
	return &calls
}

func memoryFixtureEntry(f *goalFixture) json.RawMessage {
	source := protocol.MemorySource{Workspace: "/work", IntentID: f.goal.Intent.Change.ID,
		Revision: f.goal.Intent.Revision, SHA256: f.goal.Intent.SHA256}
	return goalRaw(map[string]any{"scope": "workspace", "workspace": "/work", "id": "existing", "revision": 7,
		"content": "Earlier observation", "retracted": false, "origin": map[string]any{"kind": "operator"},
		"updated_at": "2026-11-08T00:00:00Z", "native": json.RawMessage("9007199254740993"),
		"metadata": protocol.MemoryMetadata{Kind: "observed", State: "active", Reason: "Existing source",
			Sources: []protocol.MemorySource{source}}})
}

func memoryFixtureReflect(f *goalFixture, d protocol.GoalDecision, text string) string {
	f.t.Helper()
	var reflection protocol.GoalReflectOperation
	if err := json.Unmarshal(d.Payload, &reflection); err != nil {
		f.t.Fatal(err)
	}
	submit := d
	submit.Payload = goalRaw(reflection.Request)
	id := f.submit(submit, text, false)
	request := f.runs[id]["request"].(protocol.Request)
	request.Goal.Purpose = protocol.GoalMemoryReflectionPurpose
	f.goal.Memory = &protocol.GoalMemoryReport{State: "proposed", ReflectionOperationID: f.goal.LastResult.OperationID,
		ReflectionRunID: id, PolicySHA256: f.goal.Policy.SHA256}
	return id
}

func memoryFixtureProposal(f *goalFixture, d protocol.GoalDecision, existing bool) protocol.GoalMemoryProposal {
	var op protocol.GoalReflectOperation
	if err := json.Unmarshal(d.Payload, &op); err != nil {
		f.t.Fatal(err)
	}
	change := protocol.GoalMemoryChange{MemoryKey: protocol.MemoryKey{Scope: "workspace", Workspace: "/work", ID: "new-note"},
		Content: "Tests passed for the accepted task", Metadata: &protocol.MemoryMetadata{Kind: "observed", State: "active",
			Reason: "Retain accepted observation", Sources: []protocol.MemorySource{op.Sources[1]}}}
	if existing {
		change.MemoryKey, change.ExpectedRevision = op.Targets[0].MemoryKey, op.Targets[0].Revision
	}
	return protocol.GoalMemoryProposal{Version: 1, Changes: []protocol.GoalMemoryChange{change}}
}

func assertMemoryFinish(t *testing.T, f *goalFixture, d protocol.GoalDecision) protocol.GoalCheckpoint {
	t.Helper()
	var finish protocol.GoalFinishOperation
	var cp protocol.GoalCheckpoint
	if d.Kind != "finish" || json.Unmarshal(d.Payload, &finish) != nil ||
		json.Unmarshal(d.Checkpoint, &cp) != nil || cp.Memory == nil {
		t.Fatalf("memory maintenance did not finish exact acceptance: %s", goalRaw(d))
	}
	if cp.Memory.State == "skipped" || cp.Memory.State == "failed" {
		if finish.MemoryState != cp.Memory.State || finish.MemoryReason != cp.Memory.Reason {
			t.Fatal("finish omitted the original memory disposition")
		}
	}
	finish.MemoryState, finish.MemoryReason = "", ""
	if finish != f.goal.Completion.Finish {
		t.Fatalf("memory finish changed exact acceptance: %+v", finish)
	}
	if len(d.Checkpoint) > 64<<10 || len(goalRaw(d)) > protocol.GoalPolicyMaxBytes {
		t.Fatal("memory policy output exceeded its bounds")
	}
	return cp
}

func TestGoalMemoryReflectionReplayFrozenManifestAndNoPOST(t *testing.T) {
	for _, templateTokens := range []int{4096, 0} {
		t.Run(fmt.Sprint(templateTokens), func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			f.goal.Spec.Template.MaxTokens = templateTokens
			entry := memoryFixtureEntry(f)
			calls := memoryFixtureSearch(f, []json.RawMessage{entry})
			d := f.expect("reflect")
			var op protocol.GoalReflectOperation
			var cp protocol.GoalCheckpoint
			_ = json.Unmarshal(d.Payload, &op)
			_ = json.Unmarshal(d.Checkpoint, &cp)
			r := op.Request
			if r.Provider != f.goal.Spec.Template.Provider || r.Auth != f.goal.Spec.Template.Auth || r.Model != f.goal.Spec.Template.Model ||
				r.Goal != nil || r.MaxTurns != 1 || r.MaxRetries != 0 || r.MaxTasks != 0 || r.TaskTurns != 0 ||
				r.AllowWrite || r.AllowExec || r.AllowMemoryWrite || r.MemoryScope != "" || r.MemoryQuery != "" ||
				r.MaxTokens != 4096 || r.Timeout > 90 || r.Browser != nil || r.Evidence != nil || r.SessionID != "" || r.Fork != nil {
				t.Fatalf("reflection changed route or retained capabilities: %+v", r)
			}
			if len(op.Targets) != 1 || op.Targets[0].Revision != 7 || op.Targets[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(entry)) ||
				!reflect.DeepEqual(op.Targets, cp.MemoryTargets) || !reflect.DeepEqual(op.Sources, cp.MemorySources) || *calls != 2 {
				t.Fatalf("manifest lost original target or deterministic replay: %+v %+v calls=%d", op, cp, *calls)
			}
			proposal := memoryFixtureProposal(f, d, true)
			id := memoryFixtureReflect(f, d, string(goalRaw(proposal)))
			remember := f.expect("remember")
			var mutation protocol.GoalRememberOperation
			_ = json.Unmarshal(remember.Payload, &mutation)
			var event protocol.Event
			_ = json.Unmarshal(goalRaw(f.events[id][1]), &event)
			if mutation.Source != goalEventRef(event) || mutation.ReflectionRunID != id || !reflect.DeepEqual(mutation.Changes, proposal.Changes) {
				t.Fatal("remember changed original event hash, revision or proposal")
			}
			if *calls != 2 {
				t.Fatal("remember re-read mutable target notes")
			}
			for _, method := range f.methods {
				if method != http.MethodGet {
					t.Fatal("policy performed HTTP mutation")
				}
			}
		})
	}
}

func TestGoalMemorySkipsWithoutGrantScopeBudgetOrData(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*goalFixture)
	}{
		{"grant", func(f *goalFixture) { f.goal.Grants.MemoryWrite = false }},
		{"scope", func(f *goalFixture) { f.goal.Spec.Template.MemoryScope = "" }},
		{"runs", func(f *goalFixture) { f.goal.Usage.Runs = f.goal.Limits.Runs }},
		{"model calls", func(f *goalFixture) { f.goal.Usage.ModelCalls = f.goal.Limits.ModelCalls }},
		{"decisions", func(f *goalFixture) { f.goal.Usage.Decisions = f.goal.Limits.Decisions - 2 }},
		{"deadline", func(f *goalFixture) { f.goal.Limits.Deadline = time.Unix(1, 0) }},
		{"already attempted", func(f *goalFixture) {
			f.goal.Memory = &protocol.GoalMemoryReport{State: "failed", Reason: "Earlier reflection failed"}
		}},
		{"unavailable memory", func(f *goalFixture) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			tc.mutate(f)
			cp := assertMemoryFinish(t, f, f.expect("finish"))
			if cp.Memory.State != "skipped" && cp.Memory.State != "failed" {
				t.Fatalf("skip reported successful: %+v", cp.Memory)
			}
		})
	}
}

func TestGoalMemoryStrictProposalsAndAdmissionCannotWiden(t *testing.T) {
	for _, name := range []string{"scope", "workspace", "revision", "source hash", "source run", "model request identity",
		"duplicate", "malformed", "oversize", "tool call", "purpose", "missing final", "missing result", "failed reflection",
		"lost grant", "no spare decisions", "missing run", "changed completion", "missing acceptance", "unbounded output"} {
		t.Run(name, func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			memoryFixtureSearch(f, []json.RawMessage{memoryFixtureEntry(f)})
			d := f.expect("reflect")
			proposal := memoryFixtureProposal(f, d, true)
			switch name {
			case "scope":
				proposal.Changes[0].Scope, proposal.Changes[0].Workspace = "user", ""
			case "workspace":
				proposal.Changes[0].Workspace = "/other"
			case "revision":
				proposal.Changes[0].ExpectedRevision++
			case "source hash":
				proposal.Changes[0].Metadata.Sources[0].SHA256 = strings.Repeat("c", 64)
			case "source run":
				proposal.Changes[0].Metadata.Sources[0].RunID = "another"
			}
			text := string(goalRaw(proposal))
			switch name {
			case "model request identity":
				text = strings.Replace(text, `"id":"existing"`, `"id":"existing","request_id":"model"`, 1)
			case "duplicate":
				text = strings.Replace(text, `"version":1`, `"version":1,"version":1`, 1)
			case "malformed":
				text = "```json\n" + text + "\n```"
			case "oversize":
				text = strings.Repeat(" ", 64<<10) + text
			}
			id := memoryFixtureReflect(f, d, text)
			switch name {
			case "tool call":
				f.events[id][1]["message"].(map[string]any)["tool_calls"] = []any{map[string]any{"id": "tool", "name": "memory_write"}}
			case "purpose":
				f.runs[id]["request"].(protocol.Request).Goal.Purpose = "other"
			case "missing final":
				f.events[id][1]["message"].(map[string]any)["role"] = "user"
			case "missing result":
				f.goal.LastResult = nil
			case "failed reflection":
				f.goal.LastResult.Outcome, f.goal.LastResult.Error = "failed", "model unavailable"
			case "lost grant":
				f.goal.Grants.MemoryWrite = false
			case "no spare decisions":
				f.goal.Usage.Decisions = f.goal.Limits.Decisions - 1
			case "missing run":
				delete(f.runs, id)
			case "unbounded output":
				request := f.runs[id]["request"].(protocol.Request)
				request.MaxTokens = 0
				f.runs[id]["request"] = request
			case "changed completion":
				f.goal.Completion.Finish.AcceptanceSequence++
			case "missing acceptance":
				var cp protocol.GoalCheckpoint
				_ = json.Unmarshal(f.goal.Checkpoint, &cp)
				cp.Acceptance = nil
				f.goal.Checkpoint = goalRaw(cp)
			}
			if name == "changed completion" || name == "missing acceptance" {
				f.expect("hold")
				return
			}
			cp := assertMemoryFinish(t, f, f.expect("finish"))
			if cp.Memory.State != "skipped" && cp.Memory.State != "failed" {
				t.Fatalf("invalid reflection became successful: %+v", cp.Memory)
			}
		})
	}
}

func TestGoalMemoryEmptyProposalAndPartialFailureAlwaysFinish(t *testing.T) {
	for _, state := range []string{"no_changes", "applied", "partial", "failed", "unconfirmed"} {
		t.Run(state, func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			memoryFixtureSearch(f, nil)
			acceptedCheckpoint, acceptedResult := f.goal.Checkpoint, f.goal.LastResult
			d := f.expect("reflect")
			proposal := memoryFixtureProposal(f, d, false)
			if state == "no_changes" {
				proposal.Changes = []protocol.GoalMemoryChange{}
			}
			id := memoryFixtureReflect(f, d, string(goalRaw(proposal)))
			remember := f.expect("remember")
			report := *f.goal.Memory
			report.State, report.OperationID = state, "remember-operation"
			if state != "no_changes" {
				report.Items = []protocol.GoalMemoryItem{{MemoryKey: proposal.Changes[0].MemoryKey, RequestID: "stable-item", State: "conflict", Error: "target changed"}}
			}
			if state != "applied" && state != "no_changes" {
				report.Reason = "storage did not fully succeed"
			}
			f.result(remember, report.OperationID, report)
			f.goal.Memory = &report
			f.goal.LastResult.Outcome, f.goal.LastResult.Error = state, report.Reason
			if state == "applied" || state == "no_changes" {
				f.goal.LastResult.Outcome = "succeeded"
			}
			finish := f.expect("finish")
			cp := assertMemoryFinish(t, f, finish)
			if !reflect.DeepEqual(cp.Memory, &report) || cp.Memory.ReflectionRunID != id {
				t.Fatalf("finish erased memory outcome: %+v", cp.Memory)
			}
			f.goal.Checkpoint, f.goal.LastResult = acceptedCheckpoint, acceptedResult
			f.goal.Sequence += 3
			f.expect("finish")
		})
	}
}

func TestGoalMemoryOrdinaryBuildFailureStillHolds(t *testing.T) {
	f := newGoalFixture(t, true)
	build := f.building()
	f.submit(build, "Build failed", true)
	f.goal.LastResult.Outcome, f.goal.LastResult.Error = "failed", "ordinary build failure"
	f.expect("hold")
}

func TestGoalMemorySelectedUserAndAllScopes(t *testing.T) {
	for _, scope := range []string{"user", "all"} {
		t.Run(scope, func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			f.goal.Spec.Template.MemoryScope = scope
			memoryFixtureSearch(f, nil)
			d := f.expect("reflect")
			proposal := memoryFixtureProposal(f, d, false)
			proposal.Changes[0].Scope, proposal.Changes[0].Workspace = "user", ""
			memoryFixtureReflect(f, d, string(goalRaw(proposal)))
			f.expect("remember")
		})
	}
}

func TestGoalMemorySourceQuotePreservesOriginalIdentity(t *testing.T) {
	f := acceptedMemoryFixture(t)
	memoryFixtureSearch(f, nil)
	d := f.expect("reflect")
	proposal := memoryFixtureProposal(f, d, false)
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(d.Payload, &op)
	proposal.Changes[0].Metadata.Sources = []protocol.MemorySource{op.Sources[0]}
	proposal.Changes[0].Metadata.Sources[0].Quote = "original bounded task"
	memoryFixtureReflect(f, d, string(goalRaw(proposal)))
	remember := f.expect("remember")
	var mutation protocol.GoalRememberOperation
	_ = json.Unmarshal(remember.Payload, &mutation)
	if !reflect.DeepEqual(mutation.Changes, proposal.Changes) {
		t.Fatal("policy rewrote a source quote instead of letting core resolve the exact substring")
	}
}

func TestGoalMemoryUnavailableOptionalReadsFinish(t *testing.T) {
	f := acceptedMemoryFixture(t)
	memoryFixtureSearch(f, nil)
	d := f.expect("reflect")
	memoryFixtureReflect(f, d, `{"version":1,"changes":[]}`)
	f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("source service unavailable")
	})
	cp := assertMemoryFinish(t, f, f.expect("finish"))
	if cp.Memory.State != "skipped" || !strings.Contains(cp.Memory.Reason, "unavailable") {
		t.Fatalf("optional read failure was not recorded: %+v", cp.Memory)
	}
}

func TestGoalMemoryMissingStorageReceiptIsUnconfirmed(t *testing.T) {
	f := acceptedMemoryFixture(t)
	memoryFixtureSearch(f, nil)
	d := f.expect("reflect")
	memoryFixtureReflect(f, d, `{"version":1,"changes":[]}`)
	remember := f.expect("remember")
	f.result(remember, "remember-operation", json.RawMessage(`{}`))
	f.goal.Memory = nil
	cp := assertMemoryFinish(t, f, f.expect("finish"))
	if cp.Memory.State != "unconfirmed" {
		t.Fatalf("missing storage receipt was reported successful: %+v", cp.Memory)
	}
}

func TestGoalMemoryFrozenSourcesStayBounded(t *testing.T) {
	f := acceptedMemoryFixture(t)
	entry := memoryFixtureEntry(f)
	var entries []json.RawMessage
	for i := 0; i < 12; i++ {
		var value map[string]json.RawMessage
		_ = json.Unmarshal(entry, &value)
		value["id"] = goalRaw(fmt.Sprintf("note-%d", i))
		sources := []protocol.MemorySource{}
		for j := 0; j < 8; j++ {
			sources = append(sources, protocol.MemorySource{Workspace: "/work", RunID: fmt.Sprintf("source-%d-%d", i, j),
				Sequence: 1, SHA256: strings.Repeat("a", 64)})
		}
		value["metadata"] = goalRaw(protocol.MemoryMetadata{Kind: "observed", State: "active", Reason: "Original sources", Sources: sources})
		entries = append(entries, goalRaw(value))
	}
	memoryFixtureSearch(f, entries)
	d := f.expect("reflect")
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(d.Payload, &op)
	if len(op.Sources) > 16 || len(op.Targets) != 1 {
		t.Fatalf("source bound partially admitted a note: targets=%d sources=%d", len(op.Targets), len(op.Sources))
	}
}

func TestGoalMemorySearchCannotUseEnrichedOrForeignTargets(t *testing.T) {
	for _, field := range []string{"recall_status", "workspace"} {
		t.Run(field, func(t *testing.T) {
			f := acceptedMemoryFixture(t)
			var entry map[string]json.RawMessage
			_ = json.Unmarshal(memoryFixtureEntry(f), &entry)
			if field == "recall_status" {
				entry[field] = goalRaw("active")
			} else {
				entry[field] = goalRaw("/another-workspace")
			}
			memoryFixtureSearch(f, []json.RawMessage{goalRaw(entry)})
			assertMemoryFinish(t, f, f.expect("finish"))
		})
	}
}

type blanks struct{}

func (blanks) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = ' '
	}
	return len(b), nil
}

func TestGoalMemoryPolicyReadBudgetStopsAnOversizedResponse(t *testing.T) {
	f := newGoalFixture(t, true)
	f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header),
			Body: io.NopCloser(io.LimitReader(blanks{}, goalPolicyReadBytes+1)), Request: r}, nil
	})
	d := f.expect("hold")
	if !strings.Contains(string(d.Payload), "core-read byte limit") {
		t.Fatalf("read budget did not stop an oversized response: %s", d.Payload)
	}
}

func TestGoalMemoryResultUsesStoredOutcomeAfterCoreCompletion(t *testing.T) {
	f := acceptedMemoryFixture(t)
	memoryFixtureSearch(f, nil)
	d := f.expect("reflect")
	id := memoryFixtureReflect(f, d, "Malformed auxiliary output")
	finish := f.expect("finish")
	f.goal.Checkpoint, f.goal.State = finish.Checkpoint, "complete"
	f.goal.Memory.State, f.goal.Memory.Reason = "failed", "reflection failed"
	f.goal.LastResult.Outcome = "failed"
	base := f.client.http.Transport
	pin := f.goal.Intent.Reference()
	operationID := f.goal.Memory.ReflectionOperationID
	var activityRaw json.RawMessage
	f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/goals/goal/activity" {
			return base.RoundTrip(r)
		}
		runs := []protocol.GoalRunReference{}
		if f.goal.Memory != nil {
			runs = append(runs, protocol.GoalRunReference{ID: id, OperationID: operationID, Sequence: 3, State: protocol.Completed,
				Intent: &pin, FinalReply: &protocol.GoalReceiptReference{RunID: id, Sequence: 2, SHA256: strings.Repeat("f", 64)}})
		}
		var goalFields map[string]json.RawMessage
		_ = json.Unmarshal(goalRaw(f.goal), &goalFields)
		goalFields["native"] = json.RawMessage(`{"integer":9007199254740993}`)
		activityRaw = goalRaw(map[string]any{"goal": goalFields, "runs": runs})
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(activityRaw))), Request: r}, nil
	})
	for _, state := range []string{"failed", "partial", "unconfirmed", "applied", "no_changes", "skipped"} {
		f.goal.Memory.State, f.goal.Memory.Reason = state, "stored outcome"
		result, err := f.client.GoalResult(t.Context(), f.goal.ID)
		if err != nil || result.Acceptance == nil || result.Activity.Goal.Memory == nil ||
			result.Memory == nil || result.Memory.State != state || result.Memory.Reason != "stored outcome" ||
			!reflect.DeepEqual(result.Memory, result.Activity.Goal.Memory) {
			t.Fatalf("stored memory blocked or disappeared from completed task: %+v %v", result, err)
		}
		if string(goalRaw(result.Activity)) != string(activityRaw) ||
			!strings.Contains(string(goalRaw(result)), `"integer":9007199254740993`) {
			t.Fatal("result reporting changed native activity JSON")
		}
	}
	f.goal.Memory = nil
	result, err := f.client.GoalResult(t.Context(), f.goal.ID)
	if err != nil || result.Memory == nil || result.Memory.State != "skipped" || result.Activity.Goal.Memory != nil {
		t.Fatalf("policy-only skip changed the raw core goal or lost its report: %+v %v", result, err)
	}
}
