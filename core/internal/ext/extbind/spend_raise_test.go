package extbind

import (
	"slices"
	"strings"
	"testing"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
)

func spendDecide(s *spendFixture, run core.Run, decision string) core.Event {
	s.t.Helper()
	ev := s.wait(run.ID, "approval_requested")[0]
	a := ev.Approval
	if _, err := s.engine.DecideApproval(s.ctx, run.ID, core.ApprovalDecision{RequestID: "decide-" + a.ID, ApprovalID: a.ID,
		RequestedSequence: ev.Sequence, SHA256: a.SHA256, Decision: decision}); err != nil {
		s.t.Fatal(err)
	}
	return ev
}

func spendAskedFor(ev core.Event) []string {
	got := []string{ev.Approval.ToolCall.ID}
	if d := ev.Approval.Danger; d != nil {
		got = append(got, d.Class)
		for _, t := range d.Targets {
			got = append(got, t.Kind+"="+t.Value)
		}
	}
	return got
}

func spendAsked(events []core.Event) bool {
	return slices.ContainsFunc(events, func(e core.Event) bool { return e.Kind == "approval_requested" })
}

func spendResultAt(t *testing.T, events []core.Event, id string) uint64 {
	t.Helper()
	i := slices.IndexFunc(events, func(e core.Event) bool { return e.Message != nil && e.Message.ToolCallID == id })
	if i < 0 {
		t.Fatalf("no result for %s", id)
	}
	return events[i].Sequence
}

func TestSpendLimitRaiseAsksThePerson(t *testing.T) {
	limit := func(id, args string) []provider.ToolCall { return []provider.ToolCall{spendLimit(id, args)} }
	s := newSpendFixture(t,
		limit("first", `{"service":"notes","amount":"1.00","currency":"USD"}`), nil,
		limit("lower", `{"service":"notes","amount":"0.50","currency":"USD"}`), nil,
		limit("raise", `{"service":"notes","amount":"5.00","currency":"USD"}`), nil,
		limit("clear", `{"service":"notes","clear":true}`), nil,
		[]provider.ToolCall{brief("answer"), spendCall("s1", "search")}, limit("injected", `{"service":"notes","amount":"9.00","currency":"USD"}`), nil,
		limit("unattended", `{"service":"notes","amount":"20.00","currency":"USD"}`), nil)
	limitNow := func() int64 {
		if l := s.status("notes").Limit; l != nil {
			return l.Micros
		}
		return -1
	}
	submit := func(policy string, unattended bool) core.Run {
		q := loop()
		q.ApprovalPolicy, q.Unattended = policy, unattended
		return s.submit(q)
	}

	for _, step := range []struct {
		id     string
		micros int64
	}{{"first", 1_000_000}, {"lower", 500_000}} {
		events := s.wait(submit("guarded", false).ID, "")
		if m := result(t, events, step.id); m.IsError || spendAsked(events) || limitNow() != step.micros {
			t.Fatalf("%s: asked %v, limit %d, result %+v", step.id, spendAsked(events), limitNow(), m)
		}
	}

	run := submit("", false)
	ev := spendDecide(s, run, "approve")
	if got := spendAskedFor(ev); !slices.Equal(got, []string{"raise", "spend_limit_raise", "service=notes", "limit_from=0.50 USD", "limit_to=5.00 USD"}) {
		t.Fatalf("raise asked for %v", got)
	}
	if m := result(t, s.wait(run.ID, ""), "raise"); m.IsError || limitNow() != 5_000_000 {
		t.Fatalf("approved raise: limit %d, result %+v", limitNow(), m)
	}

	run = submit("ask", false)
	ev = spendDecide(s, run, "deny")
	if got := spendAskedFor(ev); !slices.Equal(got, []string{"clear", "spend_limit_raise", "service=notes", "limit_from=5.00 USD"}) {
		t.Fatalf("clear asked for %v", got)
	}
	if m := result(t, s.wait(run.ID, ""), "clear"); !m.IsError || limitNow() != 5_000_000 {
		t.Fatalf("denied clear: limit %d, result %+v", limitNow(), m)
	}

	run = submit("guarded", false)
	ev = spendDecide(s, run, "deny")
	events := s.wait(run.ID, "")
	if ev.Approval.ToolCall.ID != "injected" || spendResultAt(t, events, "s1") > ev.Sequence || limitNow() != 5_000_000 {
		t.Fatalf("a raise after a tool result: asked for %v, limit %d", spendAskedFor(ev), limitNow())
	}

	events = s.wait(submit("guarded", true).ID, "")
	if m := result(t, events, "unattended"); !m.IsError || !strings.Contains(m.Content, "needs_owner") || spendAsked(events) || limitNow() != 5_000_000 {
		t.Fatalf("unattended raise: asked %v, limit %d, result %+v", spendAsked(events), limitNow(), m)
	}
}
