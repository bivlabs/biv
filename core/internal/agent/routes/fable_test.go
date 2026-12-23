package routes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/provider/claudecode"
	"github.com/bivlabs/biv/core/internal/quota"
)

type testSubscription struct {
	provider.Backend
	included, blocked bool
	calls, logins     int
}

func (s *testSubscription) Login(context.Context) (string, error) { s.logins++; return "account", nil }
func (*testSubscription) SignInCommand() string                   { return "" }
func (s *testSubscription) FableSubscription(binding string) (bool, bool) {
	return s.included && binding == "account", s.blocked
}
func (s *testSubscription) CompleteFableSubscription(_ context.Context, in provider.Input, _ func(string) error) (provider.Turn, error) {
	if included, blocked := s.FableSubscription(in.Credential.BindingID); !included || !blocked {
		return provider.Turn{}, provider.ErrCredentials
	}
	s.calls++
	return provider.Turn{Text: "covered"}, nil
}

type taskPlans struct {
	quota.Recorder
	latest  []quota.Status
	carried []quota.Window
}

func (q *taskPlans) List() ([]quota.Status, error) { return q.latest, nil }
func (q *taskPlans) Routing() ([]quota.Status, error) {
	out := append([]quota.Status(nil), q.latest...)
	out[0].Windows = append(out[0].Windows, q.carried...)
	return out, nil
}

var (
	testFable = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-fable-5-2", Effort: "xhigh"}
	opus      = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-opus-5-6", Effort: "xhigh"}
	sonnet    = modelroster.Choice{Provider: "anthropic", Auth: "oauth", Model: "claude-sonnet-5-6", Effort: "high"}
	astra     = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "xhigh"}
	maximum   = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.3-astra", Effort: "max"}
	sol       = modelroster.Choice{Provider: "openai", Auth: "oauth", Model: "gpt-6.2-sol", Effort: "high"}
)

func taskSlot(name string, primary, fallback modelroster.Choice) modelroster.Slot {
	return modelroster.Slot{Name: name, Primary: primary, Fallback: &fallback, SwitchAt: 20, StopAt: 3}
}

func taskFixture(family, shared, gpt float64) (*Owner, *testSubscription, *taskPlans, time.Time) {
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	reset := now.Add(time.Hour)
	backend := &testSubscription{included: true, blocked: true}
	r := New(nil, map[provider.Name]provider.Backend{provider.Anthropic: backend}, func() time.Time { return now }, nil)
	r.signIns[choiceRoute(testFable)] = routeSignIn{binding: "account", checked: now}
	r.signIns[choiceRoute(astra)] = routeSignIn{checked: now}
	q := &taskPlans{latest: []quota.Status{
		{Provider: "anthropic", Auth: "oauth", BindingID: "account", Source: "query", ObservedAt: now, Windows: []quota.Window{
			{Name: "seven_day_fable", UsedPercent: 100 - family, ResetAt: &reset}, {Name: "seven_day", UsedPercent: 100 - shared, ResetAt: &reset}}},
		{Provider: "openai", Auth: "oauth", Source: "response", ObservedAt: now, Windows: []quota.Window{{Name: "weekly", UsedPercent: 100 - gpt, ResetAt: &reset}}},
	}}
	return r, backend, q, now
}

func TestFableDispatchCannotOutliveCoverage(t *testing.T) {
	for _, change := range []string{"covered", "lost inclusion", "lost block", "account", "mode", "effort", "stale", "stop", "carried stop", "backend switch"} {
		t.Run(change, func(t *testing.T) {
			r, b, q, now := taskFixture(70, 80, 90)
			_, _, pin, err := r.SelectTask(taskSlot("plan", opus, astra), "complex-requirements", q, now, false)
			if err != nil || pin == nil {
				t.Fatalf("pin error %v", err)
			}
			if login, err := pin.Login(t.Context()); err != nil || login != "account" || b.logins != 0 {
				t.Errorf("admission probed external login: calls %d error %v", b.logins, err)
			}
			in := provider.Input{Model: testFable.Model, Reasoning: provider.Reasoning{Effort: "xhigh"}, Credential: provider.Credential{BindingID: "account", Mode: provider.OAuth}}
			switch change {
			case "lost inclusion":
				b.included = false
			case "lost block":
				b.blocked = false
			case "account":
				in.Credential.BindingID = "another"
			case "mode":
				in.Credential.Mode = provider.APIKey
			case "effort":
				in.Reasoning.Effort = "max"
			case "stale":
				q.latest[0].ObservedAt = now.Add(-quota.FreshFor - time.Second)
			case "stop":
				q.latest[0].Windows[1].UsedPercent = 97
			case "carried stop":
				q.carried = []quota.Window{{Name: "five_hour", UsedPercent: 99, ResetAt: q.latest[0].Windows[0].ResetAt}}
			case "backend switch":
				r.SetOAuthBackend(provider.Anthropic, preflightBackend{})
			}
			_, err = pin.Complete(t.Context(), in, nil)
			if change == "covered" || change == "backend switch" {
				if err != nil || b.calls != 1 {
					t.Fatalf("protected calls %d, error %v", b.calls, err)
				}
			} else if err == nil || b.calls != 0 {
				t.Fatalf("unprotected dispatch: calls %d, error %v", b.calls, err)
			}
		})
	}
}

func TestFableAvailability(t *testing.T) {
	for _, tc := range []struct {
		claude, gpt bool
		shared      float64
		want        modelroster.Choice
		failure     error
	}{
		{true, false, 80, testFable, nil}, {true, false, 3, modelroster.Choice{}, ErrPlanLimitStop},
		{false, true, 80, astra, nil}, {false, false, 80, modelroster.Choice{}, ErrSlotUnavailable},
	} {
		r, _, q, now := taskFixture(60, tc.shared, 80)
		if !tc.claude {
			r.signIns[choiceRoute(testFable)] = routeSignIn{reason: "signed_out", checked: now}
		}
		if !tc.gpt {
			r.signIns[choiceRoute(astra)] = routeSignIn{reason: "signed_out", checked: now}
		}
		got, _, _, err := r.SelectTask(taskSlot("plan", opus, astra), "complex-requirements", q, now, false)
		if !errors.Is(err, tc.failure) || got != tc.want {
			t.Errorf("%+v: got %v, %v", tc, got, err)
		}
	}
}

func TestFableRoleMatrix(t *testing.T) {
	for _, row := range []struct {
		role               string
		slot               modelroster.Slot
		familyOnly, shared modelroster.Choice
	}{
		{"complex-requirements", taskSlot("plan", opus, astra), opus, astra},
		{"system-design", taskSlot("engineering", astra, opus), opus, astra},
		{"technical-consult", taskSlot("consult", maximum, opus), maximum, maximum},
		{"repeated-failure", taskSlot("repair", opus, astra), opus, astra},
		{"deep-research", taskSlot("research", sol, sonnet), opus, sol},
		{"critical-review", taskSlot("review", opus, astra), opus, astra},
	} {
		t.Run(row.role, func(t *testing.T) {
			for _, tc := range []struct {
				family, shared float64
				want           modelroster.Choice
			}{
				{60, 80, testFable}, {3, 80, row.familyOnly}, {75, 3, row.shared}, {0, 0, row.shared},
			} {
				r, _, q, now := taskFixture(tc.family, tc.shared, 90)
				got, choice, pin, err := r.SelectTask(row.slot, row.role, q, now, false)
				if err != nil || got != tc.want || choice.Slot != row.slot.Name || (pin != nil) != (tc.want == testFable) {
					t.Errorf("family/shared %g/%g: %v pin=%t err=%v; want %v", tc.family, tc.shared, got, pin != nil, err, tc.want)
				}
			}
		})
	}
}

func TestFableSwitchAndStop(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		family, shared, opusLeft, gpt float64
		want                          modelroster.Choice
	}{
		{"above switch", 21, 50, 50, 80, testFable},
		{"at switch", 20, 50, 50, 80, opus},
		{"equal stays", 20, 40, 20, 20, testFable},
		{"shared low", 70, 20, 40, 30, astra},
		{"opus low", 2, 80, 20, 30, astra},
		{"opus stopped", 2, 80, 3, 10, astra},
		{"all stopped", 3, 80, 3, 3, modelroster.Choice{}},
		{"shared and gpt stopped", 50, 3, 80, 3, modelroster.Choice{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _, q, now := taskFixture(tc.family, tc.shared, tc.gpt)
			q.carried = []quota.Window{{Name: "seven_day_opus", UsedPercent: 100 - tc.opusLeft, ResetAt: q.latest[0].Windows[0].ResetAt}}
			got, _, _, err := r.SelectTask(taskSlot("plan", opus, astra), "complex-requirements", q, now, false)
			if tc.want.Model == "" {
				if !errors.Is(err, ErrPlanLimitStop) {
					t.Fatalf("got %v, %v", got, err)
				}
			} else if err != nil || got != tc.want {
				t.Errorf("got %v, %v want %v", got, err, tc.want)
			}
		})
	}
}

func TestFableProofIsNotASettingOrAPlan(t *testing.T) {
	if _, ok := any((*claudecode.Client)(nil)).(fableBackend); ok {
		t.Fatal("Claude Code has no hard overage guarantee")
	}
	for _, name := range []string{"unproven", "not included", "not blocked", "wrong binding", "expired family", "expired shared", "no reset", "missing family", "missing shared", "stale", "future", "carried family", "stale sign-in", "unverified backend", "no consent", "other role", "custom primary", "custom fallback", "custom limits", "unrecognized shared"} {
		t.Run(name, func(t *testing.T) {
			r, b, q, now := taskFixture(60, 75, 80)
			slot, role := taskSlot("plan", opus, astra), "complex-requirements"
			s := &q.latest[0]
			switch name {
			case "unproven":
				b.included, b.blocked = false, false
			case "not included":
				b.included = false
			case "not blocked":
				b.blocked = false
			case "wrong binding":
				s.BindingID = "other"
			case "expired family":
				s.Windows[0].ResetAt = &now
			case "expired shared":
				s.Windows[1].ResetAt = &now
			case "no reset":
				s.Windows[0].ResetAt = nil
			case "missing family":
				s.Windows = s.Windows[1:]
			case "missing shared":
				s.Windows = s.Windows[:1]
			case "stale":
				s.ObservedAt = now.Add(-quota.FreshFor - time.Second)
			case "future":
				s.ObservedAt = now.Add(time.Minute)
			case "carried family":
				q.carried, s.Windows = s.Windows[:1], s.Windows[1:]
			case "stale sign-in":
				r.staleSignIn(choiceRoute(testFable))
			case "unverified backend":
				r.SetOAuthBackend(provider.Anthropic, preflightBackend{})
			case "other role":
				role = "critical-review"
			case "custom primary":
				slot.Primary.Effort = "max"
			case "custom fallback":
				slot.Fallback.Model = "custom"
			case "custom limits":
				slot.StopAt = 4
			case "unrecognized shared":
				s.Windows[1].Name = "unknown"
			}
			got, _, pin, err := r.SelectTask(slot, role, q, now, name == "no consent")
			if got != slot.Primary || pin != nil || err != nil {
				t.Fatalf("got %v, pin=%t, err=%v", got, pin != nil, err)
			}
		})
	}
}
