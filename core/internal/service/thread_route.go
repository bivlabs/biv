package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/service/access"
	p "github.com/bivlabs/biv/core/protocol"
)

type ThreadRoute struct{ Threads *Threads }

func (r ThreadRoute) Choose(ctx context.Context, who control.Principal, q p.ThreadRouteParams) (p.ThreadRouteResult, error) {
	var out p.ThreadRouteResult
	s := r.Threads
	grant := "read"
	if q.Plan != "" {
		grant = "control"
	}
	if err := require(who, grant); err != nil {
		return out, err
	}
	ask, ok := threadRouteAsk(q.Plan)
	if !ok || q.Plan != "" && (q.RequestKey == "" || len(q.RequestKey) > 128) {
		return out, core.ErrInvalid
	}
	adoptAttended(ctx, s, who, q.Thread, "")
	if err := checkThreadBinding(ctx, who, q.Thread, ""); err != nil {
		return out, err
	}
	runs, err := s.history(ctx, who, q.Thread)
	if err != nil {
		return out, err
	}
	if q.Plan != "" {
		var current core.Request
		if len(runs) > 0 && runs[len(runs)-1].Request.Import == nil {
			current = runs[len(runs)-1].Request
		}
		unattended := core.ThreadAttendance(core.SessionID(q.Thread)) == p.Unattended || current.Unattended || current.AgentClient
		sum := sha256.Sum256([]byte(access.Caller(who) + "\x00" + q.RequestKey))
		got, err := core.ChooseConversationModel(ctx, s.Engine, string(q.Thread), current, unattended, "route-"+hex.EncodeToString(sum[:12]), ask)
		if errors.Is(err, modelroster.ErrChoiceConflict) {
			return out, core.ErrConflict
		}
		if err != nil {
			return out, err
		}
		out.Result, out.Reason = got.Result, got.Reason
	}
	route, err := s.Engine.Roster.ConversationRoute(string(q.Thread))
	if err != nil {
		return out, err
	}
	out.Plan = threadRoutePlan(route)
	return out, nil
}

func threadRouteAsk(plan string) (modelroster.Ask, bool) {
	ask := modelroster.Ask{Scope: "conversation"}
	switch plan {
	case "":
	case p.RoutePlanAuto:
		ask.Profile = "default"
	case p.RoutePlanChatGPT:
		ask.Plan = modelroster.PlanChatGPT
	case p.RoutePlanClaude:
		ask.Plan = modelroster.PlanClaude
	default:
		return ask, false
	}
	return ask, true
}

func threadRoutePlan(route *modelroster.Choice) string {
	switch {
	case route == nil:
		return p.RoutePlanAuto
	case route.Provider == "anthropic":
		return p.RoutePlanClaude
	default:
		return p.RoutePlanChatGPT
	}
}
