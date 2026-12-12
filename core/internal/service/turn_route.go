package service

import (
	"context"
	"time"

	"github.com/bivlabs/biv/core/internal/access"
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/provider"
	p "github.com/bivlabs/biv/core/protocol"
)

type RouteRefused struct {
	Report  p.RouteReport
	Text    string
	Display p.Display
	err     error
}

func (e *RouteRefused) Error() string { return e.err.Error() }
func (e *RouteRefused) Unwrap() error { return e.err }

func RouteRefusal(err error, lang present.Lang, zone *time.Location) error {
	r := present.AdmissionRouteReport(err)
	if r == nil {
		return err
	}
	now := time.Now()
	return &RouteRefused{Report: *r, Text: present.RouteReportText(present.RouteReportWords(lang, zone, now, *r)),
		Display: present.RouteReportDisplay(lang, zone, now, *r), err: err}
}

func routeRefusal(ctx context.Context, s *Threads, err error) error {
	lang := present.English
	if s.Language != nil {
		if v, lerr := s.Language.Current(ctx); lerr == nil && v != "" {
			lang = present.Lang(v)
		}
	}
	return RouteRefusal(err, lang, routeZone(s))
}

func conversationSlot(runs []core.Run) string {
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Request; r.ModelSlot != "" || r.RouteAsked || r.Import != nil {
			return r.ModelSlot
		}
	}
	return ""
}

func accountReplaced(ctx context.Context, s *Threads, last core.Request) bool {
	now := core.SignedInAccount(ctx, s.Engine, last.Provider, last.Auth)
	return now != "" && now != last.AuthBindingID
}

func routeZone(s *Threads) *time.Location {
	if s.SubscriptionZone != nil {
		if zone := s.SubscriptionZone(); zone != nil {
			return zone
		}
	}
	return time.Local
}

func selectTurnModel(ctx context.Context, s *Threads, req *core.Request, thread p.ThreadID, runs []core.Run, loop p.LoopRequest) error {
	looped := s.Policy != nil || loop.Version == 1 || req.Loop.Version == 1
	attended := looped && !req.Unattended
	if len(runs) > 0 && runs[len(runs)-1].Request.Import == nil {
		r := runs[len(runs)-1].Request
		req.Provider, req.Auth, req.Model, req.AuthBindingID, req.Reasoning = r.Provider, r.Auth, r.Model, r.AuthBindingID, r.Reasoning
		replaced := attended && r.AuthBindingID != "" && accountReplaced(ctx, s, r)
		if replaced {
			req.AuthBindingID, req.AllowRouteChange = "", true
		}
		c, err := s.Engine.Roster.ConversationRoute(string(thread))
		if err != nil {
			return err
		}
		if c == nil && attended && choiceWithdrawn(runs, thread) {
			req.Provider, req.Auth, req.Model, req.AuthBindingID, req.Reasoning = "", "", "", "", provider.Reasoning{}
			req.AllowRouteChange = true
			return newConversationModel(s, req, thread, attended)
		}
		if c != nil && (c.Provider != string(r.Provider) || c.Auth != string(r.Auth) || c.Model != r.Model) {
			req.Provider, req.Auth, req.Model, req.Reasoning = provider.Name(c.Provider), provider.AuthMode(c.Auth), c.Model, provider.Reasoning{Effort: c.Effort}
			req.AllowRouteChange, req.RouteAsked = true, true
			if !looped || c.Provider != string(r.Provider) || c.Auth != string(r.Auth) {
				req.AuthBindingID = ""
			}
			return nil
		}
		if req.Unattended && r.Provider == provider.OpenAI && r.AuthBindingID == "" {
			return &core.SignInRequiredError{Reason: access.SignInAbsent}
		}
		name := conversationSlot(runs)
		if replaced || req.Unattended || name == "" || s.Policy == nil && loop.Version != 1 {
			return nil
		}
		slot, ok, err := s.Engine.Roster.Slot(name)
		if err != nil || !ok || slot.Fallback == nil {
			return err
		}
		if allowed, err := s.Engine.Roster.PlanSwitch(string(thread)); err != nil || !allowed {
			if err != nil {
				return err
			}
			return core.HoldSubscription(ctx, s.Engine, name, *req)
		}
		req.ModelSlot = name
		req.Provider, req.Auth, req.Model, req.AuthBindingID, req.Reasoning = "", "", "", "", provider.Reasoning{}
		return nil
	}
	if c, err := s.Engine.Roster.ConversationRoute(string(thread)); err != nil || c != nil {
		if err != nil {
			return err
		}
		req.Provider, req.Auth, req.Model, req.Reasoning = provider.Name(c.Provider), provider.AuthMode(c.Auth), c.Model, provider.Reasoning{Effort: c.Effort}
		req.AllowRouteChange, req.RouteAsked = true, true
		return nil
	}
	return newConversationModel(s, req, thread, attended)
}

func choiceWithdrawn(runs []core.Run, thread p.ThreadID) bool {
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i]; r.SessionID == core.SessionID(thread) && (r.Request.ModelSlot != "" || r.Request.RouteAsked || r.Request.Import != nil) {
			return r.Request.RouteAsked
		}
	}
	return false
}

func newConversationModel(s *Threads, req *core.Request, thread p.ThreadID, attended bool) error {
	d, err := s.Engine.Roster.Default()
	if err != nil {
		return err
	}
	if d != nil {
		req.Provider, req.Auth, req.Model, req.Reasoning.Effort = provider.Name(d.Provider), provider.AuthMode(d.Auth), d.Model, d.Effort
		return nil
	}
	for _, name := range []string{"default", "work"} {
		if _, ok, err := s.Engine.Roster.Slot(name); err != nil {
			return err
		} else if ok {
			req.ModelSlot = name
			if attended {
				allowed, err := s.Engine.Roster.PlanSwitch(string(thread))
				req.PlanSwitchOff = !allowed
				return err
			}
			return nil
		}
	}
	if req.Unattended {
		return &core.SignInRequiredError{Reason: access.SignInAbsent}
	}
	return provider.ErrCredentials
}
