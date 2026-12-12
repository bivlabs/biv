package client

import (
	"bytes"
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
	"sync"
	"testing"
	"time"

	"github.com/bivlabs/biv/internal/protocol"
)

const relayPlanReply = "```biv-intent\n" +
	`{"version":1,"definition":{"objective":"Add a dry-run flag to sync","scope":["sync command"],"exclusions":[],"constraints":[],"criteria":[{"id":"c1","text":"sync --dry-run lists the hosts and changes nothing"}]}}` +
	"\n```\n" + goalPlanReply

func (f *goalFixture) planRun(text string) string {
	f.t.Helper()
	f.counter++
	id := fmt.Sprintf("run-%d", f.counter)
	request := protocol.Request{RequestID: "plan-" + id, Provider: "openai", Auth: "oauth", Model: "fixture",
		Prompt: "Keep the original bounded task", Workspace: "/work", Mode: "plan"}
	f.runs[id] = assessmentRun(id, protocol.Completed, 1, request)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Running, 1, request)})
	f.append(id, "message", map[string]any{"message": map[string]any{"role": "assistant", "content": text}})
	sequence := uint64(len(f.events[id]) + 1)
	f.append(id, "state", map[string]any{"run": assessmentRun(id, protocol.Completed, sequence, request)})
	return id
}

func (f *goalFixture) agreedSeed(planID string, checks []protocol.GoalRequiredCheck) protocol.GoalReceiptReference {
	f.t.Helper()
	plan, err := f.client.Plan(f.t.Context(), planID)
	if err != nil {
		f.t.Fatal(err)
	}
	ref := goalEventRef(plan.Source)
	f.goal.Checkpoint = goalRaw(protocol.GoalCheckpoint{Version: 1, Stage: "agreed", Intent: f.goal.Intent.Reference(), Plan: &ref, Checks: checks})
	return ref
}

func TestNewPlansRequireVerificationScopeWhileRecordedPlansStayReadable(t *testing.T) {
	for _, tc := range []struct {
		name, evidence string
		asked, ok      bool
	}{
		{"recorded plan", "", false, true},
		{"new plan missing scope", "", true, false},
		{"new plan null inputs", protocol.GraphEvidenceFence + "\n" + `{"version":1,"required_inputs":null}` + "\n```\n", true, false},
		{"new document scope", protocol.GraphEvidenceFence + "\n" + `{"version":1,"required_inputs":["docs/ideas.md"]}` + "\n```\n", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, false)
			id := f.planRun(tc.evidence + relayPlanReply)
			if tc.asked {
				var r protocol.Request
				if err := json.Unmarshal(goalRaw(f.runs[id]["request"]), &r); err != nil {
					t.Fatal(err)
				}
				r.Instructions = protocol.EvidencePlanInstructions()
				f.runs[id]["request"] = r
			}
			_, err := f.client.Plan(t.Context(), id)
			if (err == nil) != tc.ok {
				t.Fatalf("plan accepted=%t, want=%t: %v", err == nil, tc.ok, err)
			}
		})
	}
}

func TestSingleBuildFromPlanCarriesItsObservedVerificationScope(t *testing.T) {
	for _, tc := range []struct {
		name string
		plan bool
	}{
		{"new plan", true},
		{"recorded plan", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, false)
			text := relayPlanReply
			if tc.plan {
				text = protocol.GraphEvidenceFence + "\n" + `{"version":1,"required_inputs":["docs/ideas.md"],"artifact_paths":[]}` + "\n```\n" + text
			}
			id := f.planRun(text)
			input := protocol.Request{RequestID: "build", Provider: "openai", Auth: "oauth", Model: "fixture",
				Mode: "work", Prompt: "Record the idea", Workspace: "/work", AllowWrite: true}
			build, err := f.client.PrepareFromPlan(t.Context(), input, id)
			if err != nil {
				t.Fatalf("single Work was refused: %v", err)
			}
			if build.SourceRunID != id || input.Evidence != nil {
				t.Fatal("single Work lost its source or mutated the caller")
			}
			if tc.plan && (build.Evidence == nil || !reflect.DeepEqual(build.Evidence.GraphPlan.RequiredInputs, []string{"docs/ideas.md"})) {
				t.Fatalf("single Work discarded its validated inputs: %+v", build.Evidence)
			}
		})
	}
}

var relayChecks = []protocol.GoalRequiredCheck{{StepID: "verify", Argv: []string{"go", "test", "./..."}, Cwd: "/work"}}

func TestFromPlanPreservesTheAdmittedBaselineCeiling(t *testing.T) {
	for _, anchored := range []bool{false, true} {
		f := newGoalFixture(t, false)
		id := f.planRun(protocol.GraphEvidenceFence + "\n" +
			`{"version":1,"required_inputs":["docs/ideas.md"],"artifact_paths":[]}` + "\n```\n" + relayPlanReply)
		input := protocol.Request{RequestID: "build", Provider: "openai", Auth: "oauth", Model: "fixture",
			Mode: "work", Prompt: "Record the idea", Workspace: "/work", AllowWrite: true, AllowExec: true,
			Evidence: &protocol.EvidenceScope{Paths: []string{"."}, GraphPlan: &protocol.GraphEvidencePlan{
				RequiredInputs: []string{"docs/ideas.md"}, AnchorCeiling: anchored}}}
		before := evidenceScopeDigest(*input.Evidence)
		build, err := f.client.PrepareFromPlan(t.Context(), input, id)
		if err != nil {
			t.Fatal(err)
		}
		if build.Evidence == nil || build.Evidence.GraphPlan == nil ||
			build.Evidence.GraphPlan.AnchorCeiling != anchored || evidenceScopeDigest(*build.Evidence) != before ||
			evidenceScopeDigest(*input.Evidence) != before {
			t.Fatalf("from-plan changed its admitted baseline coverage: anchored=%t scope=%+v", anchored, build.Evidence)
		}
	}
}

func TestAgreedRelayStartsAtBuildFromThePlan(t *testing.T) {
	f := newGoalFixture(t, true)
	planID := f.planRun(goalPlanReply)
	ref := f.agreedSeed(planID, relayChecks)
	build := f.expect("submit")
	var request protocol.Request
	if err := json.Unmarshal(build.Payload, &request); err != nil || request.Mode != "work" || request.SourceRunID != planID ||
		request.SourceSequence != ref.Sequence || !request.AllowWrite || !request.AllowExec {
		t.Fatalf("the agreed start did not go straight to Work from the plan: %+v %v", request, err)
	}
	id := f.submit(build, "Implementation and required tests completed.", true)
	f.checked(f.expect("check"), 0, "ok  \tfixture\n")
	var review protocol.GoalReviewOperation
	if err := json.Unmarshal(f.expect("review").Payload, &review); err != nil || review.RunID != id {
		t.Fatalf("the relay did not continue to review: %+v %v", review, err)
	}
}

func TestAgreedRelayRefusesChecksTheOwnerDidNotAgree(t *testing.T) {
	f := newGoalFixture(t, true)
	f.agreedSeed(f.planRun(goalPlanReply), []protocol.GoalRequiredCheck{{StepID: "verify", Argv: []string{"true"}, Cwd: "/work"}})
	var hold protocol.GoalHoldOperation
	if err := json.Unmarshal(f.expect("hold").Payload, &hold); err != nil || !strings.Contains(hold.Reason, "pinned checks differ") {
		t.Fatalf("changed checks were not held: %+v %v", hold, err)
	}
	if hold.Code != protocol.GoalStopPolicyError {
		t.Fatalf("a policy step error held with code %q, want %q", hold.Code, protocol.GoalStopPolicyError)
	}
}

func TestStartRelayRecordsTheAgreedIntentAndStartsTheGoal(t *testing.T) {
	f := newGoalFixture(t, false)
	planID := f.planRun(protocol.GraphEvidenceFence + "\n" +
		`{"version":1,"required_inputs":["cmd","go.mod"],"artifact_paths":[".dev"]}` + "\n```\n" + relayPlanReply)
	var mu sync.Mutex
	var changes []protocol.IntentChange
	var spec protocol.GoalSpec
	var control protocol.GoalChange
	engineSlots := []protocol.ModelSlot{}
	records := map[string]json.RawMessage{}
	goal := func(sequence, revision uint64, state string) map[string]any {
		return map[string]any{"id": "goal-1", "sequence": sequence, "control_revision": revision, "state": state, "spec": spec,
			"intent": records[spec.Template.Intent.ID]}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		encoder := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models/slots":
			_ = encoder.Encode(map[string]any{"slots": engineSlots})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/intents":
			var change protocol.IntentChange
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
				t.Error(err)
			}
			changes = append(changes, change)
			var compact bytes.Buffer
			_ = json.Compact(&compact, change.Document)
			revision := change.ExpectedRevision + 1
			records[change.ID] = goalRaw(map[string]any{"sequence": revision, "revision": revision, "time": "2026-11-14T00:00:00Z",
				"sha256": fmt.Sprintf("%x", sha256.Sum256(compact.Bytes())), "change": change})
			_, _ = w.Write(records[change.ID])
		case r.Method == http.MethodPost && r.URL.Path == "/v1/goals":
			spec = protocol.GoalSpec{}
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
				t.Error(err)
			}
			_ = encoder.Encode(map[string]any{"version": 1, "sequence": 1, "goal_id": "goal-1", "kind": "admitted",
				"time": "2026-11-14T00:00:01Z", "goal": goal(1, 1, "paused")})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/goals/goal-1/controls":
			if err := json.NewDecoder(r.Body).Decode(&control); err != nil {
				t.Error(err)
			}
			_ = encoder.Encode(map[string]any{"version": 1, "sequence": 2, "goal_id": "goal-1", "kind": "control",
				"time": "2026-11-14T00:00:02Z", "actor": "local_api", "human_identity": "unverified", "change": control,
				"goal": goal(2, 2, "active")})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
			after, _ := strconv.Atoi(r.URL.Query().Get("after"))
			for _, event := range f.events[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/runs/"), "/events")] {
				if int(event["sequence"].(uint64)) > after {
					_ = encoder.Encode(event)
				}
			}
		case r.Method == http.MethodGet && f.runs[strings.TrimPrefix(r.URL.Path, "/v1/runs/")] != nil:
			_ = encoder.Encode(f.runs[strings.TrimPrefix(r.URL.Path, "/v1/runs/")])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &Client{http: &http.Client{Transport: transport}}
	template := protocol.Request{RequestID: "build-1", Provider: "openai", Auth: "oauth", Model: "fixture", Prompt: "Start the agreed plan",
		Workspace: "/work", Mode: "work", AllowWrite: true, AllowExec: true, MaxTurns: 12, MaxTokens: 4096, Timeout: 900, CodeMap: true,
		OwnerInput: &protocol.OwnerInput{}, IdentityDefault: protocol.IdentityDraft,
		AutoSkills: &protocol.AutoSkillPolicy{Candidates: []protocol.SkillRef{{Scope: "pack", ID: "code-craft", SHA256: strings.Repeat("d", 64)}}, MaxCalls: 3, MaxBytes: 512 << 10}}
	policy := strings.Repeat("c", 64)
	started, err := client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())})
	if err != nil || started.Goal == nil || started.Goal.State != "active" {
		t.Fatalf("the relay did not start: %+v %v", started, err)
	}
	if len(spec.SourceRuns) != 1 || spec.SourceRuns[0] != planID {
		t.Fatalf("the relay did not name its plan as the goal's source run: %v", spec.SourceRuns)
	}
	if spec.Template.OwnerInput != nil || spec.Template.IdentityDefault != protocol.IdentityDraft {
		t.Fatalf("the relay template changed its owner fields: %+v %.20q", spec.Template.OwnerInput, spec.Template.IdentityDefault)
	}
	if p := spec.Template.AutoSkills; p == nil || !p.Tasks || len(p.Candidates) != 1 || template.AutoSkills.Tasks {
		t.Fatalf("the relay's TASKs are not offered the lead's skills: %+v", p)
	}
	if spec.Template.Evidence == nil || !reflect.DeepEqual(spec.Template.Evidence.GraphPlan,
		&protocol.GraphEvidencePlan{RequiredInputs: []string{"cmd", "go.mod"}, ArtifactPaths: []string{".dev"}, AnchorCeiling: true}) || template.Evidence != nil {
		t.Fatalf("relay lost the observed evidence plan or mutated the caller: %+v", spec.Template.Evidence)
	}
	if !spec.Template.CodeMap || spec.Template.Instructions != protocol.ApplicationInstructions("work")+
		protocol.RelayWorkChildInstructions()+protocol.GoalCommandInstructions()+
		protocol.BrowserInstructions("work", true, spec.Template.Browser)+protocol.CodeMapInstructions() {
		t.Fatalf("the relay template lacks the Work child instructions: %q", spec.Template.Instructions)
	}
	if len(changes) != 2 || changes[1].ID != changes[0].ID || changes[1].ExpectedRevision != 1 {
		t.Fatalf("intent writes %+v", changes)
	}
	first, _ := protocol.ParseIntentDocument(changes[0].Document)
	second, _ := protocol.ParseIntentDocument(changes[1].Document)
	if first.Original.Text != "add a dry-run flag to sync" || first.Caller.Kind != "human" || first.Definition != nil ||
		!reflect.DeepEqual(second.Original, first.Original) || second.Definition == nil || second.Definition.Objective != "Add a dry-run flag to sync" {
		t.Fatalf("the original words or the plan's definition were not recorded: %+v %+v", first, second)
	}
	plan, err := client.Plan(t.Context(), planID)
	if err != nil {
		t.Fatal(err)
	}
	var seed protocol.GoalCheckpoint
	if err := protocol.DecodeGoalJSON(spec.Checkpoint, &seed); err != nil || seed.Stage != "agreed" ||
		seed.Plan == nil || *seed.Plan != goalEventRef(plan.Source) || !reflect.DeepEqual(seed.Checks, relayChecks) ||
		seed.Intent != *spec.Template.Intent || spec.Template.Intent.Revision != 2 {
		t.Fatalf("the goal does not start from the agreed plan: %+v %v", seed, err)
	}
	if spec.Policy.SHA256 != policy || !reflect.DeepEqual(spec.Policy.Args, []string{"goal-step"}) ||
		!spec.Grants.Write || !spec.Grants.Exec || spec.Grants.MemoryWrite != (spec.Template.MemoryScope != "") ||
		!reflect.DeepEqual(spec.ModelSlots, []string{"plan", "work"}) ||
		spec.Template.Evidence == nil || !reflect.DeepEqual(spec.Template.Evidence.Paths, []string{"."}) ||
		!reflect.DeepEqual(spec.Commands, []protocol.GoalCommandGrant{{Argv: []string{"go", "test", "./..."}, Cwd: "/work"}}) {
		t.Fatalf("goal specification %+v", spec)
	}
	if err := spec.Limits.Validate(); err != nil || spec.Limits.Repairs != 10 {
		t.Fatalf("relay limits %+v: %v", spec.Limits, err)
	}
	if control.Action != "resume" || control.ExpectedControl != 1 {
		t.Fatalf("the goal was not started: %+v", control)
	}
	if _, err := client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())}); err != nil {
		t.Fatal(err)
	}
	if !spec.Template.Evidence.GraphPlan.AnchorCeiling || template.Evidence != nil {
		t.Fatal("an exec-enabled relay did not pin its advertised baseline ceiling before effects")
	}
	readonly := template
	readonly.AllowExec = false
	if _, err := client.StartRelay(t.Context(), RelaySpec{Template: readonly, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())}); err != nil {
		t.Fatal(err)
	}
	if spec.Template.Evidence.GraphPlan.AnchorCeiling {
		t.Fatal("a template without commands acquired broad baseline capture")
	}
	for _, tc := range []struct {
		engine, want []string
		tasks        map[string]int
	}{
		{engine: []string{"plan", "work"}, want: []string{"plan", "work"}},
		{engine: []string{"light", "work", "review", "plan"}, want: []string{"plan", "work", "review", "light"}},
		{engine: []string{"consult", "plan", "work"}, want: []string{"plan", "work", "consult"}, tasks: map[string]int{"consult": 2}},
		{engine: []string{"research", "repair", "consult", "plan", "computer-use", "build", "write", "custom", "frontend", "review"},
			want: []string{"plan", "work", "review", "consult", "frontend", "repair", "research"}, tasks: map[string]int{"consult": 2}},
	} {
		mu.Lock()
		engineSlots = []protocol.ModelSlot{}
		for _, name := range tc.engine {
			engineSlots = append(engineSlots, protocol.ModelSlot{Name: name, SwitchAt: 20, StopAt: 3,
				Primary: protocol.ModelDefault{Provider: "openai", Auth: "oauth", Model: "fixture"}})
		}
		mu.Unlock()
		_, err := client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: planID,
			Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())})
		mu.Lock()
		slots, tasks := spec.ModelSlots, spec.Limits.SlotTasks
		mu.Unlock()
		if err != nil || !reflect.DeepEqual(slots, tc.want) || !reflect.DeepEqual(tasks, tc.tasks) {
			t.Fatalf("an engine with slots %v gave the goal %v and slot tasks %v: %v", tc.engine, slots, tasks, err)
		}
	}
	mu.Lock()
	engineSlots = []protocol.ModelSlot{{Name: "work",
		SwitchAt: 20, StopAt: 3, Primary: protocol.ModelDefault{Provider: "anthropic", Auth: "oauth", Model: "fixture-build", Effort: "high"}}}
	mu.Unlock()
	slotted := template
	slotted.ModelSlot, slotted.Provider, slotted.Auth, slotted.Model, slotted.Reasoning = "work", "", "", "", protocol.Reasoning{}
	if _, err := client.StartRelay(t.Context(), RelaySpec{Template: slotted, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := spec.Template
	mu.Unlock()
	if got.ModelSlot != "" || got.Provider != "anthropic" || got.Auth != "oauth" || got.Model != "fixture-build" || got.Reasoning.Effort != "high" {
		t.Fatalf("a slotted Work turn gave the goal template %s/%s/%s %q on slot %q", got.Provider, got.Auth, got.Model, got.Reasoning.Effort, got.ModelSlot)
	}
	mu.Lock()
	engineSlots = []protocol.ModelSlot{}
	mu.Unlock()
	if _, err := client.StartRelay(t.Context(), RelaySpec{Template: template, PlanRunID: planID,
		Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	browsed := spec.Template
	mu.Unlock()
	if b := browsed.Browser; b == nil || !reflect.DeepEqual(b.Modes, []string{"search", "fresh", "local", "dev"}) ||
		b.Caller != "work" || b.MaxReads != protocol.WorkBrowserReads ||
		browsed.Instructions != protocol.ApplicationInstructions("work")+protocol.RelayWorkChildInstructions()+protocol.GoalCommandInstructions()+
			protocol.BrowserInstructions("work", true, b)+protocol.CodeMapInstructions() ||
		!strings.Contains(browsed.Instructions, "browser_act") {
		t.Fatalf("the relay template lacks the browser selection or policy: %+v %q", browsed.Browser, browsed.Instructions)
	}
	for _, grants := range []protocol.GoalGrants{
		{}, {Write: true}, {Exec: true}, {Write: true, Exec: true}, {Write: true, Exec: true, MemoryWrite: true},
	} {
		restricted := template
		restricted.AllowWrite, restricted.AllowExec, restricted.AllowMemoryWrite = grants.Write, grants.Exec, grants.MemoryWrite
		restricted.MemoryScope = "workspace"
		if _, err := client.StartRelay(t.Context(), RelaySpec{Template: restricted, PlanRunID: planID,
			Original: protocol.IntentInput{Text: "add a dry-run flag to sync"}, PolicySHA: policy, Limits: RelayLimits(time.Now())}); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		actual := spec
		mu.Unlock()
		want := grants
		want.MemoryWrite = true
		if actual.Grants != want || actual.Template.AllowMemoryWrite != grants.MemoryWrite || (len(actual.Commands) > 0) != grants.Exec ||
			!grants.Exec && actual.Template.Browser.Allows("dev") {
			t.Fatalf("relay widened its actual authority: requested=%+v, actual=%+v, commands=%v", grants, actual.Grants, actual.Commands)
		}
	}
}

func TestALeadHearsOfTheConsultSlotOnlyWhenTheGoalHasIt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		consult bool
	}{{"consult slot", true}, {"no consult slot", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoalFixture(t, true)
			f.goal.Spec.Template.MaxTasks = 16
			f.goal.Spec.ModelSlots = []string{"plan", "work"}
			if tc.consult {
				f.goal.Spec.ModelSlots = append(f.goal.Spec.ModelSlots, "consult")
			}
			f.slots = map[string]protocol.Request{"plan": {Provider: "anthropic", Auth: "oauth", Model: "lead"}}
			f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
			request, _ := f.leadTurn(f.expect("submit"))
			if strings.Contains(request.Instructions, `model_slot "consult"`) != tc.consult {
				t.Fatalf("consult slot %v, in the instructions %v", tc.consult, strings.Contains(request.Instructions, `model_slot "consult"`))
			}
		})
	}
}

func TestAgreedRelayBuildCarriesTheBrowserPolicy(t *testing.T) {
	f := newGoalFixture(t, true)
	f.goal.Spec.Template.Browser = protocol.DefaultBrowser("work", true)
	f.agreedSeed(f.planRun(goalPlanReply), relayChecks)
	var request protocol.Request
	if err := json.Unmarshal(f.expect("submit").Payload, &request); err != nil || request.Mode != "work" {
		t.Fatalf("no Work: %+v %v", request, err)
	}
	if !reflect.DeepEqual(request.Browser, f.goal.Spec.Template.Browser) {
		t.Fatalf("the goal Work lost the template's selection: %+v", request.Browser)
	}
	if !strings.Contains(request.Instructions, "browser_act") {
		t.Fatalf("browser QA policy missing: %q", request.Instructions)
	}
}
