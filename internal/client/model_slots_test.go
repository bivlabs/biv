package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/bivlabs/biv/internal/protocol"
)

func TestModelSlotsRoundTripThroughTheEngineContract(t *testing.T) {
	build := protocol.ModelSlot{Name: "work", Primary: protocol.ModelDefault{Provider: "openai", Auth: "oauth", Model: "gpt-6.1-sol"},
		Fallback: &protocol.ModelDefault{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-5"}, SwitchAt: 20, StopAt: 3}
	var stored []byte = []byte(`{"slots":[]}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models/slots" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			stored, _ = io.ReadAll(r.Body)
		}
		_, _ = w.Write(stored)
	}))
	defer server.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
	}}
	defer transport.CloseIdleConnections()
	c := &Client{http: &http.Client{Transport: transport}}
	if slots, err := c.ModelSlots(t.Context()); err != nil || len(slots) != 0 {
		t.Fatalf("an empty set read as %+v: %v", slots, err)
	}
	saved, err := c.SetModelSlots(t.Context(), []protocol.ModelSlot{build})
	if err != nil || !reflect.DeepEqual(saved, []protocol.ModelSlot{build}) {
		t.Fatalf("saved %+v: %v", saved, err)
	}
	var sent struct {
		Slots []protocol.ModelSlot `json:"slots"`
	}
	if err := json.Unmarshal(stored, &sent); err != nil || !reflect.DeepEqual(sent.Slots, []protocol.ModelSlot{build}) {
		t.Fatalf("the engine received %s: %v", stored, err)
	}
	same := build
	same.Fallback = &protocol.ModelDefault{Provider: "openai", Auth: "oauth", Model: "gpt-6-astra"}
	paid := build
	paid.Primary.Auth = "api-key"
	for _, slots := range [][]protocol.ModelSlot{{same}, {paid}, {build, build}} {
		if _, err := c.SetModelSlots(t.Context(), slots); err == nil {
			t.Fatalf("%+v was sent", slots)
		}
	}
}

func TestASlotRequestLeavesTheRouteToTheEngine(t *testing.T) {
	request := protocol.Request{RequestID: "r", ModelSlot: "work", Workspace: "/work", Mode: "work", Prompt: "go",
		MaxTokens: 100, Timeout: 30}
	if err := request.Validate(); err != nil {
		t.Fatalf("a slot request was refused: %v", err)
	}
	named := request
	named.Provider = "openai"
	if err := named.Validate(); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a slot request with a provider was accepted: %v", err)
	}
	resolved := named
	resolved.Auth, resolved.Model = "oauth", "gpt-6.1-sol"
	resolved.ModelChoice = &protocol.ModelChoice{Slot: "work", Candidate: "primary", Reason: "primary"}
	if err := resolved.Validate(); err != nil {
		t.Fatalf("an admitted slot run was refused: %v", err)
	}
	stray := protocol.Request{RequestID: "r", Provider: "openai", Auth: "oauth", Model: "m", Workspace: "/work", Mode: "work",
		Prompt: "go", MaxTokens: 100, Timeout: 30, ModelChoice: resolved.ModelChoice}
	if err := stray.Validate(); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("a model choice without a slot was accepted: %v", err)
	}
}

func TestAPlanLimitRefusalCarriesTheStoppedSlot(t *testing.T) {
	body := `{"error":"plan limit stop: model slot build has no route above its 3% stop line","code":"plan_limit_stop",` +
		`"plan_limit":{"slot":"work","stop_at_percent":3,"reset_at":"2026-11-15T08:05:45Z","routes":[` +
		`{"role":"primary","provider":"openai","auth":"oauth","model":"gpt-6.1-sol","left_percent":2},` +
		`{"role":"fallback","provider":"anthropic","auth":"oauth","model":"claude-sonnet-5-5","left_percent":1}]}}`
	err := checkResponse(&http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(body))})
	var failure *HTTPError
	if !errors.As(err, &failure) || failure.Code != "plan_limit_stop" || failure.PlanLimit == nil ||
		failure.PlanLimit.Slot != "work" || failure.PlanLimit.StopAt != 3 || len(failure.PlanLimit.Routes) != 2 ||
		failure.PlanLimit.Routes[1].LeftPercent == nil || *failure.PlanLimit.Routes[1].LeftPercent != 1 ||
		failure.PlanLimit.ResetAt == nil || failure.PlanLimit.ResetAt.UTC().String() != "2026-11-15 08:05:45 +0000 UTC" {
		t.Fatalf("the refusal lost its stopped slot: %v %+v", err, failure)
	}
}
