package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
	p "github.com/bivlabs/biv/core/protocol"
)

func routeFaultCall(t *testing.T, ctx context.Context, err error) *p.Error {
	t.Helper()
	h := method(func(context.Context, control.Principal, p.TurnStartParams) (p.TurnResult, error) {
		return p.TurnResult{}, err
	})
	_, fault := h(ctx, control.Principal{}, []byte(`{}`))
	if fault == nil {
		t.Fatal("no fault")
	}
	return fault
}

func TestRouteFaultReachesEveryCaller(t *testing.T) {
	reset := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	stop := &core.PlanLimitStopError{Slot: "default", Until: &reset, Routes: []core.PlanRouteLeft{
		{Role: "primary", Provider: "openai", ResetAt: &reset}, {Role: "fallback", Provider: "anthropic"}}}
	off := &core.SlotUnavailableError{SlotUnavailable: core.SlotUnavailable{Routes: []core.SlotRouteOff{{Role: "primary", Provider: "openai"}}}}
	f := routeFaultCall(t, t.Context(), stop)
	if f.Code != p.CodeBiv || f.Data == nil || f.Data.Kind != "limit.plan_window_used" || f.Data.Message == "" || f.Data.Display == nil ||
		f.Data.Route == nil || f.Data.Route.Why != "both_stopped" || f.Data.Route.ResetAt == nil || !f.Data.Route.ResetAt.Equal(reset) {
		t.Fatalf("plan stop %+v %+v", f, f.Data)
	}
	f = routeFaultCall(t, t.Context(), off)
	if f.Code != p.CodeBiv || f.Data == nil || f.Data.Kind != p.ErrorKind("sign_in_required."+string(access.SignInAbsent)) || f.Data.Route == nil || f.Data.Route.Why != "signed_out" {
		t.Fatalf("slot unavailable %+v %+v", f, f.Data)
	}
	worded := service.RouteRefusal(stop, present.Korean, time.UTC)
	var refused *service.RouteRefused
	if !errors.As(worded, &refused) {
		t.Fatal(worded)
	}
	if f := routeFaultCall(t, t.Context(), worded); f.Data.Message != refused.Text || *f.Data.Display != refused.Display {
		t.Fatalf("worded refusal %+v", f.Data)
	}
	if f := routeFaultCall(t, t.Context(), errors.New("other")); f.Code != p.CodeInternal || f.Data != nil {
		t.Fatalf("unrelated %+v", f)
	}
}
