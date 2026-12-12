package present

import (
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/decisions"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools"
	"github.com/bivlabs/biv/core/protocol"
)

func TestProtectedBatchDisclosureAndLiveExpiry(t *testing.T) {
	targets := []tools.ActionTarget{{Kind: "source", Value: "draft one"}, {Kind: "destination", Value: "saved one"},
		{Kind: "source", Value: "spare"}, {Kind: "trash", Value: "spare"}}
	r := core.ApprovalRequest{ID: decisions.ProtectedApprovalPrefix + "fixture", SHA256: strings.Repeat("a", 64),
		Danger: &tools.Danger{Action: tools.Action{Class: "protected_file_batch", Targets: targets}}}
	for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
		open := core.Event{Kind: "approval_requested", Approval: &r}
		turn, approvals := checked(t, lang, journal(state(core.Running), open))
		a := approvals[0]
		if a.Effect != protocol.EffectIrreversible || a.Display != turn.Items[0].Display || a.Display.Summary != turn.Items[0].Text ||
			a.Display.Title != words[moveBatch].Title || !strings.HasSuffix(a.Display.Summary, " → "+words[trashDestination].Title) ||
			!strings.Contains(a.Display.Summary, targets[0].Value) || !strings.Contains(a.Display.Summary, targets[1].Value) ||
			!strings.Contains(a.Display.Summary, targets[2].Value) {
			t.Fatalf("undisclosed batch: %+v", a)
		}
		local := *words
		view := NewRun(lang, nil)
		view.words = &local
		view.Apply(open)
		if got := view.approvals[0].Display; got != a.Display {
			t.Fatalf("%s: copied table produced %+v, want %+v", lang, got, a.Display)
		}
		d := core.ApprovalDecision{ApprovalID: a.ID, RequestedSequence: a.Revision, SHA256: a.SHA256, Decision: string(protocol.DecisionExpired)}
		project := func(d core.ApprovalDecision) (protocol.Turn, protocol.Approval) {
			turn, a := checked(t, lang, journal(state(core.Running), open, core.Event{Kind: "approval_decided", ApprovalDecision: &d}))
			return turn, a[0]
		}
		for _, change := range []func(*core.ApprovalDecision){
			func(x *core.ApprovalDecision) { x.ApprovalID += "other" },
			func(x *core.ApprovalDecision) { x.RequestedSequence++ },
			func(x *core.ApprovalDecision) { x.SHA256 = strings.Repeat("b", 64) },
		} {
			wrong := d
			change(&wrong)
			if turn, a := project(wrong); turn.State != protocol.TurnWaiting || a.Decision != nil {
				t.Fatal(turn.State, a)
			}
		}
		if turn, a := project(d); a.Decision == nil || *a.Decision != protocol.DecisionExpired ||
			a.Display.Done != words[expired].Done || turn.State != protocol.TurnRunning || turn.Items[0].State != protocol.ItemCompleted {
			t.Fatalf("unresolved expiry: %+v %+v", turn, a)
		}
	}
	r.ID = "legacy"
	_, a := checked(t, English, journal(state(core.Running), core.Event{Kind: "approval_requested", Approval: &r},
		core.Event{Kind: "approval_decided", ApprovalDecision: &core.ApprovalDecision{ApprovalID: r.ID, RequestedSequence: 2, SHA256: r.SHA256, Decision: "expired"}}))
	if a[0].Decision != nil || a[0].Effect != protocol.EffectUnknown || strings.Contains(a[0].Display.Summary, targets[0].Value) {
		t.Fatal(a)
	}
}

func TestApprovalLifecycle(t *testing.T) {
	call := provider.ToolCall{ID: "upload", Name: "run_command", Arguments: []byte(`{"argv":["git","push","origin","main"]}`)}
	r := core.ApprovalRequest{ID: "ask1", SHA256: strings.Repeat("ab", 32), Workspace: "/work", ToolCall: call,
		Danger: &tools.Danger{Action: tools.Action{Class: "git_push", Summary: "Push to origin"}}}
	d := core.ApprovalDecision{RequestID: "answer", ApprovalID: r.ID, SHA256: r.SHA256, RequestedSequence: 3, Decision: "approve"}
	for _, tc := range []struct {
		lang     Lang
		decision protocol.Decision
		done     string
	}{
		{English, protocol.DecisionApprove, en[approved].Done},
		{Korean, protocol.DecisionDeny, ko[denied].Done},
		{English, protocol.DecisionExpired, en[expired].Done},
	} {
		d.Decision = string(tc.decision)
		last := core.Event{Kind: "approval_decided", ApprovalDecision: &d}
		wantState := protocol.TurnRunning
		if tc.decision == protocol.DecisionExpired {
			last, wantState = state(core.Cancelled), protocol.TurnStopped
		}
		events := journal(state(core.Running), core.Event{Kind: "tool_started", ToolCall: &call},
			core.Event{Kind: "approval_requested", Approval: &r}, last)
		turn, approvals := checked(t, tc.lang, events[:3])
		if turn.State != protocol.TurnWaiting || len(approvals) != 1 || len(turn.Items) != 2 {
			t.Fatalf("pending: %+v, %+v", turn, approvals)
		}
		a, item := approvals[0], turn.Items[1]
		if a.ID != r.ID || a.Effect != protocol.EffectOutbound || a.Revision != 3 || a.SHA256 != r.SHA256 || a.Decision != nil ||
			item.Kind != protocol.ItemApproval || item.ID != a.Item || item.State != protocol.ItemRunning ||
			item.Display != a.Display || item.Display.Doing == "" || item.Detail.Command != "git push origin main" {
			t.Fatalf("approval identity/content: %+v, %+v", a, item)
		}
		turn, approvals = checked(t, tc.lang, events)
		a = approvals[0]
		if a.Decision == nil || *a.Decision != tc.decision || turn.State != wantState || a.Item != item.ID || len(turn.Items) != 2 ||
			turn.Items[1].State != protocol.ItemCompleted || a.Display != turn.Items[1].Display || a.Display.Done != tc.done {
			t.Fatalf("resolution: %+v, %+v", a, turn)
		}
	}
}

func TestApprovalDecisionBindsOriginal(t *testing.T) {
	r := core.ApprovalRequest{ID: "ask", SHA256: strings.Repeat("ab", 32),
		Danger: &tools.Danger{Action: tools.Action{Class: "delete_recursive"}}}
	for _, d := range []core.ApprovalDecision{
		{ApprovalID: r.ID, SHA256: r.SHA256, RequestedSequence: 1, Decision: "approve"},
		{ApprovalID: r.ID, SHA256: strings.Repeat("cd", 32), RequestedSequence: 2, Decision: "deny"},
		{ApprovalID: "other", SHA256: r.SHA256, RequestedSequence: 2, Decision: "approve"},
	} {
		turn, approvals := checked(t, English, journal(state(core.Running),
			core.Event{Kind: "approval_requested", Approval: &r}, core.Event{Kind: "approval_decided", ApprovalDecision: &d}))
		if turn.State != protocol.TurnWaiting || approvals[0].Decision != nil || approvals[0].Effect != protocol.EffectIrreversible {
			t.Fatalf("stale or foreign decision changed approval: %+v", approvals)
		}
	}
	r.ToolCall = provider.ToolCall{ID: "call", Name: "run_command", Arguments: []byte(`{"argv":["git","push"]}`)}
	for _, danger := range []*tools.Danger{nil, {Action: tools.Action{Class: "unclassified"}}} {
		r.Danger = danger
		for lang, words := range map[Lang]*phrases{English: &en, Korean: &ko} {
			turn, approvals := checked(t, lang, journal(state(core.Running), core.Event{Kind: "approval_requested", Approval: &r}))
			if approvals[0].Effect != protocol.EffectUnknown || approvals[0].Display != words[permission] ||
				turn.Items[0].Detail.Command != "git push" {
				t.Fatalf("unclassified action: %+v, %+v", approvals[0], turn.Items[0].Detail)
			}
		}
	}
}
