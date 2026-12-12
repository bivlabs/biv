package client

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

const ideasReply = "Done.\n```biv-proposals\n" +
	`{"version":1,"items":[{"id":"csv","title":"CSV export","detail":"Export the totals.","rationale":"The task only asks for totals."}]}` +
	"\n```"

func inboxEntry(key, title string, count int, state string) map[string]any {
	return map[string]any{"key": "p" + strings.Repeat(key, 24), "title": title, "content": title + " detail",
		"rationale": "Outside the task.", "count": count, "first_seen": "2026-11-10T00:00:00Z", "last_seen": "2026-11-11T00:00:00Z",
		"sources": []any{map[string]any{"run_id": "run-old", "sequence": 4, "sha256": strings.Repeat("c", 64), "item_id": "idea"}},
		"state":   state, "native": json.RawMessage("9007199254740993")}
}

type inboxCore struct {
	f                          *goalFixture
	entries                    []map[string]any
	activity                   []byte
	inboxStatus, collectStatus int
	conflict                   string
	calls                      []string
	reports                    []protocol.ProposalReport
	changes                    []protocol.ProposalStateChange
}

func (c *inboxCore) install() {
	base := c.f.client.http.Transport
	c.f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
		respond := func(status int, body []byte) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
		}
		call := r.Method + " " + r.URL.Path
		switch {
		case call == "GET /v1/goals/goal/activity":
			return respond(200, c.activity)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/proposals"):
			c.calls = append(c.calls, call)
			if c.collectStatus != 0 {
				return respond(c.collectStatus, []byte(`{"error":"refused"}`))
			}
			var report protocol.ProposalReport
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				c.f.t.Fatal(err)
			}
			c.reports = append(c.reports, report)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/runs/"), "/proposals")
			return respond(201, goalRaw(map[string]any{"sequence": report.SourceSequence + 1, "run_id": id, "kind": "proposal_recorded", "proposal": report}))
		case call == "GET /v1/proposals":
			c.calls = append(c.calls, call)
			if c.inboxStatus != 0 {
				return respond(c.inboxStatus, []byte(`{"error":"inbox unavailable"}`))
			}
			return respond(200, goalRaw(map[string]any{"workspace": r.URL.Query().Get("workspace"), "entries": c.entries}))
		case call == "POST /v1/proposals/state":
			c.calls = append(c.calls, call)
			var change protocol.ProposalStateChange
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
				c.f.t.Fatal(err)
			}
			c.changes = append(c.changes, change)
			if change.Key == c.conflict {
				return respond(409, []byte(`{"error":"state changed"}`))
			}
			return respond(201, goalRaw(map[string]any{"workspace": change.Workspace, "key": change.Key, "from": change.From,
				"to": change.To, "request_id": change.RequestID, "revision": len(c.changes), "changed_at": "2026-11-18T00:00:00Z"}))
		}
		return base.RoundTrip(r)
	})
}

func ideasRun(f *goalFixture) protocol.GoalRunReference {
	id := "run-ideas"
	pin := f.goal.Intent.Reference()
	request := f.goal.Spec.Template
	request.Intent, request.Goal = &pin, &protocol.GoalReference{ID: f.goal.ID, OperationID: "operation-ideas"}
	f.runs[id] = assessmentRun(id, protocol.Completed, 1, request)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Running, 1, request), "intent": f.goal.Intent})
	reply := f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": ideasReply}})
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Completed, 3, request)})
	return protocol.GoalRunReference{ID: id, OperationID: "operation-ideas", Sequence: 3, State: protocol.Completed,
		Intent: &pin, FinalReply: &reply}
}

func finishedRelay(t *testing.T) *inboxCore {
	f := acceptedMemoryFixture(t)
	memoryFixtureSearch(f, nil)
	memoryFixtureReflect(f, f.expect("reflect"), "Malformed auxiliary output")
	finish := f.expect("finish")
	f.goal.Checkpoint, f.goal.State = finish.Checkpoint, "complete"
	f.goal.Memory.State, f.goal.Memory.Reason = "failed", "reflection failed"
	f.goal.LastResult.Outcome = "failed"
	runs := []protocol.GoalRunReference{ideasRun(f)}
	core := &inboxCore{f: f, activity: goalRaw(map[string]any{"goal": f.goal, "runs": runs}), entries: []map[string]any{
		inboxEntry("a", "CSV export", 1, "recorded"), inboxEntry("b", "Dark theme", 3, "recorded"),
		inboxEntry("c", "Offline mode", 2, "recorded"), inboxEntry("d", "Sync", 1, "recorded"),
		inboxEntry("e", "Reported", 5, "in_report"), inboxEntry("f", "Chosen", 4, "chosen")}}
	core.install()
	return core
}

func TestRelayFinishCollectsProposalsAndNamesRecordedEntries(t *testing.T) {
	core := finishedRelay(t)
	core.conflict = "p" + strings.Repeat("d", 24)
	result, err := core.f.client.GoalResult(t.Context(), "goal")
	if err != nil || result.Acceptance == nil || result.Inbox == nil {
		t.Fatalf("finished relay lost its result: %+v %v", result, err)
	}
	if result.Inbox.Error != "" || result.Inbox.Line != "ideas inbox: 3 new · Dark theme ×3 · Offline mode ×2 · CSV export" {
		t.Fatalf("unexpected inbox report: %+v", result.Inbox)
	}
	want := []string{"POST /v1/runs/run-ideas/proposals", "GET /v1/proposals"}
	for range 4 {
		want = append(want, "POST /v1/proposals/state")
	}
	if !slices.Equal(core.calls, want) {
		t.Fatalf("collection, read and report ran out of order: %v", core.calls)
	}
	for i, key := range []string{"a", "b", "c", "d"} {
		expected := protocol.NewProposalStateChange("/work", "p"+strings.Repeat(key, 24), protocol.ProposalRecorded, protocol.ProposalInReport)
		if core.changes[i] != expected {
			t.Fatalf("report changed an entry other than recorded to in_report: %+v", core.changes[i])
		}
	}
	if len(result.Inbox.Entries) != 3 || slices.ContainsFunc(result.Inbox.Entries, func(e protocol.ProposalInboxEntry) bool { return e.Title == "Sync" }) {
		t.Fatalf("an entry changed elsewhere was reported: %+v", result.Inbox.Entries)
	}
}

func TestRelayFinishWithoutTheInboxStillFinishes(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		setup        func(*inboxCore)
		calls        int
	}{
		{"collection refused", "collect the proposals of run run-ideas", func(c *inboxCore) { c.collectStatus = 400 }, 1},
		{"inbox unavailable", "read the proposal inbox", func(c *inboxCore) { c.inboxStatus = 500 }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core := finishedRelay(t)
			tc.setup(core)
			result, err := core.f.client.GoalResult(t.Context(), "goal")
			if err != nil || result.Acceptance == nil || result.Inbox == nil {
				t.Fatalf("an inbox failure failed the finish: %+v %v", result, err)
			}
			if result.Inbox.Line != "" || !strings.Contains(result.Inbox.Error, tc.reason) || len(core.changes) != 0 || len(core.calls) != tc.calls {
				t.Fatalf("inbox failure was not recorded or still changed states: %+v %v", result.Inbox, core.calls)
			}
		})
	}
}

func TestInboxAfterRunCollectsThenReturnsRecordedEntries(t *testing.T) {
	f := newGoalFixture(t, true)
	ideasRun(f)
	core := &inboxCore{f: f, entries: []map[string]any{inboxEntry("a", "CSV export", 2, "recorded"), inboxEntry("b", "Chosen", 1, "chosen")}}
	core.install()
	entries, err := f.client.InboxAfterRun(t.Context(), "run-ideas")
	if err != nil || len(entries) != 1 || entries[0].Title != "CSV export" || entries[0].Count != 2 {
		t.Fatalf("helper returned other than the recorded entries: %+v %v", entries, err)
	}
	if !slices.Equal(core.calls, []string{"POST /v1/runs/run-ideas/proposals", "GET /v1/proposals"}) || len(core.changes) != 0 {
		t.Fatalf("helper did not collect before reading, or changed a state: %v", core.calls)
	}
}

func TestProposalStateReceiptMustMatchTheRequest(t *testing.T) {
	f := newGoalFixture(t, true)
	change := protocol.NewProposalStateChange("/work", "p"+strings.Repeat("a", 24), protocol.ProposalRecorded, protocol.ProposalChosen)
	for _, receipt := range []map[string]any{
		{"workspace": "/work", "key": change.Key, "from": "in_report", "to": change.To, "request_id": change.RequestID, "revision": 1, "changed_at": "2026-11-18T00:00:00Z"},
		{"workspace": "/work", "key": change.Key, "from": change.From, "to": change.To, "request_id": change.RequestID, "revision": 0, "changed_at": "2026-11-18T00:00:00Z"},
	} {
		base := f.client.http.Transport
		f.client.http.Transport = goalHTTPFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method != http.MethodPost {
				return base.RoundTrip(r)
			}
			return &http.Response{StatusCode: 201, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(goalRaw(receipt)))), Request: r}, nil
		})
		if _, err := f.client.ChangeProposalState(t.Context(), change); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("substituted receipt accepted: %v", err)
		}
		f.client.http.Transport = base
	}
}

func TestACompletedRelayReportsTheAgreedChecksAsAProposal(t *testing.T) {
	met := finishedRelay(t)
	plain, err := met.f.client.GoalResult(t.Context(), "goal")
	if err != nil {
		t.Fatal(err)
	}
	for _, proposal := range plain.Proposals {
		for _, item := range proposal.Items {
			if strings.HasPrefix(item.ID, goalReportedPrefix) {
				t.Fatalf("a met verdict on the agreed checks became a proposal: %+v", item)
			}
		}
	}
	core := finishedRelay(t)
	f := core.f
	var cp protocol.GoalCheckpoint
	if err := protocol.DecodeGoalJSON(f.goal.Checkpoint, &cp); err != nil {
		t.Fatal(err)
	}
	changed := false
	for _, event := range f.events[cp.Comparison] {
		message, _ := event["message"].(map[string]any)
		content, _ := message["content"].(string)
		head, rest, found := strings.Cut(content, protocol.IntentComparisonFence+"\n")
		if !found {
			continue
		}
		body, tail, _ := strings.Cut(rest, "\n```")
		var report protocol.IntentComparison
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			t.Fatal(err)
		}
		for i := range report.Quality {
			if report.Quality[i].ID == "quality-checks" {
				report.Quality[i].Verdict, report.Quality[i].Reason = "not_met", "The agreed check asserts only text."
			}
		}
		message["content"] = head + protocol.IntentComparisonFence + "\n" + string(goalRaw(report)) + "\n```" + tail
		changed = true
	}
	if !changed {
		t.Fatal("the finished relay has no recorded comparison")
	}
	result, err := core.f.client.GoalResult(t.Context(), "goal")
	if err != nil || result.Acceptance == nil {
		t.Fatalf("the completed relay lost its result: %+v %v", result, err)
	}
	for _, proposal := range result.Proposals {
		for _, item := range proposal.Items {
			if item.ID == goalReportedID(cp.Checks) && item.Detail == "The agreed check asserts only text." {
				return
			}
		}
	}
	t.Fatalf("the closing report does not carry the pinned checks' verdict: %+v", result.Proposals)
}

func TestThePinnedChecksProposalIsRecordedOncePerDigest(t *testing.T) {
	for _, holder := range []string{"", "run-other", "self"} {
		core := finishedRelay(t)
		f := core.f
		var cp protocol.GoalCheckpoint
		if err := protocol.DecodeGoalJSON(f.goal.Checkpoint, &cp); err != nil {
			t.Fatal(err)
		}
		for _, event := range f.events[cp.Comparison] {
			message, _ := event["message"].(map[string]any)
			content, _ := message["content"].(string)
			if !strings.Contains(content, protocol.IntentComparisonFence) {
				continue
			}
			message["content"] = strings.Replace(content, `"id":"quality-checks","verdict":"met"`, `"id":"quality-checks","verdict":"not_met"`, 1)
		}
		id := goalReportedID(cp.Checks)
		if holder != "" {
			run := holder
			if run == "self" {
				run = cp.Comparison
			}
			entry := inboxEntry("9", "Strengthen the agreed checks", 1, "recorded")
			entry["sources"] = []any{map[string]any{"run_id": run, "sequence": 3, "sha256": strings.Repeat("c", 64), "item_id": id}}
			core.entries = append(core.entries, entry)
		}
		result, err := core.f.client.GoalResult(t.Context(), "goal")
		if err != nil {
			t.Fatal(err)
		}
		recorded := false
		for _, report := range core.reports {
			for _, item := range report.Items {
				recorded = recorded || item.ID == id
			}
		}
		if recorded != (holder != "run-other") {
			source := ""
			if result.Comparison != nil {
				source = result.Comparison.Source.RunID
			}
			t.Fatalf("holder %q: the pinned checks' proposal recorded %v; inbox %+v; comparison %s source %s; calls %v", holder, recorded, result.Inbox, cp.Comparison, source, core.calls)
		}
	}
}
