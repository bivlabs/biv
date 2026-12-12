package client

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

type assessmentFixture struct {
	comparison   protocol.IntentComparison
	subjectState protocol.State
	sourceState  protocol.State
	subject      []map[string]any
}

func TestIntentComparisonPreservesOriginalCriteriaAndActualEvidence(t *testing.T) {
	fixture := newAssessmentFixture(t, 2)
	c := assessmentClient(t, fixture)
	result, err := c.IntentComparison(t.Context(), "assessment")
	if err != nil {
		t.Fatal(err)
	}
	if !result.AllMet || len(result.Comparison.Criteria) != 2 || len(result.Evidence) != 1 ||
		result.Evidence[0].Sequence != 3 || result.Source.Sequence != 2 {
		t.Fatalf("comparison lost its original proof: %+v", result)
	}
	data, err := json.Marshal(result)
	if err != nil || !strings.Contains(string(data), "9007199254740993") ||
		!strings.Contains(string(data), "Original bounded task") {
		t.Fatalf("original source data was lost: %s %v", data, err)
	}
	fixture.subjectState = protocol.Failed
	fixture.subject[3]["run"].(map[string]any)["state"] = protocol.Failed
	result, err = c.IntentComparison(t.Context(), "assessment")
	if err != nil || result.AllMet {
		t.Fatalf("failed subject reported as achieved: %+v %v", result, err)
	}
}

func TestIntentComparisonRejectsUnsupportedOrSubstitutedProof(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*assessmentFixture)
	}{
		{"missing criterion", func(f *assessmentFixture) { f.comparison.Criteria = f.comparison.Criteria[:1] }},
		{"substituted criterion", func(f *assessmentFixture) { f.comparison.Criteria[0].ID = "new-scope" }},
		{"failed tool", func(f *assessmentFixture) { f.subject[2]["message"].(map[string]any)["is_error"] = true }},
		{"assistant claim", func(f *assessmentFixture) { f.subject[2]["message"].(map[string]any)["role"] = "assistant" }},
		{"unexecuted call", func(f *assessmentFixture) { f.comparison.Criteria[0].Evidence[0].Sequence = 2 }},
		{"failed assessor", func(f *assessmentFixture) { f.sourceState = protocol.Failed }},
		{"unfinished subject prefix", func(f *assessmentFixture) { f.comparison.Subject.Sequence = 3 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAssessmentFixture(t, 2)
			tc.mutate(fixture)
			if _, err := assessmentClient(t, fixture).IntentComparison(t.Context(), "assessment"); err == nil {
				t.Fatal("unsupported comparison became an achieved result")
			}
		})
	}
}

func TestComparisonPreparationIsReadOnlyAndPinsTheSamePrefix(t *testing.T) {
	fixture := newAssessmentFixture(t, 1)
	c := assessmentClient(t, fixture)
	input := protocol.Request{RequestID: "assessment-request", Provider: "openai", Auth: "oauth",
		Model: "fixture", Workspace: "/work", Mode: "plan", MaxTurns: 4, MaxTokens: 1024, Timeout: 30,
		SessionID: "author", MemoryScope: "workspace", MemoryQuery: "author preference"}
	first, err := c.PrepareIntentComparison(t.Context(), input, fixture.comparison.Subject)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.PrepareIntentComparison(t.Context(), input, fixture.comparison.Subject)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) || first.Intent == nil || *first.Intent != fixture.comparison.Intent ||
		first.SourceRunID != "subject" || first.SourceSequence != 4 || first.ObserveWorkspace ||
		first.SessionID != "" || first.Fork != nil ||
		first.MemoryScope != input.MemoryScope || first.MemoryQuery != input.MemoryQuery ||
		first.AllowWrite || first.AllowExec || first.AllowMemoryWrite ||
		first.Provider != input.Provider || first.Auth != input.Auth || first.Model != input.Model {
		t.Fatalf("preparation changed the subject, route, permissions or retry: %s %s", a, b)
	}
	var contextData struct {
		Observations []struct {
			Sequence   uint64 `json:"sequence"`
			Successful bool   `json:"successful"`
			SHA256     string `json:"sha256"`
		} `json:"observations"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(first.Prompt, "\n", 2)[1]), &contextData); err != nil {
		t.Fatal(err)
	}
	original, _ := json.Marshal(fixture.subject[2])
	if len(contextData.Observations) != 1 || contextData.Observations[0].Sequence != 3 ||
		!contextData.Observations[0].Successful ||
		contextData.Observations[0].SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
		t.Fatalf("comparison evidence index is not original: %+v", contextData)
	}
	input.AllowExec = true
	if _, err := c.PrepareIntentComparison(t.Context(), input, fixture.comparison.Subject); err == nil {
		t.Fatal("closing Plan silently accepted an execution grant")
	}
}

func newAssessmentFixture(t *testing.T, criteriaCount int) *assessmentFixture {
	t.Helper()
	definition := protocol.IntentDefinition{Objective: "Complete the bounded task"}
	verdicts := []protocol.IntentVerdict{}
	for i := range criteriaCount {
		id := fmt.Sprintf("c%d", i+1)
		definition.Criteria = append(definition.Criteria, protocol.IntentCriterion{ID: id, Text: "Observe the requested behavior"})
		verdicts = append(verdicts, protocol.IntentVerdict{ID: id, Verdict: "met", Reason: "The observed check covers this behavior.",
			Evidence: []protocol.IntentEvidenceRef{{RunID: "subject", Sequence: 3}}})
	}
	doc, err := json.Marshal(protocol.IntentDocument{Version: 1, Original: protocol.IntentInput{Text: "Original bounded task"},
		Caller: protocol.IntentCaller{Kind: "human"}, Definition: &definition})
	if err != nil {
		t.Fatal(err)
	}
	ref := protocol.IntentReference{ID: "intent", Revision: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256(doc))}
	record := map[string]any{"sequence": 1, "revision": 1, "time": "2026-11-08T00:00:00Z", "sha256": ref.SHA256,
		"change": map[string]any{"id": ref.ID, "workspace": "/work", "request_id": "intake", "expected_revision": 0,
			"document": json.RawMessage(doc)}}
	request := map[string]any{"workspace": "/work", "intent": ref}
	f := &assessmentFixture{subjectState: protocol.Completed, sourceState: protocol.Completed,
		comparison: protocol.IntentComparison{Version: 1, Intent: ref,
			Subject: protocol.IntentEvidenceRef{RunID: "subject", Sequence: 4}, Criteria: verdicts}}
	f.subject = []map[string]any{
		{"sequence": 1, "run_id": "subject", "kind": "state", "run": assessmentRun("subject", protocol.Running, 1, request), "intent": record},
		{"sequence": 2, "run_id": "subject", "kind": "tool_started", "tool_call": map[string]any{"id": "check", "name": "run_command"}},
		{"sequence": 3, "run_id": "subject", "kind": "message", "message": map[string]any{
			"role": "tool", "tool_call_id": "check", "content": `{"exit_code":0,"stdout":"PASS"}`, "is_error": false},
			"native": json.RawMessage("9007199254740993")},
		{"sequence": 4, "run_id": "subject", "kind": "state", "run": assessmentRun("subject", protocol.Completed, 4, request)},
	}
	return f
}

func assessmentRun(id string, state protocol.State, sequence uint64, request any) map[string]any {
	return map[string]any{"id": id, "session_id": id + "-session", "state": state, "sequence": sequence, "request": request}
}

func assessmentClient(t *testing.T, f *assessmentFixture) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("assessment observation caused a write: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected mutation", http.StatusBadRequest)
			return
		}
		request := map[string]any{"mode": "plan", "workspace": "/work", "intent": f.comparison.Intent,
			"source_run_id": "subject", "source_sequence": f.comparison.Subject.Sequence}
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/runs/assessment":
			_ = encoder.Encode(assessmentRun("assessment", f.sourceState, 3, request))
		case "/v1/runs/assessment/events":
			block, _ := json.Marshal(f.comparison)
			for _, event := range []map[string]any{
				{"sequence": 1, "run_id": "assessment", "kind": "state", "run": assessmentRun("assessment", protocol.Running, 1, request)},
				{"sequence": 2, "run_id": "assessment", "kind": "message", "message": map[string]any{
					"role": "assistant", "content": protocol.IntentComparisonFence + "\n" + string(block) + "\n```"}},
				{"sequence": 3, "run_id": "assessment", "kind": "state", "run": assessmentRun("assessment", f.sourceState, 3, request)},
			} {
				_ = encoder.Encode(event)
			}
		case "/v1/runs/subject":
			_ = encoder.Encode(assessmentRun("subject", f.subjectState, 4, f.subject[0]["run"].(map[string]any)["request"]))
		case "/v1/runs/subject/events":
			for _, event := range f.subject {
				_ = encoder.Encode(event)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &Client{http: &http.Client{Transport: transport}}
}
