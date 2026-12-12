package rpc

import (
	"context"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func parityRoute(t *testing.T) {
	at := time.Now().UTC()
	s := parityServer(t, core.Config{Clock: func() time.Time { return at }}, parityCalls())
	limits := &service.SubscriptionLimits{Engine: s.engine, Store: s.engine.Quota.(*quota.SQLStore), Now: func() time.Time { return at },
		Subscriptions: func() (map[string]string, <-chan struct{}) { return map[string]string{"openai": s.binding}, nil }}
	stop, err := limits.Observe(t.Context(), func(p.QuotaResult) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if err := s.server.Register("quota/read", method(limits.Read)); err != nil {
		t.Fatal(err)
	}
	s.both(t, func(t *testing.T, v paritySide) {
		c := v.cut(t, v.start(t, "route", "calculate"))
		if c.Request.Provider != provider.OpenAI || c.Request.Auth != provider.OAuth || c.Request.Model != "fixture" || s.binding == "" || c.Request.AuthBindingID != s.binding {
			t.Fatal("wrong subscription")
		}
		for _, sample := range []struct {
			binding       string
			seen, reset   time.Time
			wantAvailable bool
		}{
			{s.binding, at.Add(-quota.FreshFor), at.Add(time.Hour), false},
			{s.binding, at, at, false},
			{"other", at, at.Add(time.Hour), false},
			{s.binding, at, at.Add(time.Hour), true},
		} {
			if err := s.engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: sample.binding, ObservedAt: sample.seen, Source: "query",
				Windows: []quota.Window{{Name: "primary", UsedPercent: 25, Minutes: 300, ResetAt: &sample.reset}}}); err != nil {
				t.Fatal(err)
			}
			r := invoke[p.QuotaResult](t, v.peer, "quota/read", p.Empty{})
			if !sample.wantAvailable && len(r.Windows) != 0 || sample.wantAvailable && (len(r.Windows) != 1 || r.Windows[0].RemainingPercent == nil || *r.Windows[0].RemainingPercent != 75) {
				t.Fatalf("available=%t windows=%v", sample.wantAvailable, r.Windows)
			}
		}
	})
}

func parityUsage(t *testing.T) {
	at := time.Now().UTC()
	reset := at.Add(time.Hour)
	var resetWindow bool
	model := &parityModel{reply: func(_ context.Context, _ provider.Input, n int) (provider.Turn, error) {
		if n == 1 {
			return parityBrief(), nil
		}
		if n == 2 {
			return parityCall("write_file", `{"path":"sample","content":"stored"}`), nil
		}
		end := reset
		if resetWindow {
			end = reset.Add(time.Hour)
		}
		return provider.Turn{Text: "42", Quota: &provider.Quota{Windows: []provider.QuotaWindow{{Name: "primary", UsedPercent: 33, Minutes: 300, ResetAt: end}}}}, nil
	}}
	s := parityServer(t, core.Config{Clock: func() time.Time { return at }}, model)
	s.threads.SubscriptionZone = func() *time.Location { return time.UTC }
	s.both(t, func(t *testing.T, v paritySide) {
		for _, prompt := range []string{"estimate", "reset"} {
			resetWindow = prompt == "reset"
			if err := s.engine.Quota.Record(quota.Status{Provider: "openai", Auth: "oauth", BindingID: s.binding, ObservedAt: at, Source: "query",
				Windows: []quota.Window{{Name: "primary", UsedPercent: 30, Minutes: 300, ResetAt: &reset}}}); err != nil {
				t.Fatal(err)
			}
			id := v.start(t, prompt, prompt)
			v.cut(t, id)
			var use []p.PlanUsage
			if v.mode == p.Unattended {
				use = v.receipt(t, id).PlanUse
			} else {
				h := invoke[p.ThreadReadResult](t, v.peer, "thread/read", p.ThreadReadParams{Thread: v.thread})
				for _, tr := range h.Turns {
					if tr.ID != id {
						continue
					}
					for _, item := range tr.Items {
						if d := item.Detail; d != nil && d.Evidence != nil && len(d.Evidence.Usage) != 0 {
							use = d.Evidence.Usage
						}
					}
				}
			}
			if prompt == "reset" {
				if len(use) != 0 {
					t.Fatal("reset window reported as comparable", use)
				}
				continue
			}
			if len(use) != 1 || use[0].Provider != "openai" || len(use[0].Windows) != 1 {
				t.Fatal("missing plan estimate", use)
			}
			x := use[0].Windows[0]
			if !x.ResetsAt.Equal(reset) || x.BeforeUsedPercent != 30 || x.AfterUsedPercent != 33 || x.EstimatedUsedPercent == nil || *x.EstimatedUsedPercent != 3 {
				t.Fatal("wrong estimate", x)
			}
		}
	})
}
