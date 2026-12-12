package client

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

func selfLessonFixture(f *goalFixture, id, subject, state, updated string) json.RawMessage {
	source := protocol.MemorySource{Workspace: "/work", IntentID: f.goal.Intent.Change.ID,
		Revision: f.goal.Intent.Revision, SHA256: f.goal.Intent.SHA256}
	meta := protocol.MemoryMetadata{V: 1, Type: "lesson", Kind: "observed", State: state, Reason: "A review found a missing twin",
		Sources: []protocol.MemorySource{source}}
	if subject != "" {
		meta.Subject, meta.Side = subject, protocol.SelfImprove
	}
	return goalRaw(map[string]any{"scope": "workspace", "workspace": "/work", "id": id, "revision": 3,
		"content": "Update the Korean twin of every changed document.", "retracted": false, "origin": map[string]any{"kind": "operator"},
		"updated_at": updated, "metadata": meta})
}

func aarFixtureMemory(f *goalFixture, related []json.RawMessage) *[]string {
	base := f.client.http.Transport
	queries := &[]string{}
	f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/memory" {
			return base.RoundTrip(r)
		}
		*queries = append(*queries, r.URL.RawQuery)
		entries := related
		if entries == nil {
			entries = []json.RawMessage{}
		}
		body := map[string]any{"revision": 7, "entries": entries, "selection": map[string]any{"strategy": "lexical-v1",
			"purpose": "inspection", "query": r.URL.Query().Get("q"), "limit": 12, "byte_limit": 32 << 10,
			"bytes": len(goalRaw(entries)), "profile_entries": 0}}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(goalRaw(body)))), Request: r}, nil
	})
	return queries
}

const aarReply = `{"version":2,"changes":[],"aar":{"intended":"i","happened":"h","why":"w","sustain_improve":"s"}}`

func TestGoalAARAfterAcceptance(t *testing.T) {
	f := acceptedMemoryFixture(t)
	f.goal.Spec.ModelSlots = []string{"work", "review"}
	if f.slots == nil {
		f.slots = map[string]protocol.Request{}
	}
	f.slots["review"] = protocol.Request{Provider: "anthropic", Auth: "oauth", Model: "reviewer"}
	f.goal.Spec.Template.MaxTokens, f.goal.Spec.Template.Timeout = 0, 900
	twin := selfLessonFixture(f, "lesson-twin-docs", "self", "held", "2026-11-19T00:00:00Z")
	queries := aarFixtureMemory(f, []json.RawMessage{twin})
	d := f.expect("reflect")
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(d.Payload, &op)
	r := op.Request
	if !op.AAR || r.Instructions != protocol.GoalAARInstructions("workspace") || r.ModelSlot != "review" || r.Provider != "" || r.Model != "" ||
		r.MaxTokens != 4096 || r.Timeout != 90 || r.SourceRunID != f.goal.Completion.Finish.RunID {
		t.Fatalf("the accepted goal's reflection is not an after action review on the review slot: %+v", op)
	}
	if len(op.Targets) != 1 || op.Targets[0].ID != "lesson-twin-docs" {
		t.Fatalf("the review's targets are not the related records: %+v", op.Targets)
	}
	for _, q := range *queries {
		if !strings.Contains(q, "related=true") {
			t.Fatalf("the policy listed self lessons the engine supplies: %q", q)
		}
	}
	memoryFixtureReflect(f, d, aarReply)
	f.expect("remember")

	f = acceptedMemoryFixture(t)
	f.goal.Limits.Deadline = time.Now().Add(90 * time.Second)
	aarFixtureMemory(f, nil)
	assertMemoryFinish(t, f, f.expect("finish"))
}

func TestGoalAARBeforeTheIncompleteHold(t *testing.T) {
	findings := []protocol.AuditFinding{{Kind: "placeholder", File: "notes.txt", Line: 2, Text: "TODO: finish this.",
		Reason: "adds a TODO, FIXME or XXX marker", RunID: "run-1"}}
	spent := func() *goalFixture {
		f := newGoalFixture(t, true)
		pending := f.compared()
		f.goal.Checkpoint = pending.Checkpoint
		f.goal.Sequence += 3
		f.goal.LastResult = &protocol.GoalOperationResult{OperationID: "operation-accept", Kind: "accept", Outcome: "failed",
			Error: "run conflict: completion audit found 1 problem(s); fix the code or the claim in a new run: notes.txt:2 (placeholder): adds a TODO, FIXME or XXX marker",
			Audit: findings}
		f.goal.Usage.Repairs = f.goal.Limits.Repairs
		f.goal.Grants.MemoryWrite, f.goal.Spec.Template.MemoryScope = true, "workspace"
		f.queries = aarFixtureMemory(f, []json.RawMessage{selfLessonFixture(f, "lesson-twin-docs", "self", "held", "2026-11-19T00:00:00Z")})
		return f
	}
	heldAt := func(f *goalFixture) (protocol.GoalHoldOperation, protocol.GoalCheckpoint) {
		t.Helper()
		d := f.expect("hold")
		var hold protocol.GoalHoldOperation
		var cp protocol.GoalCheckpoint
		if json.Unmarshal(d.Payload, &hold) != nil || json.Unmarshal(d.Checkpoint, &cp) != nil || !hold.Incomplete ||
			!strings.HasPrefix(hold.Reason, "repair budget exhausted: ") {
			t.Fatalf("the goal was not held incomplete for its repair budget: %s", d.Payload)
		}
		return hold, cp
	}
	ungranted := spent()
	ungranted.goal.Grants.MemoryWrite = false
	plainHold, plain := heldAt(ungranted)
	for name, change := range map[string]func(*goalFixture){
		"no memory grant":            func(f *goalFixture) { f.goal.Grants.MemoryWrite = false },
		"no decisions to spare":      func(f *goalFixture) { f.goal.Usage.Decisions = f.goal.Limits.Decisions - 2 },
		"no time for a review":       func(f *goalFixture) { f.goal.Limits.Deadline = time.Now().Add(90 * time.Second) },
		"reflected already":          func(f *goalFixture) { f.goal.Memory = &protocol.GoalMemoryReport{State: "applied"} },
		"no memory scope":            func(f *goalFixture) { f.goal.Spec.Template.MemoryScope = "" },
		"a checkpoint past its room": func(f *goalFixture) { f.goal.LastResult.Error += strings.Repeat("x", 31<<10) },
		"skipped before": func(f *goalFixture) {
			var cp protocol.GoalCheckpoint
			_ = json.Unmarshal(f.goal.Checkpoint, &cp)
			cp.Memory = &protocol.GoalMemoryReport{State: "skipped"}
			f.goal.Checkpoint = goalRaw(cp)
		},
	} {
		f := spent()
		change(f)
		if _, cp := heldAt(f); cp.AARHold != nil || cp.AAR {
			t.Errorf("%s: the hold kept a review it never ran: %+v", name, cp)
		}
		if name == "no memory scope" && len(*f.queries) != 0 {
			t.Errorf("without a memory scope the review still read the records: %q", *f.queries)
		}
	}

	for _, outcome := range []string{"remembered", "skipped", "unreadable", "lost", "out of budget"} {
		f := spent()
		d := f.expect("reflect")
		var op protocol.GoalReflectOperation
		var cp protocol.GoalCheckpoint
		_ = json.Unmarshal(d.Payload, &op)
		_ = json.Unmarshal(d.Checkpoint, &cp)
		if !op.AAR || op.Request.SourceRunID != "" || op.Request.SourceSequence != 0 || len(op.Targets) != 0 || len(op.Sources) != 1 ||
			!cp.AAR || cp.AARHold == nil || cp.AARHold.Reason != plainHold.Reason {
			t.Fatalf("the spent repair budget did not start an after action review: %+v %+v", op, cp.AARHold)
		}
		var report *protocol.GoalMemoryReport
		switch outcome {
		case "remembered":
			memoryFixtureReflect(f, d, aarReply)
			remember := f.expect("remember")
			r := *f.goal.Memory
			r.State, r.OperationID = "applied", "remember-operation"
			r.AAR = &protocol.GoalAAR{Intended: "i", Happened: "h", Why: "w", SustainImprove: "s"}
			r.Counts = &protocol.MemoryDecisionCounts{Self: &protocol.MemorySelfCounts{Improve: 1}}
			f.result(remember, r.OperationID, r)
			report = &r
			f.goal.Memory = report
		case "skipped":
			f.goal.Checkpoint, f.goal.Sequence = d.Checkpoint, f.goal.Sequence+3
			f.goal.LastResult = &protocol.GoalOperationResult{OperationID: "operation-review", Kind: "reflect", Outcome: "skipped", Error: "limit"}
			report = &protocol.GoalMemoryReport{State: "skipped", Reason: "limit", PolicySHA256: f.goal.Policy.SHA256}
			f.goal.Memory = report
		case "unreadable":
			memoryFixtureReflect(f, d, "not a proposal")
		case "lost":
			f.goal.Checkpoint, f.goal.Sequence, f.goal.LastResult = d.Checkpoint, f.goal.Sequence+3, nil
		case "out of budget":
			memoryFixtureReflect(f, d, aarReply)
			f.goal.Usage.Decisions = f.goal.Limits.Decisions - 1
		}
		hold, after := heldAt(f)
		if hold != plainHold || after.Memory == nil || report != nil && !reflect.DeepEqual(after.Memory, report) {
			t.Fatalf("%s: the hold after the review changed its reason or lost the review's report: %+v %+v", outcome, hold, after.Memory)
		}
		after.Memory = nil
		if !reflect.DeepEqual(after, plain) {
			t.Fatalf("%s: the hold after the review does not stand where the plain hold would:\n%+v\n%+v", outcome, after, plain)
		}
	}
}

func TestARelayCheckedByTheEngineStillReviews(t *testing.T) {
	for _, scope := range []string{"all", "user"} {
		f := acceptedMemoryFixture(t)
		f.goal.Spec.Template.MemoryScope = scope
		queries := aarFixtureMemory(f, nil)
		var op protocol.GoalReflectOperation
		_ = json.Unmarshal(f.expect("reflect").Payload, &op)
		if !op.AAR || len(op.Sources) == 0 {
			t.Fatalf("an engine-checked relay with scope %s is not reviewed: %+v", scope, op)
		}
		if scope == "user" && len(*queries) != 0 || scope == "all" && len(*queries) == 0 {
			t.Fatalf("scope %s read memory %d times: %q", scope, len(*queries), *queries)
		}
		for _, query := range *queries {
			if !strings.Contains(query, "scope=workspace") {
				t.Fatalf("a goal policy asked for memory it may not read: %q", query)
			}
		}
	}
}

func TestTheEngineSuppliesTheReviewsSelfLessons(t *testing.T) {
	f := acceptedMemoryFixture(t)
	f.goal.Spec.Template.MemoryScope = "all"
	queries := aarFixtureMemory(f, nil)
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(f.expect("reflect").Payload, &op)
	if !op.AAR || op.Request.Instructions != protocol.GoalAARInstructions("user") {
		t.Fatalf("the review does not keep its self lessons at user scope: %+v", op)
	}
	for _, query := range *queries {
		if !strings.Contains(query, "related=true") {
			t.Fatalf("the policy listed self lessons the engine supplies: %q", query)
		}
	}
}

func TestAFailedRelaysReviewTakesTheEngineSelfLessons(t *testing.T) {
	f := newGoalFixture(t, true)
	pending := f.compared()
	f.goal.Checkpoint = pending.Checkpoint
	f.goal.Sequence += 3
	f.goal.LastResult = &protocol.GoalOperationResult{OperationID: "operation-accept", Kind: "accept", Outcome: "failed",
		Error: "run conflict: completion audit found 1 problem(s); fix the code or the claim in a new run: notes.txt:2 (placeholder): adds a TODO, FIXME or XXX marker",
		Audit: []protocol.AuditFinding{{Kind: "placeholder", File: "notes.txt", Line: 2, Text: "TODO: finish this.",
			Reason: "adds a TODO, FIXME or XXX marker", RunID: "run-1"}}}
	f.goal.Usage.Repairs = f.goal.Limits.Repairs
	f.goal.Grants.MemoryWrite, f.goal.Spec.Template.MemoryScope = true, "all"
	queries := aarFixtureMemory(f, nil)
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(f.expect("reflect").Payload, &op)
	if !op.AAR || op.Request.Instructions != protocol.GoalAARInstructions("user") || len(*queries) != 0 {
		t.Fatalf("a failed relay's review does not take the engine's self lessons: %+v %q", op, *queries)
	}
}

func TestASourceIdentityIsItsReferenceOnly(t *testing.T) {
	source := protocol.MemorySource{Workspace: "/work", RunID: "run-2", Sequence: 6, SHA256: strings.Repeat("c", 64),
		Quote: "the final line", Start: 4, End: 18, Speaker: "agent", Evidence: "verdict"}
	identity := goalMemorySourceIdentity(source)
	if identity != (protocol.MemorySource{Workspace: "/work", RunID: "run-2", Sequence: 6, SHA256: strings.Repeat("c", 64)}) || identity.Validate() != nil {
		t.Fatalf("a quoted source's identity keeps its span: %+v %v", identity, identity.Validate())
	}
}

func TestAReviewSendsAnotherGoalsQuotedSourceBackAsStored(t *testing.T) {
	f := acceptedMemoryFixture(t)
	var entry map[string]any
	if err := json.Unmarshal(selfLessonFixture(f, "lesson-verdict", "self", "held", "2026-11-21T00:00:00Z"), &entry); err != nil {
		t.Fatal(err)
	}
	source := protocol.MemorySource{Workspace: "/work", RunID: "run-other", Sequence: 1857, SHA256: strings.Repeat("c", 64),
		Quote: "the final line", Start: 4, End: 18, Speaker: "agent", Evidence: "verdict"}
	entry["metadata"].(map[string]any)["sources"] = []protocol.MemorySource{source}
	aarFixtureMemory(f, []json.RawMessage{goalRaw(entry)})
	var op protocol.GoalReflectOperation
	_ = json.Unmarshal(f.expect("reflect").Payload, &op)
	if !op.AAR || !slices.Contains(op.Sources, source) {
		t.Fatalf("another goal's quoted source is not sent back as stored: %+v", op.Sources)
	}
}
