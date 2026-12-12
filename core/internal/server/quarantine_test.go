package server_test

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/lsp"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/server"
	"github.com/bivlabs/biv/core/internal/testdata/activefixture"
)

func TestQuarantineHTTPSeparatesOperatorDiagnosticsAndUsableRecords(t *testing.T) {
	f, backend, a, b, _ := quarantineFixture(t, false)
	clientA := f.register(t, a, "read", "submit", "control")
	clientB := f.register(t, b, "read", "submit")
	f.call(t, "", "GET", "/v1/recovery", nil, 401)
	f.call(t, clientA.Token, "GET", "/v1/recovery", nil, 403)
	f.call(t, clientB.Token, "GET", "/v1/recovery", nil, 403)
	data := f.call(t, f.operator, "GET", "/v1/recovery", nil, 200)
	var report server.RecoveryReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Problems) != 2 {
		t.Fatalf("operator recovery report: %s, %v", data, err)
	}
	for _, problem := range report.Problems {
		if !problem.Attributed || problem.Workspace != a || problem.Code != "invalid_json" ||
			problem.Sequence != 2 || problem.File == "" {
			t.Fatalf("quarantine attribution changed: %+v", problem)
		}
	}
	if strings.Contains(string(data), "never-expose-this") {
		t.Fatal("diagnostics exposed malformed record contents")
	}
	for _, endpoint := range []string{"/v1/runs/damaged-run", "/v1/processes/damaged-process"} {
		data := f.call(t, f.operator, "GET", endpoint, nil, 503)
		var failure struct{ Code string }
		if err := json.Unmarshal(data, &failure); err != nil || failure.Code != "journal_quarantined" {
			t.Fatalf("quarantine was reported as absent: %s, %v", data, err)
		}
		f.call(t, clientA.Token, "GET", endpoint, nil, 403)
	}
	var runs []core.Run
	if err := json.Unmarshal(f.call(t, f.operator, "GET", "/v1/runs", nil, 200), &runs); err != nil ||
		len(runs) != 1 || runs[0].ID != "good" {
		t.Fatalf("usable run list contained a fabricated quarantine record: %+v, %v", runs, err)
	}
	f.call(t, clientA.Token, "POST", "/v1/runs", scopedRequest(a, "new-in-held-workspace"), 503)
	f.call(t, clientB.Token, "POST", "/v1/runs", scopedRequest(b, "damaged-request"), 503)
	f.call(t, f.operator, "POST", "/v1/lsp", lsp.StartRequest{RequestID: "held-lsp",
		Workspace: a, LanguageID: "go", Argv: []string{"/usr/bin/false"}}, 503)
	if len(f.engine.LSP.List()) != 0 {
		t.Fatal("held workspace admitted a language server")
	}
	if backend.calls.Load() != 0 {
		t.Fatal("held or reserved admission invoked the provider")
	}
	fresh := f.submit(t, clientB.Token, scopedRequest(b, "unrelated-project"))
	if final := waitCapabilityRun(t, f.engine, fresh.ID); final.State != core.Completed {
		t.Fatalf("unrelated project did not progress: %+v", final)
	}
	var info server.RuntimeInfo
	if err := json.Unmarshal(f.call(t, "", "GET", "/v1/capabilities", nil, 200), &info); err != nil ||
		!slices.Contains(info.Features, server.RecoveryFeature) {
		t.Fatal("recovery feature was not advertised", err)
	}
	if !slices.Contains(info.Features, server.RecoveryReleaseFeature) {
		t.Fatal("recovery release feature was not advertised")
	}
	owner := f.register(t, "/", "read", "submit", "control")
	holdsPath := "/v1/workspaces/holds?workspace=" + url.QueryEscape(a)
	f.call(t, clientB.Token, "GET", holdsPath, nil, 403)
	var holds core.WorkspaceHolds
	var runHold core.RecoveryHold
	for _, viewer := range []struct {
		token      string
		releasable bool
	}{{owner.Token, true}, {clientA.Token, false}} {
		if err := json.Unmarshal(f.call(t, viewer.token, "GET", holdsPath, nil, 200), &holds); err != nil ||
			!holds.Held || holds.ServiceWide || len(holds.Holds) != 2 {
			t.Fatalf("holds did not name both damaged records: %+v %v", holds, err)
		}
		for _, hold := range holds.Holds {
			if hold.Releasable != viewer.releasable {
				t.Fatalf("hold releasable is wrong for this caller: %+v", hold)
			}
			if hold.Kind == "run" {
				runHold = hold
			}
		}
	}
	if len(runHold.BlockedBy) != 1 {
		t.Fatalf("the damaged run's dependent was not named: %+v", runHold)
	}
	dependent := runHold.BlockedBy[0]
	if dependent.Kind != "queue_item" || dependent.ID != "queued-follow-up" || dependent.Action != "abandon" ||
		dependent.Workspace != a || dependent.SessionID != "damaged-session" || dependent.Revision != 6 {
		t.Fatalf("queue dependent lacks what its abandon needs: %+v", dependent)
	}
	release := core.RecoveryReleaseRequest{RequestID: "release-run", Workspace: a, Kind: "run", ID: "damaged-run", OwnerInput: &core.OwnerInput{}}
	f.call(t, clientA.Token, "POST", "/v1/recovery/releases", release, 403)
	var refusal struct {
		Code      string                   `json:"code"`
		BlockedBy []core.RecoveryDependent `json:"blocked_by"`
		Release   *core.RecoveryRelease    `json:"release"`
	}
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/recovery/releases", release, 409), &refusal); err != nil ||
		refusal.Code != "recovery_blocked" || len(refusal.BlockedBy) != 1 || refusal.BlockedBy[0] != dependent {
		t.Fatalf("release with live dependent was not refused with its blockers: %+v %v", refusal, err)
	}
	abandon := core.QueueChange{QueueKey: core.QueueKey{Workspace: a, SessionID: "damaged-session"}, RequestID: "abandon",
		ExpectedRevision: dependent.Revision, Action: "abandon", ItemID: dependent.ID}
	f.call(t, clientA.Token, "POST", "/v1/queues", abandon, 403)
	intact := abandon
	intact.RequestID, intact.ItemID = "abandon-intact", "queued-intact"
	f.call(t, owner.Token, "POST", "/v1/queues", intact, 409)
	f.call(t, owner.Token, "POST", "/v1/queues", abandon, 201)
	var receipt core.RecoveryReleaseResult
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/recovery/releases", release, 200), &receipt); err != nil ||
		receipt.Release.ID != "damaged-run" || receipt.Release.Workspace != a || receipt.Release.RequestID != release.RequestID || !receipt.Held {
		t.Fatalf("run release receipt or the process record's remaining hold is wrong: %+v %v", receipt, err)
	}
	process := release
	process.RequestID, process.Kind, process.ID = "release-process", "process", "damaged-process"
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/recovery/releases", process, 200), &receipt); err != nil || receipt.Held {
		t.Fatalf("workspace stayed held after its last record was released: %+v %v", receipt, err)
	}
	again := release
	again.RequestID = "release-again"
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/recovery/releases", again, 409), &refusal); err != nil ||
		refusal.Code != "already_released" || refusal.Release == nil || refusal.Release.ID != "damaged-run" {
		t.Fatalf("second release was not refused with the original receipt: %+v %v", refusal, err)
	}
	unknown := release
	unknown.RequestID, unknown.ID = "release-unknown", "unknown-run"
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", "/v1/recovery/releases", unknown, 404), &refusal); err != nil || refusal.Code != "not_found" {
		t.Fatalf("unknown record release: %+v %v", refusal, err)
	}
	continued := scopedRequest(a, "continue-damaged")
	continued.SessionID = "damaged-session"
	if err := json.Unmarshal(f.call(t, clientA.Token, "POST", "/v1/runs", continued, 409), &refusal); err != nil || refusal.Code != "session_damaged" {
		t.Fatalf("damaged session continued: %+v %v", refusal, err)
	}
	after := f.submit(t, clientA.Token, scopedRequest(a, "after-release"))
	if final := waitCapabilityRun(t, f.engine, after.ID); final.State != core.Completed {
		t.Fatalf("released workspace did not run new work: %+v", final)
	}
	if err := json.Unmarshal(f.call(t, f.operator, "GET", "/v1/recovery", nil, 200), &report); err != nil ||
		len(report.Problems) != 0 || len(report.Released) != 2 {
		t.Fatalf("recovery report lost released records or kept their holds: %+v %v", report, err)
	}
	if err := json.Unmarshal(f.call(t, owner.Token, "GET", holdsPath, nil, 200), &holds); err != nil || holds.Held || holds.Released != 2 {
		t.Fatalf("holds after release: %+v %v", holds, err)
	}
	var diagnostic server.DiagnosticReport
	if err := json.Unmarshal(f.call(t, owner.Token, "GET", "/v1/diagnostics?features=&workspace="+url.QueryEscape(a), nil, 200), &diagnostic); err != nil {
		t.Fatal(err)
	}
	for _, check := range diagnostic.Checks {
		if check.ID == "runtime.configuration" && (check.Observed.Recovery == nil ||
			*check.Observed.Recovery != (server.DiagnosticRecovery{Released: 2})) {
			t.Fatalf("diagnostics lost the recovery summary: %+v", check)
		}
	}
}

func TestOpaqueQuarantineHoldsNewExecutionButAllowsProvenReceipt(t *testing.T) {
	f, backend, _, b, goodRequest := quarantineFixture(t, true)
	client := f.register(t, b, "read", "submit")
	f.call(t, client.Token, "GET", "/v1/runs/good", nil, 200)
	replayed := f.submit(t, client.Token, goodRequest)
	if replayed.ID != "good" || replayed.State != core.Completed {
		t.Fatalf("proven existing receipt was not available: %+v", replayed)
	}
	f.call(t, client.Token, "POST", "/v1/runs", scopedRequest(b, "cannot-prove-new-admission"), 503)
	f.call(t, f.operator, "POST", "/v1/lsp", lsp.StartRequest{RequestID: "opaque-lsp",
		Workspace: b, LanguageID: "go", Argv: []string{"/usr/bin/false"}}, 503)
	if backend.calls.Load() != 0 {
		t.Fatal("opaque history allowed an unproven effect")
	}
	data := f.call(t, f.operator, "GET", "/v1/recovery", nil, 200)
	var report server.RecoveryReport
	if err := json.Unmarshal(data, &report); err != nil || len(report.Problems) != 1 ||
		report.Problems[0].Attributed || report.Problems[0].Workspace != "" ||
		report.Problems[0].RequestID != "" {
		t.Fatalf("opaque journal acquired guessed ownership: %s, %v", data, err)
	}
	if strings.Contains(string(data), "never-expose-this") {
		t.Fatal("opaque parser contents entered diagnostics")
	}
}

func TestHeldGoalStopsThroughItsControlRouteAndNothingElse(t *testing.T) {
	directory := t.TempDir()
	store, token := fixtureAuthority(t)
	open := func() *capabilityFixture {
		t.Helper()
		engine, err := activefixture.New(t, t.Context(), core.Config{Directory: directory, Control: store,
			Credentials: capabilityCredentials{}, Backends: map[provider.Name]provider.Backend{provider.OpenAI: &capabilityBackend{}}})
		if err != nil {
			t.Fatal(err)
		}
		f := &capabilityFixture{engine: engine, store: store, operator: token}
		f.host = httptest.NewServer((&server.Server{Engine: engine, Control: store}).Handler())
		return f
	}
	workspace := canonicalTestWorkspace(t)
	f := open()
	goal := createPolicyGoal(t, f, workspace, "held-goal", "")
	f.host.Close()
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	request, err := core.ParseRequest(scopedRequest(workspace, "damaged-request"))
	if err != nil {
		t.Fatal(err)
	}
	damaged := core.Run{ID: "damaged", SessionID: "damaged-session", SessionIndex: 1, State: core.Running, Request: request}
	raw, err := json.Marshal(core.Event{Sequence: 1, RunID: damaged.ID, Kind: "state", Run: &damaged})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "runs", "damaged.jsonl"), append(raw, []byte("\n{\"sequence\":2,\"broken\":}\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	f = open()
	t.Cleanup(func() {
		f.host.Close()
		if err := f.engine.Close(); err != nil {
			t.Error(err)
		}
	})
	owner := f.register(t, "/", "read", "control")
	controls := "/v1/goals/" + goal.GoalID + "/controls"
	revision := goal.Goal.ControlRevision
	f.call(t, owner.Token, "GET", "/v1/goals/"+goal.GoalID, nil, 403)
	f.call(t, owner.Token, "POST", controls, core.GoalChange{RequestID: "pause", ExpectedControl: revision, Action: "pause"}, 503)
	var stopped core.GoalEvent
	if err := json.Unmarshal(f.call(t, owner.Token, "POST", controls, core.GoalChange{RequestID: "stop",
		ExpectedControl: revision, Action: "stop", Reason: "its workspace holds a damaged record"}, 201), &stopped); err != nil ||
		stopped.Goal == nil || stopped.Goal.State != core.GoalStopped {
		t.Fatalf("stop did not end the held goal: %+v %v", stopped, err)
	}
}
