package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

type goalFixture struct {
	t        *testing.T
	goal     protocol.Goal
	client   *Client
	latest   protocol.IntentRecord
	runs     map[string]map[string]any
	events   map[string][]map[string]any
	counter  int
	methods  []string
	slots    map[string]protocol.Request
	graphs   map[string][]map[string]any
	outputs  map[string]string
	paths    []string
	restated []string
	queries  *[]string
}

func newGoalFixture(t *testing.T, defined bool) *goalFixture {
	t.Helper()
	document := `{"version":1,"original":{"text":"Keep the original bounded task","native":9007199254740993},"caller":{"kind":"agent","id":"fixture"},"extension":{"native":9007199254740997}}`
	if defined {
		document = strings.TrimSuffix(document, "}") + `,"definition":{"objective":"Implement the requested behavior","scope":["parser"],"exclusions":["UI"],"constraints":[],"criteria":[{"id":"c1","text":"The requested behavior passes its test"}]}}`
	}
	f := &goalFixture{t: t, runs: map[string]map[string]any{}, events: map[string][]map[string]any{}}
	f.latest = goalTestIntent(t, document, 1)
	f.goal = protocol.Goal{ID: "goal", Sequence: 1, ControlRevision: 1, State: "active", Intent: f.latest,
		Policy: protocol.GoalPolicy{SHA256: strings.Repeat("a", 64), Args: []string{"goal-step"}},
		Grants: protocol.GoalGrants{Write: true, Exec: true},
		Limits: protocol.GoalLimits{Runs: 20, ModelCalls: 100, Repairs: 3, Decisions: 64, Deadline: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}}
	f.goal.Spec.Template = protocol.Request{RequestID: "original", Provider: "openai", Auth: "oauth", Model: "fixture",
		Prompt: "Original", Workspace: "/work", Mode: "work", MaxTurns: 12, MaxTokens: 4096, Timeout: 900,
		Evidence: &protocol.EvidenceScope{Paths: []string{"."}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.methods, f.paths = append(f.methods, r.Method), append(f.paths, r.URL.Path)
		if r.Method != http.MethodGet {
			t.Errorf("policy caused HTTP write: %s %s", r.Method, r.URL.Path)
			http.Error(w, "write refused", 400)
			return
		}
		encoder := json.NewEncoder(w)
		if r.URL.Path == "/v1/intents/intent" {
			_ = encoder.Encode(f.latest)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v1/runs/")
		if lead, ok := strings.CutSuffix(id, "/graphs"); ok {
			_ = encoder.Encode(append([]map[string]any{}, f.graphs[lead]...))
			return
		}
		if strings.HasSuffix(id, "/events") {
			id = strings.TrimSuffix(id, "/events")
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			for _, event := range f.events[id] {
				if int(event["sequence"].(uint64)) > after {
					_ = encoder.Encode(event)
				}
			}
			return
		}
		if run, ok := f.runs[id]; ok {
			_ = encoder.Encode(run)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	f.client = &Client{http: &http.Client{Transport: transport}}
	return f
}

func goalTestIntent(t *testing.T, document string, revision uint64) protocol.IntentRecord {
	t.Helper()
	var compact json.RawMessage
	if err := json.Unmarshal([]byte(document), &compact); err != nil {
		t.Fatal(err)
	}
	raw := goalRaw(map[string]any{"sequence": revision, "revision": revision, "time": "2026-11-08T00:00:00Z",
		"sha256": fmt.Sprintf("%x", sha256.Sum256(compact)),
		"change": map[string]any{"id": "intent", "workspace": "/work", "request_id": fmt.Sprintf("intent-%d", revision),
			"expected_revision": revision - 1, "document": compact}})
	var record protocol.IntentRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func (f *goalFixture) decide() protocol.GoalDecision {
	f.t.Helper()
	first, err := f.client.GoalStep(f.t.Context(), f.goal)
	if err != nil {
		f.t.Fatal(err)
	}
	second, err := f.client.GoalStep(f.t.Context(), f.goal)
	if err != nil || string(goalRaw(first)) != string(goalRaw(second)) {
		f.t.Fatalf("nondeterministic decision: %s %s %v", goalRaw(first), goalRaw(second), err)
	}
	if first.Sequence != f.goal.Sequence || first.PolicySHA != f.goal.Policy.SHA256 {
		f.t.Fatal("decision changed input binding")
	}
	return first
}

func (f *goalFixture) expect(kind string) protocol.GoalDecision {
	f.t.Helper()
	d := f.decide()
	if d.Kind != kind {
		f.t.Fatalf("wanted %s, got %s: %s", kind, d.Kind, goalRaw(d))
	}
	return d
}

func (f *goalFixture) result(d protocol.GoalDecision, operation string, receipt any) {
	f.goal.Checkpoint = d.Checkpoint
	f.goal.Sequence += 3
	f.goal.LastResult = &protocol.GoalOperationResult{OperationID: operation, Kind: d.Kind, Outcome: "succeeded", Receipt: goalRaw(receipt)}
}

func (f *goalFixture) submit(d protocol.GoalDecision, text string, build bool, children ...string) string {
	f.t.Helper()
	f.counter++
	id, op := fmt.Sprintf("run-%d", f.counter), fmt.Sprintf("operation-%d", f.counter)
	var request protocol.Request
	if err := json.Unmarshal(d.Payload, &request); err != nil {
		f.t.Fatal(err)
	}
	if request.Goal != nil {
		f.t.Fatal("worker inserted runtime-owned lineage")
	}
	if route, ok := f.slots[request.ModelSlot]; ok {
		request.Provider, request.Auth, request.Model = route.Provider, route.Auth, route.Model
		request.ModelChoice = &protocol.ModelChoice{Slot: request.ModelSlot, Candidate: "primary", Reason: "primary"}
	}
	request.Goal = &protocol.GoalReference{ID: f.goal.ID, OperationID: op}
	request.RequestID = "runtime-" + op
	f.runs[id] = assessmentRun(id, protocol.Completed, 1, request)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Running, 1, request), "intent": f.goal.Intent})
	for _, child := range children {
		f.append(id, "task_result", map[string]any{"task_result": map[string]any{"run": f.runs[child], "output": f.outputs[child]}})
	}
	for _, graph := range f.restated {
		f.append(id, "memory_gate", map[string]any{
			"message":        map[string]any{"role": "user", "content": "Decision-point memory (gate detour_return)"},
			"gate":           map[string]any{"point": protocol.GateDetourReturn, "text": "", "sha256": "", "bytes": 0, "project_intents": []any{}, "boundaries": []any{}},
			"graph_progress": map[string]any{"graph_id": graph, "state": "completed"}})
	}
	f.restated = nil
	if build {
		f.append(id, "workspace_baseline", map[string]any{"workspace": map[string]any{
			"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": request.Evidence}})
		f.append(id, "tool_started", map[string]any{"tool_call": map[string]any{"id": "test-call", "name": "run_command"}})
		f.append(id, "command_started", map[string]any{"command": map[string]any{"receipt": map[string]any{"outcome": "started"}}})
		f.append(id, "command_finished", map[string]any{"command": map[string]any{"started_sequence": 4,
			"receipt": map[string]any{"tool_call_id": "test-call", "argv": []string{"go", "test", "./..."}, "cwd": "/work",
				"outcome": "exited", "exit_code": 0, "output_state": "complete", "dropped_bytes": 0, "output": "UEFTUw=="}}})
		f.append(id, "message", map[string]any{"message": map[string]any{"role": "tool", "tool_call_id": "test-call", "content": "PASS", "is_error": false}})
	}
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": text}, "native": json.RawMessage("9007199254740993")})
	seq := uint64(len(f.events[id]) + 1)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Completed, seq, request)})
	f.result(d, op, map[string]any{"run_id": id, "sequence": seq, "state": "completed"})
	f.goal.Usage.Runs++
	if d.Repair {
		f.goal.Usage.Repairs++
	}
	return id
}

func (f *goalFixture) checked(d protocol.GoalDecision, exit int, output string) string {
	f.t.Helper()
	var operation protocol.GoalCheckOperation
	if err := json.Unmarshal(d.Payload, &operation); err != nil {
		f.t.Fatal(err)
	}
	f.counter++
	id, op := fmt.Sprintf("run-%d", f.counter), fmt.Sprintf("operation-%d", f.counter)
	request := f.goal.Spec.Template
	request.RequestID = "runtime-" + op
	request.Goal = &protocol.GoalReference{ID: f.goal.ID, OperationID: op, Purpose: protocol.GoalCheckPurpose, CheckOf: operation.RunID}
	request.Checks = operation.Checks
	f.runs[id] = assessmentRun(id, protocol.Completed, 1, request)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Running, 1, request), "intent": f.goal.Intent})
	for _, check := range operation.Checks {
		start := f.append(id, "command_started", map[string]any{"command": map[string]any{"receipt": map[string]any{"outcome": "started"}}})
		f.append(id, "command_finished", map[string]any{"command": map[string]any{"started_sequence": start.Sequence,
			"receipt": map[string]any{"argv": check.Argv, "cwd": "/work", "outcome": "exited", "exit_code": exit,
				"output_state": "complete", "dropped_bytes": 0, "output": []byte(output)}}})
	}
	seq := uint64(len(f.events[id]) + 1)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Completed, seq, request)})
	f.result(d, op, map[string]any{"run_id": id, "sequence": seq, "state": "completed"})
	f.goal.Usage.Runs++
	return id
}

func (f *goalFixture) append(id, kind string, body map[string]any) protocol.GoalReceiptReference {
	sequence := uint64(len(f.events[id]) + 1)
	body["run_id"], body["sequence"], body["kind"] = id, sequence, kind
	f.events[id] = append(f.events[id], body)
	f.runs[id]["sequence"] = sequence
	var event protocol.Event
	if err := json.Unmarshal(goalRaw(body), &event); err != nil {
		f.t.Fatal(err)
	}
	return goalEventRef(event)
}

const goalPlanReply = "```biv-checks\n" + `{"version":1,"checks":[{"step_id":"verify","argv":["go","test","./..."],"cwd":"/work"}]}` +
	"\n```\n```biv-plan\n" + `{"version":1,"readiness":{"ready":true,"basis":"The original task defines the behavior and workspace.","gaps":[],"design":{"approach":"Extend the current parser","reason":"Preserve callers","alternative":"Replace the parser","tradeoff":"A replacement changes unrelated behavior"}},"steps":[{"id":"build","title":"Implement the requested behavior","verification":false},{"id":"verify","title":"Run the required tests","verification":true}]}` + "\n```"

func (f *goalFixture) building() protocol.GoalDecision {
	plan := f.expect("submit")
	f.submit(plan, goalPlanReply, false)
	build := f.expect("submit")
	var request protocol.Request
	_ = json.Unmarshal(build.Payload, &request)
	if request.Mode != "work" || !request.AllowWrite || !request.AllowExec ||
		request.AllowMemoryWrite != (f.goal.Grants.MemoryWrite && f.goal.Spec.Template.AllowMemoryWrite) ||
		!reflect.DeepEqual(request.Evidence, f.goal.Spec.Template.Evidence) {
		f.t.Fatal("Work grants or evidence not explicit")
	}
	return build
}

func (f *goalFixture) reviewed() protocol.GoalDecision {
	build := f.building()
	id := f.submit(build, "Implementation and required tests completed.", true)
	checkID := f.checked(f.expect("check"), 0, "ok  \tfixture\n")
	checks, command := []protocol.CheckRef{{RunID: checkID, Sequence: 3}}, f.events[checkID][2]["command"].(map[string]any)["receipt"]
	review := f.expect("review")
	var operation protocol.GoalReviewOperation
	_ = json.Unmarshal(review.Payload, &operation)
	if !reflect.DeepEqual(operation.Checks, checks) {
		f.t.Fatalf("invented checks: %+v", operation)
	}
	ref := f.append(id, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": operation.Checks[0], "binding": "same_observed_state", "receipt": command}}}})
	f.result(review, "operation-review", ref)
	return f.expect("submit")
}

func (f *goalFixture) compared() protocol.GoalDecision {
	decision := f.reviewed()
	var request protocol.Request
	_ = json.Unmarshal(decision.Payload, &request)
	if request.Mode != "plan" || request.ReviewReference == nil || request.AllowExec || request.AllowWrite || request.Evidence != nil {
		f.t.Fatal("comparison missing read-only review binding")
	}
	report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
		Subject:         protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: request.SourceSequence},
		ReviewReference: request.ReviewReference,
		Criteria: []protocol.IntentVerdict{{ID: "c1", Verdict: "met", Reason: "The actual required test passed for the reviewed target.",
			Evidence: []protocol.IntentEvidenceRef{{RunID: request.SourceRunID, Sequence: 6}}}}}
	for _, id := range []string{"quality-checks", "quality-scope", "quality-coverage"} {
		report.Quality = append(report.Quality, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "Source-bound fixture assessment.",
			Evidence: []protocol.IntentEvidenceRef{{RunID: request.SourceRunID, Sequence: 6}}})
	}
	f.submit(decision, protocol.IntentComparisonFence+"\n"+string(goalRaw(report))+"\n```", false)
	return f.expect("accept")
}

func TestGoalStepEngineRunsTheAgreedChecks(t *testing.T) {
	f := newGoalFixture(t, true)
	build := f.building()
	var request protocol.Request
	if err := json.Unmarshal(build.Payload, &request); err != nil ||
		!strings.Contains(request.Instructions, "Biv Core runs the same pinned checks itself") {
		t.Fatalf("Work was not told that the engine decides the checks: %v", err)
	}
	buildID := f.submit(build, "Implementation and required tests completed.", true)
	check := f.expect("check")
	var operation protocol.GoalCheckOperation
	if err := json.Unmarshal(check.Payload, &operation); err != nil || operation.RunID != buildID ||
		!reflect.DeepEqual(operation.Checks, []protocol.GoalCheckCommand{{Argv: []string{"go", "test", "./..."}}}) {
		t.Fatalf("check decision %+v: %v", operation, err)
	}
	checkID := f.checked(check, 0, "ok  \tfixture\n")
	review := f.expect("review")
	var reviewOp protocol.GoalReviewOperation
	if err := json.Unmarshal(review.Payload, &reviewOp); err != nil || reviewOp.RunID != buildID ||
		!reflect.DeepEqual(reviewOp.Checks, []protocol.CheckRef{{RunID: checkID, Sequence: 3}}) {
		t.Fatalf("the review does not cite the engine's check: %+v %v", reviewOp, err)
	}
	receipt := f.events[checkID][2]["command"].(map[string]any)["receipt"]
	ref := f.append(buildID, "review_created", map[string]any{"review": map[string]any{
		"request_id": "review-operation", "baseline_sequence": 2,
		"target": map[string]any{"complete": true, "sha256": strings.Repeat("b", 64), "workspace": "/work", "scope": f.goal.Spec.Template.Evidence},
		"checks": []any{map[string]any{"reference": reviewOp.Checks[0], "binding": "same_observed_state", "receipt": receipt}}}})
	f.result(review, "operation-review", ref)
	comparison := f.expect("submit")
	var compare protocol.Request
	if err := json.Unmarshal(comparison.Payload, &compare); err != nil || compare.Mode != "plan" || compare.ReviewReference == nil {
		t.Fatalf("passing engine checks did not lead to the closing comparison: %+v %v", compare, err)
	}
}

func TestGoalStepFailedEngineCheckRepairsWithItsOutput(t *testing.T) {
	f := newGoalFixture(t, true)
	buildID := f.submit(f.building(), "Implementation and required tests completed.", true)
	checkID := f.checked(f.expect("check"), 1, "--- FAIL: TestParser (0.00s)\nFAIL\tfixture/parser\n")
	repair := f.expect("submit")
	var request protocol.Request
	if err := json.Unmarshal(repair.Payload, &request); err != nil || !repair.Repair || request.Mode != "plan" ||
		request.SourceRunID != buildID || !reflect.DeepEqual(repair.FailedChecks, []protocol.CheckRef{{RunID: checkID, Sequence: 3}}) {
		t.Fatalf("a failed engine check did not go to repair with its citation: %+v %v", repair, err)
	}
	for _, want := range []string{"go test ./...: exit 1", "--- FAIL: TestParser"} {
		if !strings.Contains(request.Prompt, want) {
			t.Fatalf("the repair prompt lacks %q:\n%s", want, request.Prompt)
		}
	}
}

func TestGoalStepEndToEndReadOnlyAndReplay(t *testing.T) {
	f := newGoalFixture(t, true)
	accept := f.compared()
	var operation protocol.GoalAcceptOperation
	_ = json.Unmarshal(accept.Payload, &operation)
	ref := f.append(operation.RunID, "acceptance_recorded", map[string]any{"acceptance": map[string]any{
		"request_id": "accept-operation", "review_sequence": operation.ReviewSequence, "target_sha256": strings.Repeat("b", 64),
		"source": "goal_policy", "human_identity": "unverified", "goal_id": f.goal.ID, "policy_sha256": f.goal.Policy.SHA256,
		"comparison_run_id": operation.ComparisonRunID}})
	f.result(accept, "operation-accept", ref)
	finish := f.expect("finish")
	var outcome protocol.GoalFinishOperation
	_ = json.Unmarshal(finish.Payload, &outcome)
	if outcome.RunID != operation.RunID || outcome.AcceptanceSequence != ref.Sequence || outcome.ComparisonRunID != operation.ComparisonRunID {
		t.Fatal("finish did not retain exact acceptance proof")
	}
	for _, method := range f.methods {
		if method != http.MethodGet {
			t.Fatal("worker performed a write")
		}
	}
}

func TestGoalStepIntakePreservesOriginalAndNativeData(t *testing.T) {
	f := newGoalFixture(t, false)
	intake := f.expect("submit")
	f.submit(intake, protocol.GoalIntentFence+"\n"+`{"version":1,"definition":{"objective":"Implement the requested behavior","scope":["parser"],"exclusions":["UI"],"constraints":[],"criteria":[{"id":"c1","text":"The requested behavior passes its test"}]}}`+"\n```", false)
	define := f.expect("define")
	var operation protocol.GoalDefinitionOperation
	if err := json.Unmarshal(define.Payload, &operation); err != nil {
		t.Fatal(err)
	}
	var before, after map[string]json.RawMessage
	_ = json.Unmarshal(f.goal.Intent.Change.Document, &before)
	_ = json.Unmarshal(operation.Change.Document, &after)
	for _, key := range []string{"original", "caller", "extension"} {
		if string(before[key]) != string(after[key]) {
			t.Fatalf("native original field %s changed", key)
		}
	}
	if operation.Change.ExpectedRevision != 1 || operation.Source.RunID != "run-1" || operation.Source.Sequence != 2 {
		t.Fatal("definition source or CAS changed")
	}
	f.latest = goalTestIntent(t, string(operation.Change.Document), 2)
	f.goal.Intent = f.latest
	f.result(define, "operation-definition", f.latest)
	next := f.expect("submit")
	var request protocol.Request
	_ = json.Unmarshal(next.Payload, &request)
	if request.Intent == nil || *request.Intent != f.latest.Reference() || !strings.Contains(request.Instructions, protocol.GoalChecksFence) {
		t.Fatal("planning did not bind the newly recorded definition")
	}
}

func TestGoalStepRejectsFailuresGapsAndOldPins(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*goalFixture)
	}{
		{"missing result", func(f *goalFixture) { f.goal.LastResult = nil }},
		{"failed operation", func(f *goalFixture) { f.goal.LastResult.Outcome = "failed" }},
		{"error result", func(f *goalFixture) { f.goal.LastResult.Error = "failed persist" }},
		{"interrupted run", func(f *goalFixture) {
			f.goal.LastResult.Receipt = goalRaw(map[string]any{"run_id": "run-1", "sequence": 3, "state": "interrupted"})
		}},
		{"wrong operation lineage", func(f *goalFixture) { f.goal.LastResult.OperationID = "another-operation" }},
		{"event gap", func(f *goalFixture) { f.events["run-1"][1]["sequence"] = uint64(9) }},
		{"outdated intent", func(f *goalFixture) { f.latest = goalTestIntent(f.t, string(f.goal.Intent.Change.Document), 2) }},
		{"unknown effect", func(f *goalFixture) { f.goal.UncertainRun = "run-1" }},
		{"unassigned API key", func(f *goalFixture) { f.goal.Spec.Template.Auth = "api-key" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, true)
			d := f.expect("submit")
			f.submit(d, goalPlanReply, false)
			tc.mutate(f)
			f.expect("hold")
		})
	}
}

func TestGoalStepFailedCheckRepairsWithoutChangingAgreement(t *testing.T) {
	f := newGoalFixture(t, true)
	build := f.building()
	f.submit(build, "Tests failed.", true)
	checkID := f.checked(f.expect("check"), 1, "FAIL\tfixture\n")
	repair := f.expect("submit")
	if !repair.Repair {
		t.Fatal("failed check did not consume a repair")
	}
	var before, after protocol.GoalCheckpoint
	_ = json.Unmarshal(build.Checkpoint, &before)
	_ = json.Unmarshal(repair.Checkpoint, &after)
	if !reflect.DeepEqual(before.Checks, after.Checks) || *before.Plan != *after.Plan || before.Intent != after.Intent {
		t.Fatal("repair weakened agreement or original criteria")
	}
	if !reflect.DeepEqual(repair.FailedChecks, []protocol.CheckRef{{RunID: checkID, Sequence: 3}}) {
		t.Fatalf("repair did not cite the failed check receipt: %+v", repair.FailedChecks)
	}
	f.goal.Limits.Repairs, f.goal.Usage.Repairs = 5, 3
	if again := f.expect("submit"); !again.Repair {
		t.Fatal("the policy stopped repairing below the goal's repair limit")
	}
	f.goal.Limits.Repairs = 3
	held := f.expect("hold")
	var hold protocol.GoalHoldOperation
	_ = json.Unmarshal(held.Payload, &hold)
	if !hold.Incomplete {
		t.Fatal("exhausted repair did not report incomplete")
	}
}

func TestGoalStepDeniedActionHoldsAndMissingAcceptanceCannotFinish(t *testing.T) {
	t.Run("denial", func(t *testing.T) {
		f := newGoalFixture(t, true)
		build := f.building()
		id := f.submit(build, "Finished.", true)
		f.events[id][5]["kind"] = "approval_decided"
		f.events[id][5]["approval_decision"] = map[string]any{"approval_id": "action", "decision": "deny"}
		f.expect("hold")
	})
	t.Run("fake acceptance", func(t *testing.T) {
		f := newGoalFixture(t, true)
		accept := f.compared()
		var op protocol.GoalAcceptOperation
		_ = json.Unmarshal(accept.Payload, &op)
		f.result(accept, "operation-accept", protocol.GoalReceiptReference{RunID: op.RunID, Sequence: op.ReviewSequence, SHA256: strings.Repeat("b", 64)})
		f.expect("hold")
	})
}

func TestGoalReadTransportRejectsMutationsBeforeNetwork(t *testing.T) {
	transport := &goalReadTransport{base: http.DefaultTransport, bytes: 1024}
	request, _ := http.NewRequest(http.MethodPost, "http://biv-core/v1/runs", nil)
	if _, err := transport.RoundTrip(request); err == nil || transport.calls != 0 {
		t.Fatal("policy transport allowed mutation")
	}
}

func TestGoalStepHoldResumeRetainsPendingResult(t *testing.T) {
	f := newGoalFixture(t, true)
	plan := f.expect("submit")
	f.submit(plan, goalPlanReply, false)
	original := f.goal.LastResult
	f.goal.UncertainRun = "run-1"
	hold := f.expect("hold")
	f.result(hold, "operation-uncertain-hold", map[string]any{"reason": "held"})
	f.goal.UncertainRun = ""
	f.goal.Grants.Exec = false
	hold = f.expect("hold")
	f.result(hold, "operation-hold", map[string]any{"reason": "held"})
	f.goal.Grants.Exec = true
	build := f.expect("submit")
	var checkpoint protocol.GoalCheckpoint
	_ = json.Unmarshal(build.Checkpoint, &checkpoint)
	if checkpoint.PreviousOperation != original.OperationID || checkpoint.Stage != "building" {
		t.Fatal("resume lost the actual pending plan result")
	}
}

func TestGoalStepInitialHoldCanResumeWithoutAnExecution(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.AssignedAPI = false
	f.goal.Spec.Template.Auth = "api-key"
	hold := f.expect("hold")
	f.result(hold, "operator-assignment-hold", map[string]any{"reason": "assignment required"})
	f.goal.AssignedAPI = true
	next := f.expect("submit")
	var request protocol.Request
	_ = json.Unmarshal(next.Payload, &request)
	if request.Auth != "api-key" {
		t.Fatal("assignment resumed through a different billing route")
	}
}

func TestGoalStepStaleReviewRepairsWithoutAcceptance(t *testing.T) {
	f := newGoalFixture(t, true)
	_ = f.reviewed()
	var ref protocol.GoalReceiptReference
	_ = json.Unmarshal(f.goal.LastResult.Receipt, &ref)
	event := f.events[ref.RunID][ref.Sequence-1]
	event["review"].(map[string]any)["checks"].([]any)[0].(map[string]any)["binding"] = "stale"
	var original protocol.Event
	if err := json.Unmarshal(goalRaw(event), &original); err != nil {
		t.Fatal(err)
	}
	f.goal.LastResult.Receipt = goalRaw(goalEventRef(original))
	repair := f.expect("submit")
	if !repair.Repair {
		t.Fatal("stale review was not a bounded repair")
	}
}

func TestGoalStepProfileModeRemainsBlocked(t *testing.T) {
	f := newGoalFixture(t, true)
	data := goalRaw(map[string]any{"caller": "goal", "modes": []string{"profile"}, "profile": "fixture", "max_reads": 1, "priority": "background"})
	var policy protocol.BrowserPolicy
	if err := json.Unmarshal(data, &policy); err != nil {
		t.Fatal(err)
	}
	f.goal.Spec.Template.Browser = &policy
	decision := f.expect("hold")
	if !strings.Contains(string(decision.Payload), protocol.ErrBrowserProfileExcluded.Error()) {
		t.Fatal("profile mode was not held by the research exclusion policy")
	}
}

func TestGoalStepDefinitionReceiptSurvivesHoldAsExactLedgerPin(t *testing.T) {
	f := newGoalFixture(t, false)
	intake := f.expect("submit")
	f.submit(intake, protocol.GoalIntentFence+"\n"+`{"version":1,"definition":{"objective":"Complete the original task","scope":[],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"Observe the original outcome"}]}}`+"\n```", false)
	define := f.expect("define")
	var change protocol.GoalDefinitionOperation
	_ = json.Unmarshal(define.Payload, &change)
	f.latest = goalTestIntent(t, string(change.Change.Document), 2)
	f.goal.Intent = f.latest
	f.result(define, "operation-definition", f.latest)
	f.goal.UncertainRun = "run-1"
	hold := f.expect("hold")
	if strings.Contains(string(hold.Checkpoint), `"document":`) {
		t.Fatal("checkpoint duplicated the complete intent ledger record")
	}
	f.result(hold, "operation-held-definition", map[string]any{"reason": "held"})
	f.goal.UncertainRun = ""
	f.goal.ReconciledRun = "run-1"
	planning := f.expect("submit")
	var request protocol.Request
	_ = json.Unmarshal(planning.Payload, &request)
	if request.Intent == nil || *request.Intent != f.latest.Reference() {
		t.Fatal("definition hold lost the exact admitted revision")
	}
}

func TestTheAgreedChecksQualityGoesToTheReportNotARepair(t *testing.T) {
	for _, c := range []struct {
		criterion, scope, coverage string
		accept                     bool
		hold                       bool
	}{
		{"met", "met", "met", true, false},
		{"met", "not_met", "met", false, false},
		{"not_verifiable", "met", "not_verifiable", false, false},
		{"not_met", "met", "met", false, false},
		{"not_verifiable", "met", "not_verifiable", false, true},
		{"met", "met", "met", true, true},
	} {
		f := newGoalFixture(t, true)
		decision := f.reviewed()
		var request protocol.Request
		_ = json.Unmarshal(decision.Payload, &request)
		own := []protocol.IntentEvidenceRef{{RunID: request.SourceRunID, Sequence: 6}}
		report := protocol.IntentComparison{Version: 1, Intent: f.goal.Intent.Reference(),
			Subject: protocol.IntentEvidenceRef{RunID: request.SourceRunID, Sequence: request.SourceSequence}, ReviewReference: request.ReviewReference,
			Criteria: []protocol.IntentVerdict{{ID: "c1", Verdict: c.criterion, Reason: "The criterion verdict accounts for the actual observations of the reviewed target.", Evidence: own}},
			Quality: []protocol.IntentVerdict{
				{ID: "quality-checks", Verdict: "not_met", Reason: "The agreed check asserts only text.", Evidence: own},
				{ID: "quality-scope", Verdict: c.scope, Reason: "Source-bound fixture assessment.", Evidence: own},
				{ID: "quality-coverage", Verdict: c.coverage, Reason: "Source-bound fixture assessment.", Evidence: own}}}
		reply := protocol.IntentComparisonFence + "\n" + string(goalRaw(report)) + "\n```"
		if c.hold {
			reply = protocol.RelayFence + "\n" + `{"version":1,"action":"hold","reason":"External delivery approval and an observed mailbox receipt are required."}` + "\n```\n" + reply
		}
		f.submit(decision, reply, false)
		if c.hold {
			hold := f.expect("hold")
			if c.accept {
				var rejected protocol.GoalHoldOperation
				if json.Unmarshal(hold.Payload, &rejected) != nil || rejected.Code != protocol.GoalStopPolicyError || hold.Repair {
					t.Fatalf("a contradictory closing decision was not rejected: %+v", hold)
				}
				continue
			}
			var reason protocol.GoalHoldOperation
			if json.Unmarshal(hold.Payload, &reason) != nil || reason.Reason != "External delivery approval and an observed mailbox receipt are required." ||
				hold.Repair || f.goal.Usage.Repairs != 0 {
				t.Fatalf("missing authority spent a repair or lost its reason: %+v", hold)
			}
			f.result(hold, "held-for-authority", map[string]any{"reason": reason.Reason})
			if next := f.expect("hold"); next.Repair {
				t.Fatal("unchanged authority hold started another repair")
			}
			continue
		}
		if c.accept {
			f.expect("accept")
			continue
		}
		repair := f.expect("submit")
		var next protocol.Request
		_ = json.Unmarshal(repair.Payload, &next)
		if !repair.Repair || !strings.Contains(next.Prompt, "quality-scope") || strings.Contains(next.Prompt, "asserts only text") {
			t.Fatalf("an outcome or scope shortfall did not go back as a repair: %v %q", repair.Repair, next.Prompt)
		}
	}
}

func TestABuildStepWritesMemoryOnlyWhenItsBuildAsked(t *testing.T) {
	for _, c := range []struct{ grant, asked, want bool }{{true, false, false}, {true, true, true}, {false, true, false}} {
		f := newGoalFixture(t, true)
		f.goal.Grants.MemoryWrite = c.grant
		f.goal.Spec.Template.MemoryScope, f.goal.Spec.Template.AllowMemoryWrite = "workspace", c.asked
		r, err := goalRequest(f.goal, "work", "", "build it")
		if err != nil || r.AllowMemoryWrite != c.want || !r.AllowWrite || !r.AllowExec {
			t.Fatalf("grant %v, Work asked %v: memory write %v, write %v, exec %v, %v", c.grant, c.asked, r.AllowMemoryWrite, r.AllowWrite, r.AllowExec, err)
		}
	}
}
