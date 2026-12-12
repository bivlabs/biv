package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const trackIntentDoc = `{"version":1,"original":{"text":"Build the site"},"caller":{"kind":"human"},"definition":{"objective":"Ship the example site","scope":[],"exclusions":[],"constraints":[],"criteria":[` +
	`{"id":"c1","text":"Every changed document has its Korean twin"},{"id":"c2","text":"The pinned checks pass"},{"id":"c3","text":"The page reads well"}]}}`

func trackIntent(t *testing.T) protocol.IntentRecord {
	t.Helper()
	if _, err := protocol.ParseIntentDocument([]byte(trackIntentDoc)); err != nil {
		t.Fatalf("fixture intent is invalid: %v", err)
	}
	return protocol.IntentRecord{Change: protocol.IntentChange{Document: json.RawMessage(trackIntentDoc)}}
}

func trackReceipt(intent protocol.IntentRecord, verdicts ...string) protocol.IntentComparisonReceipt {
	var criteria []protocol.IntentVerdict
	for i, verdict := range verdicts {
		criteria = append(criteria, protocol.IntentVerdict{ID: fmt.Sprintf("c%d", i+1), Verdict: verdict})
	}
	return protocol.IntentComparisonReceipt{Intent: intent, Comparison: protocol.IntentComparison{Criteria: criteria}}
}

func TestATrackRecordCountsFinishedRelaysAndTheirComparisons(t *testing.T) {
	t0 := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	intent := trackIntent(t)
	relays := []protocol.Goal{
		{ID: "A", State: "complete", CreatedAt: t0, UpdatedAt: t0.Add(20 * time.Minute),
			Usage: protocol.GoalUsage{ModelCalls: 4}, Notes: []protocol.GoalNote{{Text: "use the light theme"}}},
		{ID: "B", State: "complete", CreatedAt: t0, UpdatedAt: t0.Add(40 * time.Minute), Usage: protocol.GoalUsage{Repairs: 2, ModelCalls: 9}},
		{ID: "C", State: "incomplete", CreatedAt: t0, UpdatedAt: t0.Add(time.Hour), Usage: protocol.GoalUsage{Repairs: 3, ModelCalls: 12},
			Reason: "repair budget exhausted: checks failed\nfirst failing check: test"},
		{ID: "D", State: "incomplete", Completion: &protocol.GoalCompletion{Reason: "deadline reached"}},
		{ID: "E", State: "stopped", Usage: protocol.GoalUsage{ModelCalls: 1}},
	}
	comparisons := map[string][]protocol.IntentComparisonReceipt{
		"A": {trackReceipt(intent, "met", "met")},
		"B": {trackReceipt(intent, "not_met", "met", "not_verifiable"), trackReceipt(intent, "met", "met", "met")},
		"C": {trackReceipt(intent, "not_met", "not_met")},
	}
	got := countTrackRecord(relays, comparisons)
	want := TrackRecord{
		Relays: 5, Complete: 2, Incomplete: 2, Stopped: 1, Clean: 1,
		Repairs: 5, ModelCalls: 26, Notes: 1, Median: 40 * time.Minute,
		Unmet: []TrackCount{{"Every changed document has its Korean twin", 2}, {"The pinned checks pass", 1}},
		Ends:  []TrackCount{{"deadline reached", 1}, {"repair budget exhausted: checks failed", 1}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("track record\n got %+v\nwant %+v", got, want)
	}
	if got := trackMedian([]time.Duration{4, 1, 3, 2}); got != 2 {
		t.Fatalf("the middle of an even count is the mean of the two middle ones: %v", got)
	}
	if got := trackTop(map[string]int{"d": 1, "a": 2, "c": 1, "b": 2}); fmt.Sprint(got) != "[{a 2} {b 2} {c 1}]" {
		t.Fatalf("top keeps three, most first, ties in text order: %v", got)
	}
	if got := trackLine(strings.Repeat("x", 130), "none"); len([]rune(got)) != 120 || !strings.HasSuffix(got, "…") {
		t.Fatalf("a long line is cut to 120 characters: %q", got)
	}
	if got := trackLine(" \n", "none"); got != "none" {
		t.Fatalf("an empty text takes the fallback: %q", got)
	}
	unknown := trackReceipt(protocol.IntentRecord{}, "not_met")
	if got := countTrackRecord([]protocol.Goal{{ID: "F", State: "complete"}}, map[string][]protocol.IntentComparisonReceipt{"F": {unknown}}); fmt.Sprint(got.Unmet) != "[{c1 1}]" {
		t.Fatalf("a criterion without readable text is named by its ID: %v", got.Unmet)
	}
}

type trackCore struct {
	t        *testing.T
	goals    []string
	events   map[string][]string
	requests []string
}

func (core *trackCore) client() *Client {
	return &Client{http: &http.Client{Transport: goalHTTPFunc(func(request *http.Request) (*http.Response, error) {
		core.requests = append(core.requests, request.URL.Path)
		body, status := "", http.StatusNotFound
		switch {
		case request.URL.Path == "/v1/goals" && request.URL.Query().Get("workspace") == "/work":
			var listed []string
			for _, raw := range core.goals {
				var goal map[string]json.RawMessage
				var id string
				_ = json.Unmarshal([]byte(raw), &goal)
				_ = json.Unmarshal(goal["id"], &id)
				if events := core.events[id]; len(events) > 0 {
					var last protocol.GoalEvent
					_ = json.Unmarshal([]byte(events[len(events)-1]), &last)
					goal["sequence"] = json.RawMessage(fmt.Sprint(last.Sequence))
				}
				listed = append(listed, string(goalRaw(goal)))
			}
			body, status = "["+strings.Join(listed, ",")+"]", http.StatusOK
		case strings.HasPrefix(request.URL.Path, "/v1/goals/") && strings.HasSuffix(request.URL.Path, "/events"):
			id := strings.TrimSuffix(strings.TrimPrefix(request.URL.Path, "/v1/goals/"), "/events")
			if len(core.events[id]) == 0 {
				body, status = "", http.StatusOK
				break
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
				Body:    io.NopCloser(io.MultiReader(strings.NewReader(strings.Join(core.events[id], "\n")+"\n"), openStream{request.Context()})),
				Request: request}, nil
		default:
			body = `{"error":"not found"}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
	})}}
}

func trackGoal(t *testing.T, id, state string, lead bool, comparison string, updated time.Time) string {
	t.Helper()
	cp := map[string]any{"version": 1, "stage": "done"}
	if lead {
		cp["lead"] = true
	}
	if comparison != "" {
		cp["comparison_run_id"] = comparison
	}
	raw, err := json.Marshal(map[string]any{"id": id, "sequence": 1, "control_revision": 1, "state": state,
		"created_at": updated.Add(-time.Minute), "updated_at": updated, "intent": goalTestIntent(t, trackIntentDoc, 1),
		"spec": map[string]any{"request_id": "req-" + id, "template": map[string]any{"workspace": "/work"}}, "checkpoint": cp})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func trackEvent(t *testing.T, id string, sequence int, goal string) string {
	t.Helper()
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal([]byte(goal), &snapshot); err != nil {
		t.Fatal(err)
	}
	snapshot["sequence"] = json.RawMessage(fmt.Sprint(sequence))
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`{"version":1,"sequence":%d,"goal_id":%q,"kind":"goal_observed","time":"2026-11-21T10:00:00Z","goal":%s}`, sequence, id, raw)
}

func TestATrackRecordReadsOnlyFinishedRelaysAndCountsUnreadComparisons(t *testing.T) {
	t0 := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	core := &trackCore{t: t, events: map[string][]string{}}
	core.goals = []string{
		trackGoal(t, "G1", "complete", true, "C2", t0.Add(3*time.Hour)),
		trackGoal(t, "G2", "active", true, "C9", t0.Add(4*time.Hour)),
		trackGoal(t, "G3", "complete", false, "C8", t0.Add(5*time.Hour)),
		trackGoal(t, "G4", "stopped", true, "C5", t0.Add(time.Hour)),
	}
	core.events["G1"] = []string{
		trackEvent(t, "G1", 1, trackGoal(t, "G1", "active", true, "C1", t0)),
		trackEvent(t, "G1", 2, trackGoal(t, "G1", "active", true, "C2", t0)),
		trackEvent(t, "G1", 3, trackGoal(t, "G1", "complete", true, "C2", t0)),
	}
	record, err := core.client().TrackRecord(t.Context(), "/work")
	if err != nil {
		t.Fatal(err)
	}
	if record.Relays != 2 || record.Complete != 1 || record.Stopped != 1 || record.Unread != 3 || record.More {
		t.Fatalf("finished relays or unread comparisons miscounted: %+v", record)
	}
	for _, path := range core.requests {
		if strings.Contains(path, "G2") || strings.Contains(path, "G3") || strings.Contains(path, "C8") || strings.Contains(path, "C9") {
			t.Fatalf("read a goal that is not a finished relay: %v", core.requests)
		}
	}
	if countPaths(core.requests, "/v1/runs/C1") != 1 || countPaths(core.requests, "/v1/runs/C2") != 1 || countPaths(core.requests, "/v1/runs/C5") != 1 {
		t.Fatalf("each named comparison is read once: %v", core.requests)
	}
}

func TestATrackRecordReadsTheNewestRelaysOnly(t *testing.T) {
	t0 := time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	core := &trackCore{t: t, events: map[string][]string{}}
	for i := range TrackRecordRelays + 1 {
		core.goals = append(core.goals, trackGoal(t, fmt.Sprintf("R%02d", i), "complete", true, "", t0.Add(time.Duration(i)*time.Hour)))
	}
	record, err := core.client().TrackRecord(t.Context(), "/work")
	if err != nil {
		t.Fatal(err)
	}
	if record.Relays != TrackRecordRelays || !record.More || slices.Contains(core.requests, "/v1/goals/R00/events") ||
		!slices.Contains(core.requests, "/v1/goals/R20/events") {
		t.Fatalf("the newest relays were not the ones read: %+v %v", record, core.requests)
	}
}

func countPaths(paths []string, want string) int {
	n := 0
	for _, path := range paths {
		if path == want {
			n++
		}
	}
	return n
}

type openStream struct{ ctx context.Context }

func (s openStream) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}
