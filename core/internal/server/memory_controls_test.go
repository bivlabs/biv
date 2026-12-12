package server_test

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

type memoryControlView struct {
	Workspace        string    `json:"workspace"`
	SessionID        string    `json:"session_id"`
	Mode             string    `json:"mode"`
	MemoryScope      string    `json:"memory_scope"`
	Revision         uint64    `json:"revision"`
	Time             time.Time `json:"time"`
	Observed         string    `json:"observed"`
	RequestID        string    `json:"request_id"`
	ExpectedRevision uint64    `json:"expected_revision"`
}

func TestMemoryControlsKeepOwnerGrantsAndExactSourceAuthority(t *testing.T) {
	backend := &capabilityBackend{}
	f := newCapabilityFixture(t, backend)
	workspace := canonicalTestWorkspace(t)
	register := func(id, scope string, grants ...string) control.Issued {
		t.Helper()
		body := f.call(t, f.operator, "POST", "/v1/client-sessions", control.Registration{
			RequestID: id, ClientName: id, Workspaces: []string{scope}, Grants: grants,
			ExpiresAt: time.Now().Add(time.Hour)}, 201)
		var issued control.Issued
		if err := json.Unmarshal(body, &issued); err != nil {
			t.Fatal(err)
		}
		return issued
	}
	owner := register("owner", "/", "read", "submit", "control", "memory.workspace.read", "memory.workspace.write")
	readOnly := register("read-only", "/", "read", "control", "memory.workspace.read")
	noControl := register("no-control", "/", "read", "memory.workspace.read", "memory.workspace.write")
	agent := register("agent", workspace, "read", "submit", "control", "memory.workspace.read", "memory.workspace.write")
	input := scopedRequest(workspace, "control-source")
	input.MemoryScope = "workspace"
	source := f.submit(t, owner.Token, input)
	waitCapabilityRun(t, f.engine, source.ID)
	_, events, _, err := f.engine.Snapshot(source.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sequence uint64
	for _, event := range events {
		if event.Message != nil && event.Message.Role == provider.User {
			sequence = event.Sequence
			break
		}
	}
	if sequence == 0 {
		t.Fatal("source fixture has no original input")
	}
	change := map[string]any{"request_id": "deny-off", "workspace": workspace, "session_id": source.SessionID,
		"expected_revision": 0, "mode": "off"}
	for _, caller := range []control.Issued{readOnly, noControl, agent} {
		f.call(t, caller.Token, "POST", "/v1/memory/controls", change, 403)
	}
	agentInput := input
	agentInput.RequestID = "agent-own-source"
	agentSource := f.submit(t, agent.Token, agentInput)
	waitCapabilityRun(t, f.engine, agentSource.ID)
	f.call(t, agent.Token, "POST", "/v1/memory/controls", map[string]any{
		"request_id": "agent-own-off", "workspace": workspace, "session_id": agentSource.SessionID,
		"expected_revision": 0, "mode": "off"}, 403)
	f.call(t, "", "POST", "/v1/memory/controls", change, 401)
	f.call(t, owner.Token, "POST", "/v1/memory/controls", map[string]any{
		"request_id": "invalid", "workspace": workspace, "session_id": source.SessionID, "mode": "unknown"}, 400)
	query := "/v1/memory/controls?workspace=" + url.QueryEscape(workspace) + "&session_id=" + string(source.SessionID)
	f.call(t, readOnly.Token, "GET", query, nil, 200)
	calls := backend.calls.Load()
	manifest := core.MemoryEligibilityRequest{Workspace: workspace, MemoryExtraction: core.MemoryExtraction{
		SessionID: source.SessionID, Sources: []core.MemoryEventReference{{RunID: source.ID, Sequence: sequence}}}}
	var eligible core.MemoryEligibility
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/memory/sources/eligibility", manifest, 200), &eligible); err != nil ||
		len(eligible.Sources) != 1 || eligible.Sources[0].Status != "eligible" {
		t.Fatalf("eligible source: %+v %v", eligible, err)
	}
	manifest.Sources = append(manifest.Sources, manifest.Sources[0])
	f.call(t, owner.Token, "POST", "/v1/memory/sources/eligibility", manifest, 400)
	manifest.Sources = manifest.Sources[:1]
	f.call(t, owner.Token, "POST", "/v1/memory/controls", change, 200)
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/memory/sources/eligibility", manifest, 200), &eligible); err != nil ||
		eligible.Sources[0].Status != "excluded" || eligible.Mode != "off" {
		t.Fatalf("excluded source: %+v %v", eligible, err)
	}
	if backend.calls.Load() != calls {
		t.Fatal("control or metadata preflight called a model")
	}
	records, err := f.engine.Memory.Records()
	if err != nil || len(records) != 1 || records[0].Control == nil {
		t.Fatalf("denied controls had effects: %+v %v", records, err)
	}
}

func TestMemoryControlReceiptsKeepSessionScopeAndOriginalReplay(t *testing.T) {
	f := newCapabilityFixture(t, &capabilityBackend{})
	workspace := canonicalTestWorkspace(t)
	owner := f.register(t, "/", "read", "submit", "control", "memory.workspace.read", "memory.workspace.write")
	input := scopedRequest(workspace, "first")
	input.MemoryScope = "workspace"
	first := f.submit(t, owner.Token, input)
	waitCapabilityRun(t, f.engine, first.ID)
	input.RequestID = "second"
	second := f.submit(t, owner.Token, input)
	waitCapabilityRun(t, f.engine, second.ID)
	query := func(session string) memoryControlView {
		t.Helper()
		var state memoryControlView
		body := f.call(t, owner.Token, "GET", "/v1/memory/controls?workspace="+url.QueryEscape(workspace)+
			"&session_id="+session, nil, 200)
		if err := json.Unmarshal(body, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	initial := query(string(first.SessionID))
	if initial.Mode != "on" || initial.Observed != "default" || initial.Revision != 0 ||
		initial.MemoryScope != "workspace" || initial.Workspace != workspace || initial.SessionID != string(first.SessionID) {
		t.Fatalf("never-set session control was invented or lost scope: %+v", initial)
	}
	records, err := f.engine.Memory.Records()
	if err != nil || len(records) != 0 {
		t.Fatalf("default-on admission wrote an unnecessary control: %d %v", len(records), err)
	}
	off := map[string]any{"request_id": "off", "expected_revision": 0, "workspace": workspace,
		"session_id": first.SessionID, "mode": "off"}
	var receipt memoryControlView
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/memory/controls", off, 200), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Mode != "off" || receipt.RequestID != "off" || receipt.Revision == 0 ||
		receipt.Time.IsZero() || receipt.Observed != "recorded" || receipt.MemoryScope != "workspace" {
		t.Fatalf("off was not a durable scoped receipt: %+v", receipt)
	}
	changed := map[string]any{"request_id": "read", "expected_revision": receipt.Revision, "workspace": workspace,
		"session_id": first.SessionID, "mode": "recall-only"}
	f.call(t, owner.Token, "POST", "/v1/memory/controls", changed, 200)
	current := query(string(first.SessionID))
	if current.Mode != "recall-only" || current.Revision <= receipt.Revision {
		t.Fatalf("control did not advance: %+v", current)
	}
	var replay memoryControlView
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/memory/controls", off, 200), &replay); err != nil ||
		!reflect.DeepEqual(replay, receipt) {
		t.Fatalf("retry returned current state instead of the original receipt: %+v %v", replay, err)
	}
	off["mode"] = "on"
	f.call(t, owner.Token, "POST", "/v1/memory/controls", off, 409)
	off["request_id"] = "stale"
	f.call(t, owner.Token, "POST", "/v1/memory/controls", off, 409)
	other := query(string(second.SessionID))
	if other.Mode != "on" || other.Revision != 0 || other.Observed != "default" {
		t.Fatalf("one session changed another: %+v", other)
	}
}
