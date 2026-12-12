package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const recallText = "Decision-point memory (gate plan_agreement; JSON lines)\n" +
	`{"part":"boundary","scope":"user","name":"boundary-draft-files","revision":4,"said":"2026-11-08","text":"drafts 파일은 지우지 마"}` + "\n"

func gateReply(point, text string) map[string]any {
	return map[string]any{"point": point, "text": text, "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(text))),
		"bytes": len(text), "project_intents": []any{}, "boundaries": []any{}, "extension": json.RawMessage("9007199254740993")}
}

type recallCore struct {
	f         *goalFixture
	client    *Client
	mu        sync.Mutex
	reply     func(protocol.MemoryGateRequest) (int, any)
	gates     []protocol.MemoryGateRequest
	submitted []protocol.Request
	steered   []protocol.Instruction
	searches  []url.Values
	search    string
	spec      protocol.GoalSpec
	operation *protocol.GoalOperation
	records   map[string]json.RawMessage
}

func newRecallCore(t *testing.T, f *goalFixture) *recallCore {
	t.Helper()
	c := &recallCore{f: f,
		records: map[string]json.RawMessage{}}
	c.reply = func(r protocol.MemoryGateRequest) (int, any) { return http.StatusOK, gateReply(r.Point, recallText) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		encoder := json.NewEncoder(w)
		decode := func(v any) {
			if err := json.NewDecoder(r.Body).Decode(v); err != nil {
				t.Error(err)
			}
		}
		goal := func(sequence, revision uint64, state string) map[string]any {
			intent := c.records[c.spec.Template.Intent.ID]
			if intent == nil {
				intent = goalRaw(f.latest)
			}
			return map[string]any{"id": "goal-1", "sequence": sequence, "control_revision": revision, "state": state,
				"spec": c.spec, "intent": intent, "operation": c.operation}
		}
		switch path := r.URL.Path; {
		case r.Method == http.MethodGet && path == "/v1/models/slots":
			_ = encoder.Encode(map[string]any{"slots": []any{}})
		case r.Method == http.MethodPost && path == "/v1/memory/gate":
			var gate protocol.MemoryGateRequest
			decode(&gate)
			c.gates = append(c.gates, gate)
			status, body := c.reply(gate)
			w.WriteHeader(status)
			_ = encoder.Encode(body)
		case r.Method == http.MethodGet && path == "/v1/memory/conversations":
			c.searches = append(c.searches, r.URL.Query())
			_, _ = w.Write([]byte(c.search))
		case r.Method == http.MethodPost && path == "/v1/runs":
			var request protocol.Request
			decode(&request)
			c.submitted = append(c.submitted, request)
			_ = encoder.Encode(map[string]any{"id": "run-b", "session_id": "run-b", "state": "running", "sequence": 1, "request": request})
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/instructions"):
			var instruction protocol.Instruction
			decode(&instruction)
			c.steered = append(c.steered, instruction)
			_ = encoder.Encode(map[string]any{"run_id": strings.TrimSuffix(strings.TrimPrefix(path, "/v1/runs/"), "/instructions"),
				"request_id": instruction.RequestID, "sequence": 9})
		case r.Method == http.MethodPost && path == "/v1/intents":
			var change protocol.IntentChange
			decode(&change)
			var compact bytes.Buffer
			_ = json.Compact(&compact, change.Document)
			revision := change.ExpectedRevision + 1
			c.records[change.ID] = goalRaw(map[string]any{"sequence": revision, "revision": revision, "time": "2026-11-18T00:00:00Z",
				"sha256": fmt.Sprintf("%x", sha256.Sum256(compact.Bytes())), "change": change})
			_, _ = w.Write(c.records[change.ID])
		case r.Method == http.MethodPost && path == "/v1/goals":
			decode(&c.spec)
			_ = encoder.Encode(map[string]any{"version": 1, "sequence": 1, "goal_id": "goal-1", "kind": "admitted",
				"time": "2026-11-18T00:00:01Z", "goal": goal(1, 1, "paused")})
		case r.Method == http.MethodPost && path == "/v1/goals/goal-1/controls":
			var change protocol.GoalChange
			decode(&change)
			_ = encoder.Encode(map[string]any{"version": 1, "sequence": 2, "goal_id": "goal-1", "kind": "control",
				"time": "2026-11-18T00:00:02Z", "actor": "local_api", "human_identity": "unverified", "change": change,
				"goal": goal(2, change.ExpectedControl+1, "active")})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/events"):
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			for _, event := range f.events[strings.TrimSuffix(strings.TrimPrefix(path, "/v1/runs/"), "/events")] {
				if int(event["sequence"].(uint64)) > after {
					_ = encoder.Encode(event)
				}
			}
		case r.Method == http.MethodGet && f.runs[strings.TrimPrefix(path, "/v1/runs/")] != nil:
			_ = encoder.Encode(f.runs[strings.TrimPrefix(path, "/v1/runs/")])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	c.client = &Client{http: &http.Client{Transport: transport}}
	return c
}

func (c *recallCore) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func TestGateAndSearchAreBoundToTheirRequests(t *testing.T) {
	core := newRecallCore(t, newGoalFixture(t, true))
	request := protocol.MemoryGateRequest{Point: protocol.GatePlanAgreement, Workspace: "/work", MemoryScope: "all", GoalID: "goal-1", RunID: "run-1"}
	gate, err := core.client.Gate(t.Context(), request)
	if err != nil || gate.Text != recallText || len(core.gates) != 1 || core.gates[0] != request {
		t.Fatalf("gate %+v sent %+v: %v", gate, core.gates, err)
	}
	if raw, err := json.Marshal(gate); err != nil || !strings.Contains(string(raw), `"extension":9007199254740993`) {
		t.Fatalf("the gate reply lost a member the client does not know: %s %v", raw, err)
	}
	core.set(func() {
		core.reply = func(r protocol.MemoryGateRequest) (int, any) {
			reply := gateReply(r.Point, recallText)
			reply["sha256"] = strings.Repeat("0", 64)
			return http.StatusOK, reply
		}
	})
	if _, err := core.client.Gate(t.Context(), request); !errors.Is(err, protocol.ErrProtocol) {
		t.Fatalf("a gate reply whose digest differs from its text was accepted: %v", err)
	}
	for _, invalid := range []protocol.MemoryGateRequest{
		{Point: "anytime", Workspace: "/work", MemoryScope: "all"},
		{Point: protocol.GateOwnerNote, Workspace: "/work", MemoryScope: ""},
		{Point: protocol.GateOwnerNote, Workspace: "work", MemoryScope: "user"},
	} {
		if _, err := core.client.Gate(t.Context(), invalid); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("invalid gate request %+v: %v", invalid, err)
		}
	}

	match := `{"run_id":"R7K2QX","session_id":"S1","state":"completed","sequence":3,"time":"2026-11-14T09:05:40Z","role":"user",` +
		`"sha256":"` + strings.Repeat("c", 64) + `","excerpt":"배포는 이제 make release야","excerpt_truncated":false,"native":9007199254740993}`
	core.set(func() {
		core.search = `{"matches":[` + match + `],"complete":true,"scanned_events":41,"extension":{"n":1}}`
	})
	query := protocol.ConversationQuery{Scope: "workspace", Workspace: "/work", Query: "배포", SessionID: "S1", Limit: 3}
	found, err := core.client.SearchConversations(t.Context(), query)
	if err != nil || len(found.Matches) != 1 || found.Matches[0].Excerpt != "배포는 이제 make release야" || !found.Complete {
		t.Fatalf("search %+v: %v", found, err)
	}
	if sent := core.searches[0]; sent.Get("scope") != "workspace" || sent.Get("workspace") != "/work" || sent.Get("q") != "배포" ||
		sent.Get("session_id") != "S1" || sent.Get("limit") != "3" {
		t.Fatalf("search query %v", sent)
	}
	if raw, err := json.Marshal(found); err != nil || !strings.Contains(string(raw), `"native":9007199254740993`) || !strings.Contains(string(raw), `"extension"`) {
		t.Fatalf("the search reply lost members the client does not know: %s %v", raw, err)
	}
	other := strings.Replace(match, `"session_id":"S1"`, `"session_id":"S2"`, 1)
	for name, reply := range map[string]string{
		"other session": `{"matches":[` + other + `],"complete":true,"scanned_events":1}`,
		"over limit":    `{"matches":[` + strings.Repeat(match+",", 3) + match + `],"complete":true,"scanned_events":4}`,
	} {
		core.set(func() { core.search = reply })
		if _, err := core.client.SearchConversations(t.Context(), query); !errors.Is(err, protocol.ErrProtocol) {
			t.Fatalf("%s: a search reply outside its query was accepted: %v", name, err)
		}
	}
	for _, invalid := range []protocol.ConversationQuery{
		{Scope: "user", Workspace: "/work", Query: "x"},
		{Scope: "all", Workspace: "/work", Query: " "},
		{Scope: "all", Workspace: "/work", Query: "x", Limit: 21},
	} {
		if _, err := core.client.SearchConversations(t.Context(), invalid); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("invalid search %+v: %v", invalid, err)
		}
	}
}

func TestSubmitFromPlanNamesTheAgreementPoint(t *testing.T) {
	for _, scope := range []string{"all", ""} {
		t.Run("scope "+scope, func(t *testing.T) {
			f := newGoalFixture(t, true)
			core := newRecallCore(t, f)
			planID := f.planRun(goalPlanReply)
			request := protocol.Request{RequestID: "build-once", Provider: "openai", Auth: "oauth", Model: "fixture",
				Prompt: "Build the plan", Workspace: "/work", Mode: "work", MaxTurns: 12, MaxTokens: 4096, Timeout: 900, MemoryScope: scope}
			prepared, err := core.client.PrepareFromPlan(t.Context(), request, planID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := core.client.SubmitFromPlan(t.Context(), request, planID); err != nil {
				t.Fatalf("the user's start failed: %v", err)
			}
			sent := core.submitted[0]
			if (sent.MemoryGate != nil) != (scope != "") || scope != "" && sent.MemoryGate.Point != protocol.GatePlanAgreement {
				t.Fatalf("agreement point with scope %q: %+v", scope, sent.MemoryGate)
			}
			if len(core.gates) != 0 || sent.Instructions != prepared.Instructions || sent.Prompt != request.Prompt {
				t.Fatalf("gates %+v, instructions appended %q, prompt %q",
					core.gates, strings.TrimPrefix(sent.Instructions, prepared.Instructions), sent.Prompt)
			}
		})
	}
}

func TestStartRelayCarriesReadOnlyMemoryAndNamesTheAgreementPoint(t *testing.T) {
	f := newGoalFixture(t, false)
	core := newRecallCore(t, f)
	planID := f.planRun(relayPlanReply)
	template := protocol.Request{RequestID: "build-1", Provider: "openai", Auth: "oauth", Model: "fixture", Prompt: "Start the agreed plan",
		Workspace: "/work", Mode: "work", MaxTurns: 12, MaxTokens: 4096, Timeout: 900, MemoryScope: "all"}
	started, err := core.client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: strings.Repeat("c", 64), Limits: RelayLimits(time.Now())})
	if err != nil || started.Goal == nil || started.Goal.State != "active" {
		t.Fatalf("the relay did not start: %+v %v", started, err)
	}
	var seed protocol.GoalCheckpoint
	if err := protocol.DecodeGoalJSON(core.spec.Checkpoint, &seed); err != nil {
		t.Fatal(err)
	}
	if core.spec.Template.MemoryScope != "all" || core.spec.Template.AllowMemoryWrite || !core.spec.Grants.MemoryWrite {
		t.Fatalf("the relay reads memory and may write it only through its review: scope %q write %v grant %v",
			core.spec.Template.MemoryScope, core.spec.Template.AllowMemoryWrite, core.spec.Grants.MemoryWrite)
	}
	if seed.AgreementRecall != "" || len(core.gates) != 0 || core.spec.Template.MemoryGate == nil ||
		core.spec.Template.MemoryGate.Point != protocol.GatePlanAgreement {
		t.Fatalf("the relay prefetched memory instead of recording its point: seed %+v gates %+v template %+v",
			seed, core.gates, core.spec.Template.MemoryGate)
	}

	for _, lead := range []bool{false, true} {
		typed := newGoalFixture(t, true)
		typed.goal.Spec.Template.MemoryScope = "all"
		typed.goal.Spec.Template.MemoryGate = &protocol.RunMemoryGate{Point: protocol.GatePlanAgreement}
		if lead {
			typed.goal.Spec.Template.MaxTasks = 4
		}
		typed.agreedSeed(typed.planRun(goalPlanReply), relayChecks)
		if first := typed.expect("submit"); gatePoint(t, first) != protocol.GatePlanAgreement {
			t.Fatalf("lead %v: first agreement did not use the engine-owned point: %s", lead, first.Payload)
		}
	}
}

func TestARelayNoteLeavesItsRecallToTheEngine(t *testing.T) {
	note := protocol.GoalChange{RequestID: "note-1", ExpectedControl: 4, Action: "note", Reason: "배포는 하지 마"}
	f := newGoalFixture(t, true)
	core := newRecallCore(t, f)
	core.operation = &protocol.GoalOperation{ID: "op", Kind: "submit", RunID: "run-live"}
	core.spec = f.goal.Spec
	core.spec.Template.MemoryScope = "all"
	pin := f.latest.Reference()
	core.spec.Template.Intent = &pin
	receipt, err := core.client.ChangeGoal(t.Context(), "goal-1", note)
	if err != nil {
		t.Fatalf("the user's note failed: %v", err)
	}
	if receipt.Change == nil || receipt.Change.Reason != note.Reason || receipt.Change.RequestID != note.RequestID {
		t.Fatalf("the original control changed: %+v", receipt.Change)
	}
	if len(core.gates) != 0 || len(core.steered) != 0 {
		t.Fatalf("gates %+v, steered %+v", core.gates, core.steered)
	}
}
