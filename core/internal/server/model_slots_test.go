package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/server"
)

func TestModelSlotsHTTPAreReadByClientsSetWithOwnerScopeAndStopAtTheLine(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	owner := f.register(t, "/", "read", "control")
	folder := f.register(t, canonicalTestWorkspace(t), "read", "control")
	var runtime server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &runtime); err != nil ||
		!slices.Contains(runtime.Features, server.ModelSlotsFeature) {
		t.Fatal("model slot capability missing", err)
	}
	build := modelroster.Slot{Name: "build", Primary: modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		Fallback: &modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}
	put := func(token string, slots []modelroster.Slot, status int) []byte {
		t.Helper()
		return f.call(t, token, "PUT", "/v1/models/slots", map[string]any{"slots": slots}, status)
	}
	put(folder.Token, []modelroster.Slot{build}, 403)
	put(owner.Token, []modelroster.Slot{build}, 200)
	var listed struct {
		Slots []modelroster.Slot `json:"slots"`
	}
	if err := json.Unmarshal(f.call(t, folder.Token, "GET", "/v1/models/slots", nil, 200), &listed); err != nil ||
		!reflect.DeepEqual(listed.Slots, []modelroster.Slot{build}) {
		t.Fatalf("clients read %+v: %v", listed.Slots, err)
	}
	paid := build
	paid.Primary.Auth = "api-key"
	var refusal struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(put(owner.Token, []modelroster.Slot{paid}, 400), &refusal); err != nil || refusal.Code != "subscription_route_required" {
		t.Fatalf("an API-key slot was refused with %q: %v", refusal.Code, err)
	}
	reset := time.Now().Add(time.Hour).UTC()
	for _, name := range []string{"openai", "anthropic"} {
		if err := f.engine.Quota.Record(quota.Status{Provider: name, Auth: "oauth", ObservedAt: time.Now().UTC(), Source: "query",
			Windows: []quota.Window{{Name: "seven_day", UsedPercent: 99, ResetAt: &reset}}}); err != nil {
			t.Fatal(err)
		}
	}
	request := scopedRequest(canonicalTestWorkspace(t), "stopped")
	request.Provider, request.Auth, request.Model, request.ModelSlot = "", "", "", "build"
	var stopped struct {
		Code      string              `json:"code"`
		PlanLimit *core.PlanLimitWait `json:"plan_limit"`
	}
	if err := json.Unmarshal(f.call(t, f.operator, "POST", "/v1/runs", request, 409), &stopped); err != nil ||
		stopped.Code != "plan_limit_stop" || stopped.PlanLimit == nil || stopped.PlanLimit.Slot != "build" ||
		len(stopped.PlanLimit.Routes) != 2 || stopped.PlanLimit.Routes[0].LeftPercent == nil ||
		*stopped.PlanLimit.Routes[0].LeftPercent != 1 {
		t.Fatalf("a slot run at both stop lines was refused with %+v: %v", stopped, err)
	}
}

func TestRunTaskSlotsFeatureIsAdvertised(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &info); err != nil ||
		!slices.Contains(info.Features, server.RunTaskSlotsFeature) {
		t.Fatal("run task slots feature was not advertised", err)
	}
}

func TestRunTasksRouteAnswersSlotRefusalsWithTheirCodes(t *testing.T) {
	hold := make(chan struct{})
	backend := &capabilityBackend{hold: hold, entered: make(chan struct{}, 4)}
	f := newCapabilityFixture(t, backend)
	t.Cleanup(func() { close(hold) })
	route := func(model string) modelroster.Choice {
		return modelroster.Choice{Provider: "openai", Auth: "oauth", Model: model}
	}
	if _, err := f.engine.Roster.SetSlots(t.Context(), []modelroster.Slot{
		{Name: "lead", Primary: route("fixture-lead"), SwitchAt: 20, StopAt: 3},
		{Name: "executor", Primary: route("fixture-exec"), SwitchAt: 20, StopAt: 3},
		{Name: "claude", Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-only"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	workspace := canonicalTestWorkspace(t)
	client := f.register(t, workspace, "read", "submit")
	lead := f.submit(t, client.Token, core.Request{RequestID: "lead", ModelSlot: "lead", Workspace: workspace, Mode: "work",
		Prompt: "lead", MaxTurns: 1, Timeout: 60, MaxTasks: 4, TaskTurns: 4, TaskModelSlots: map[string]int{"executor": 1, "claude": 0}})
	select {
	case <-backend.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the lead did not reach its model call")
	}
	path := "/v1/runs/" + string(lead.ID) + "/tasks"
	task := func(id, slot string) map[string]any {
		task := map[string]any{"request_id": id, "prompt": "child", "mode": "plan", "allow_write": false, "allow_exec": false,
			"allow_delegate": false, "max_turns": 1, "max_tokens": 0, "timeout_seconds": 60}
		if slot != "" {
			task["model_slot"] = slot
		}
		return task
	}
	refused := func(data []byte, code string) map[string]json.RawMessage {
		t.Helper()
		var body map[string]json.RawMessage
		if err := json.Unmarshal(data, &body); err != nil || string(body["code"]) != `"`+code+`"` {
			t.Fatalf("refusal %s, want code %s: %v", data, code, err)
		}
		return body
	}
	var plain core.Run
	if err := json.Unmarshal(f.call(t, client.Token, "POST", path, task("plain", ""), http.StatusAccepted), &plain); err != nil ||
		plain.Request.ModelSlot != "lead" || plain.Request.Model != "fixture-lead" {
		t.Fatalf("a child without a slot left the lead's route: %+v %v", plain.Request, err)
	}
	f.call(t, client.Token, "POST", path, task("first", "executor"), http.StatusAccepted)
	refused(f.call(t, client.Token, "POST", path, task("second", "executor"), http.StatusConflict), "slot_task_limit")
	refused(f.call(t, client.Token, "POST", path, task("stranger", "stranger"), http.StatusConflict), "slot_not_allowed")
	f.engine.SetOAuthBackend(provider.Anthropic, signedOutClaude{backend})
	if body := refused(f.call(t, client.Token, "POST", path, task("signed-out", "claude"), http.StatusConflict), "slot_unavailable"); !strings.Contains(string(body["slot_unavailable"]), `"reason":"claude_code_signed_out"`) {
		t.Fatalf("the refusal did not name the missing sign-in: %s", body["slot_unavailable"])
	}
	reset := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if err := f.engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", ObservedAt: time.Now().UTC(), Source: "query",
		Windows: []quota.Window{{Name: "seven_day", UsedPercent: 98, ResetAt: &reset}}}); err != nil {
		t.Fatal(err)
	}
	if body := refused(f.call(t, client.Token, "POST", path, task("stopped", "executor"), http.StatusConflict), "plan_limit_stop"); len(body["plan_limit"]) == 0 {
		t.Fatalf("a plan stop lost its plan_limit: %v", body)
	}
}

type signedOutClaude struct{ *capabilityBackend }

func (signedOutClaude) Login(context.Context) (string, error) { return "", provider.ErrCredentials }
func (signedOutClaude) SignInCommand() string                 { return "claude auth login" }

func TestASlotRunWithoutAUsableSignInIsRefusedWithEachRoute(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	f.engine.SetOAuthBackend(provider.Anthropic, signedOutClaude{backend})
	if _, err := f.engine.Roster.SetSlots(t.Context(), []modelroster.Slot{{Name: "claude",
		Primary: modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-only"}, SwitchAt: 20, StopAt: 3}}); err != nil {
		t.Fatal(err)
	}
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &info); err != nil ||
		!slices.Contains(info.Features, server.ModelSlotAvailabilityFeature) {
		t.Fatal("model slot availability was not advertised", err)
	}
	data := f.call(t, f.operator, "POST", "/v1/runs", core.Request{RequestID: "signed-out", ModelSlot: "claude",
		Workspace: canonicalTestWorkspace(t), Mode: "work", Prompt: "work", MaxTurns: 1, Timeout: 20}, http.StatusConflict)
	var body struct {
		Code            string                `json:"code"`
		SlotUnavailable *core.SlotUnavailable `json:"slot_unavailable"`
	}
	want := core.SlotRouteOff{Role: "primary", Provider: "anthropic", Auth: "oauth", Model: "claude-only", Reason: "claude_code_signed_out"}
	if err := json.Unmarshal(data, &body); err != nil || body.Code != "slot_unavailable" || body.SlotUnavailable == nil ||
		body.SlotUnavailable.Slot != "claude" || body.SlotUnavailable.CheckedAt.IsZero() || len(body.SlotUnavailable.Routes) != 1 ||
		body.SlotUnavailable.Routes[0] != want {
		t.Fatalf("the refusal named %s", data)
	}
}
