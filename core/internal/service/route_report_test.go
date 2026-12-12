package service_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/service"
	"github.com/bivlabs/biv/core/internal/testdata/storagecheck"
	p "github.com/bivlabs/biv/core/protocol"
)

func TestRouteReportReachesTheReceipt(t *testing.T) {
	for _, mode := range []string{"recovered", "exhausted"} {
		t.Run(mode, func(t *testing.T) {
			f := newSignInFixture(t, provider.OpenAI, p.Unattended, true)
			var attempts atomic.Int32
			f.s.Engine.SetOAuthBackend(provider.OpenAI, &recoveryBackend{call: func(ctx context.Context, in provider.Input, delta func(string) error) (provider.Turn, error) {
				if mode == "recovered" && attempts.Add(1) == 2 {
					return provider.Turn{Text: "ok"}, nil
				}
				return provider.Turn{}, transient()
			}})
			start, err := f.s.StartTurn(f.ctx, f.who, f.q)
			storagecheck.OK(t, err)
			id := core.RunID(start.Turn.ID)
			terminal(t, f, id)
			settled, err := service.FinalReceipt(f.ctx, f.s.Engine, id)
			storagecheck.OK(t, err)
			r := settled.Receipt.Route
			if r == nil || r.Why != "retried" || r.Retries != 1 || r.Asked != "openai" || r.Model != "fixture" {
				t.Fatalf("route %+v", r)
			}
			if mode == "recovered" && (r.Ran != "openai" || len(r.Choices) != 0) ||
				mode == "exhausted" && (r.Ran != "" || !slices.Equal(r.Choices, []string{"try_later"})) {
				t.Fatalf("%s route %+v", mode, r)
			}
			if mode == "recovered" {
				return
			}
			receipt, err := service.ReceiptReader{Threads: f.s}.Read(f.ctx, f.who, p.TurnResumeParams{Turn: start.Turn.ID, Mode: p.ResumeObserve})
			storagecheck.OK(t, err)
			ended, _, err := f.s.Engine.Status(id)
			storagecheck.OK(t, err)
			shown := *r
			shown.Choices = nil
			words := present.RouteReportText(present.RouteReportWords(present.Lang(ended.DisplayLanguage), time.Local, ended.UpdatedAt, shown))
			if receipt.Route == nil || receipt.Route.Why != "retried" || !strings.HasSuffix(receipt.Report, "\n\n"+words) {
				t.Fatalf("receipt %+v", receipt)
			}
		})
	}
}

func TestRouteRefusalKeepsTheStopAndNamesTheRoutes(t *testing.T) {
	reset := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	stop := &core.PlanLimitStopError{Slot: "default", Until: &reset, Routes: []core.PlanRouteLeft{
		{Role: "primary", Provider: "openai", ResetAt: &reset}, {Role: "fallback", Provider: "anthropic"}}}
	err := service.RouteRefusal(stop, present.Korean, time.UTC)
	var refused *service.RouteRefused
	if !errors.As(err, &refused) || !errors.Is(err, core.ErrPlanLimitStop) || refused.Report.Why != "both_stopped" ||
		refused.Report.ResetAt == nil || !refused.Report.ResetAt.Equal(reset) || refused.Text == "" || refused.Display.Summary == "" {
		t.Fatalf("refusal %v %+v", err, refused)
	}
	said, choices := present.RouteReportWords(present.Korean, time.UTC, time.Now(), refused.Report)
	if refused.Text != present.RouteReportText(said, choices) {
		t.Fatalf("text %q", refused.Text)
	}
	other := errors.New("other")
	if service.RouteRefusal(other, present.English, time.UTC) != other {
		t.Fatal("an unrelated refusal was wrapped")
	}
}
