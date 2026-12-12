package service

import (
	"fmt"
	"sync"
	"time"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/quota"
)

const (
	clientRunLimitCode   = "client_run_limit"
	clientQuotaFloorCode = "client_quota_floor"
)

type LimitError struct {
	Code    string
	message string
}

func (e *LimitError) Error() string { return e.message }

var clientAdmission sync.Mutex

func AdmitClient(engine *core.Engine, p control.Principal, request core.Request, retried func() bool) (func(), error) {
	if p.IsOperator() {
		return func() {}, nil
	}
	d := p.Descriptor()
	if d.MaxActiveRuns == 0 && d.StopAtLeftPercent == 0 {
		return func() {}, nil
	}
	clientAdmission.Lock()
	if retried() {
		return clientAdmission.Unlock, nil
	}
	if d.MaxActiveRuns > 0 {
		active := 0
		for _, run := range engine.List() {
			if run.State == core.Running && run.ParentRunID == "" && run.Request.ClientID == d.ID {
				active++
			}
		}
		if active >= d.MaxActiveRuns {
			clientAdmission.Unlock()
			return nil, &LimitError{clientRunLimitCode,
				fmt.Sprintf("client run limit: %d of %d runs are running", active, d.MaxActiveRuns)}
		}
	}
	if d.StopAtLeftPercent > 0 {
		if err := quotaFloor(engine, request, d.StopAtLeftPercent, time.Now()); err != nil {
			clientAdmission.Unlock()
			return nil, err
		}
	}
	return clientAdmission.Unlock, nil
}

type planRoute struct{ provider, auth, model string }

func quotaFloor(engine *core.Engine, request core.Request, floor int, now time.Time) error {
	var routes []planRoute
	switch {
	case request.ModelSlot != "" && request.Model == "":
		slot, found, err := engine.Roster.Slot(request.ModelSlot)
		if err != nil || !found {
			return nil
		}
		routes = append(routes, planRoute{slot.Primary.Provider, slot.Primary.Auth, slot.Primary.Model})
		if slot.Fallback != nil {
			routes = append(routes, planRoute{slot.Fallback.Provider, slot.Fallback.Auth, slot.Fallback.Model})
		}
	case request.Auth == provider.OAuth:
		routes = append(routes, planRoute{string(request.Provider), string(request.Auth), request.Model})
	}
	if len(routes) == 0 {
		return nil
	}
	statuses, err := engine.Quota.List()
	if err != nil {
		return nil
	}
	var refusal error
	for _, route := range routes {
		if route.auth != string(provider.OAuth) {
			return nil
		}
		low := lowWindow(statuses, route, floor, now)
		if low == nil {
			return nil
		}
		if refusal == nil {
			refusal = low
		}
	}
	return refusal
}

func lowWindow(statuses []quota.Status, route planRoute, floor int, now time.Time) error {
	low := quota.LimitingWindow(statuses, route.provider, route.auth, "", route.model, now)
	if low == nil || 100-low.UsedPercent >= float64(floor) {
		return nil
	}
	reset := "at an unreported time"
	if low.ResetAt != nil {
		reset = "at " + low.ResetAt.UTC().Format(time.RFC3339)
	}
	return &LimitError{clientQuotaFloorCode, fmt.Sprintf(
		"client plan floor %d%%: the %s %s plan window %q has %.0f%% left and resets %s",
		floor, route.provider, route.auth, low.Name, 100-low.UsedPercent, reset)}
}
