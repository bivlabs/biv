package service

import (
	"context"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

func selectTurnRoute(ctx context.Context, s *Threads, req *core.Request, thread p.ThreadID, runs []core.Run, loop p.LoopRequest) error {
	if err := selectTurnModel(ctx, s, req, thread, runs, loop); err != nil {
		return err
	}
	if loop.Version != 1 && req.Loop.Version != 1 {
		return nil
	}
	return effortTurn(ctx, s, req, runs)
}

func effortTurn(ctx context.Context, s *Threads, req *core.Request, runs []core.Run) error {
	intent, err := s.Engine.Roster.EffortIntent(string(req.SessionID))
	if err != nil {
		return err
	}
	if intent == "" && (len(runs) == 0 || runs[len(runs)-1].Request.EffortIntent == "") {
		return nil
	}
	req.EffortIntent = intent
	if req.ModelSlot != "" {
		slot, ok, err := s.Engine.Roster.Slot(req.ModelSlot)
		if err != nil || !ok || intent == "" {
			return err
		}
		for _, c := range effortSlotRoutes(slot) {
			core.KnowEfforts(ctx, s.Engine, core.Request{Provider: provider.Name(c.Provider), Auth: provider.AuthMode(c.Auth), Model: c.Model})
		}
		return nil
	}
	if req.Reasoning.Effort, err = effortBase(s, *req); err != nil || intent == "" {
		return err
	}
	core.KnowEfforts(ctx, s.Engine, *req)
	return nil
}

func effortBase(s *Threads, req core.Request) (string, error) {
	same := func(c modelroster.Choice) bool {
		return c.Provider == string(req.Provider) && c.Auth == string(req.Auth) && c.Model == req.Model
	}
	row, err := s.Engine.Roster.ConversationRoute(string(req.SessionID))
	if err != nil || row != nil && same(*row) {
		if err != nil {
			return "", err
		}
		return row.Effort, nil
	}
	pin, err := s.Engine.Roster.Default()
	if err != nil || pin != nil {
		if err != nil || !same(modelroster.Choice(*pin)) {
			return "", err
		}
		return pin.Effort, nil
	}
	for _, name := range []string{"default", "work"} {
		slot, ok, err := s.Engine.Roster.Slot(name)
		if err != nil || !ok {
			if err != nil {
				return "", err
			}
			continue
		}
		for _, c := range effortSlotRoutes(slot) {
			if same(c) {
				return c.Effort, nil
			}
		}
		return "", nil
	}
	return "", nil
}

func effortSlotRoutes(slot modelroster.Slot) []modelroster.Choice {
	if slot.Fallback == nil {
		return []modelroster.Choice{slot.Primary}
	}
	return []modelroster.Choice{slot.Primary, *slot.Fallback}
}
