package server_test

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/provider"
)

func TestCapabilityScopesRunListsIDsAndMutationAuthority(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	clientA := f.register(t, a, "read", "submit", "control")
	clientB := f.register(t, b, "read", "submit", "control")
	runA := f.submit(t, clientA.Token, scopedRequest(a, "a"))
	runB := f.submit(t, clientB.Token, scopedRequest(b, "b"))
	for _, run := range []core.Run{runA, runB} {
		if settled := waitCapabilityRun(t, f.engine, run.ID); settled.State != core.Completed {
			t.Fatalf("fixture run failed: %s", settled.Error)
		}
	}
	var visible []core.Run
	data := f.call(t, clientA.Token, "GET", "/v1/runs", nil, 200)
	if err := json.Unmarshal(data, &visible); err != nil || len(visible) != 1 || visible[0].ID != runA.ID {
		t.Fatalf("run list crossed workspace authority: %s %v", data, err)
	}
	f.call(t, clientA.Token, "GET", "/v1/runs/"+string(runA.ID), nil, 200)
	for _, endpoint := range []string{"", "/events", "/approvals", "/questions", "/proposals", "/tasks", "/graphs"} {
		f.call(t, clientA.Token, "GET", "/v1/runs/"+string(runB.ID)+endpoint, nil, 403)
	}
	f.call(t, clientA.Token, "POST", "/v1/runs/"+string(runB.ID)+"/cancel", nil, 403)
	f.call(t, "", "GET", "/v1/runs", nil, 401)
	f.call(t, "invented-operator", "GET", "/v1/runs", nil, 401)
	f.call(t, clientA.Token, "POST", "/v1/client-sessions", map[string]string{"client_name": "operator", "role": "admin"}, 403)
	for _, path := range []string{"/v1/shutdown", "/v1/auth", "/v1/auth/openai/refresh"} {
		f.call(t, clientA.Token, "POST", path, nil, 403)
	}
	if f.stopped.Load() {
		t.Fatal("ordinary client stopped the shared runtime")
	}
	for _, request := range []core.Request{
		scopedRequest(b, "foreign"),
		func() core.Request { r := scopedRequest(a, "write"); r.AllowWrite = true; return r }(),
		func() core.Request { r := scopedRequest(a, "exec"); r.AllowExec = true; return r }(),
		func() core.Request {
			r := scopedRequest(a, "investigation")
			r.Mode, r.Investigation, r.AllowExec = "plan", true, true
			return r
		}(),
		func() core.Request { r := scopedRequest(a, "code-map"); r.CodeMap = true; return r }(),
		func() core.Request { r := scopedRequest(a, "paid"); r.Auth = provider.APIKey; return r }(),
		func() core.Request { r := scopedRequest(a, "memory"); r.MemoryScope = "user"; return r }(),
		func() core.Request {
			r := scopedRequest(a, "fork")
			r.Fork = &core.ForkReference{RunID: runB.ID, Sequence: 1}
			return r
		}(),
	} {
		f.call(t, clientA.Token, "POST", "/v1/runs", request, 403)
	}
	if backend.calls.Load() != 2 || len(f.engine.List()) != 2 {
		t.Fatal("denied admission reached execution")
	}
}

func TestOwnerScopeAndAPIKeyBillingGrant(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	unregistered, scoped, plain := canonicalTestWorkspace(t), canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "billing.api-key")
	exact := f.register(t, scoped, "read", "submit", "control", "billing.api-key")
	unbilled := f.register(t, plain, "read", "submit")
	query := "?workspace=" + url.QueryEscape(unregistered)
	for _, path := range []string{"/v1/drafts", "/v1/intents", "/v1/sessions/labels", "/v1/editors"} {
		f.call(t, owner.Token, "GET", path+query, nil, 200)
		f.call(t, exact.Token, "GET", path+query, nil, 403)
	}
	f.call(t, exact.Token, "POST", "/v1/runs", scopedRequest(unregistered, "exact-outside"), 403)
	paid := func(workspace, id string) core.Request {
		r := scopedRequest(workspace, id)
		r.Auth = provider.APIKey
		return r
	}
	f.call(t, unbilled.Token, "POST", "/v1/runs", paid(plain, "unbilled"), 403)
	f.call(t, exact.Token, "POST", "/v1/runs", paid(unregistered, "billed-outside"), 403)
	runs := []core.Run{f.submit(t, owner.Token, scopedRequest(unregistered, "owner")),
		f.submit(t, owner.Token, paid(unregistered, "owner-paid")), f.submit(t, exact.Token, paid(scoped, "exact-paid"))}
	for i, run := range runs {
		settled := waitCapabilityRun(t, f.engine, run.ID)
		if settled.State != core.Completed || i > 0 && settled.Request.Auth != provider.APIKey {
			t.Fatalf("admitted run changed or failed: auth=%s %s", settled.Request.Auth, settled.Error)
		}
	}
	f.call(t, owner.Token, "GET", "/v1/runs/"+string(runs[0].ID), nil, 200)
	f.call(t, exact.Token, "GET", "/v1/runs/"+string(runs[0].ID), nil, 403)
	var visible []core.Run
	data := f.call(t, owner.Token, "GET", "/v1/runs", nil, 200)
	if err := json.Unmarshal(data, &visible); err != nil || len(visible) != 3 {
		t.Fatalf("owner run list is not runtime-wide: %s %v", data, err)
	}
	if backend.calls.Load() != 3 || len(f.engine.List()) != 3 {
		t.Fatal("denied admission reached execution")
	}
}

func TestCapabilityScopesWorkspaceQueriesAndTypedBodies(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	a, b := canonicalTestWorkspace(t), canonicalTestWorkspace(t)
	client := f.register(t, a, "read", "control", "submit", "memory.workspace.read", "memory.workspace.write")
	query := "?workspace=" + url.QueryEscape(b)
	for _, path := range []string{"/v1/workspaces/inspect", "/v1/resources", "/v1/usage", "/v1/intents",
		"/v1/skills", "/v1/drafts", "/v1/editors", "/v1/sessions/labels", "/v1/queues"} {
		f.call(t, client.Token, "GET", path+query, nil, 403)
	}
	f.call(t, client.Token, "GET", "/v1/memory?scope=user", nil, 403)
	f.call(t, client.Token, "GET", "/v1/memory?scope=all&workspace="+url.QueryEscape(a), nil, 403)
	f.call(t, client.Token, "GET", "/v1/memory?scope=workspace&workspace="+url.QueryEscape(a), nil, 200)
	f.call(t, client.Token, "PUT", "/v1/drafts", drafts.Change{Key: drafts.Key{Workspace: b}, RequestID: "other", Text: "private"}, 403)
	f.call(t, client.Token, "POST", "/v1/memory", memory.Change{Key: memory.Key{Scope: "workspace", Workspace: b, ID: "note"},
		RequestID: "other", Content: "private"}, 403)
	f.call(t, client.Token, "PUT", "/v1/drafts", drafts.Change{Key: drafts.Key{Workspace: a}, RequestID: "own", Text: "allowed"}, 200)
	original, err := f.engine.Drafts.Get(t.Context(), drafts.Key{Workspace: b})
	if err != nil || original.Revision != 0 {
		t.Fatal("denied draft mutation changed another project", err)
	}
}
