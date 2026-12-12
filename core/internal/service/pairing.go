package service

import (
	"context"
	"crypto/rand"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

func EnablePairing(ctx context.Context, b *control.Pairing) {
	c := ctx.Value(attendanceKey{}).(*attendanceConnection)
	c.canPair, c.pairing = true, b
}

func (s *Threads) PairApprovals(ctx context.Context, who control.Principal, q p.ApprovalPairParams) (p.ApprovalPairResult, error) {
	var out p.ApprovalPairResult
	c := connectionFor(ctx, who)
	if c == nil || !c.canPair {
		return out, control.ErrForbidden
	}
	if q.Turn != "" || q.ID != "" {
		if !core.IsProtectedApproval(q.ID) || q.Workspace != "" {
			return out, core.ErrInvalid
		}
		target, err := s.gate(ctx, who, q.ID, false)
		if err != nil {
			return out, err
		}
		if string(target.RunID) != string(q.Turn) || target.Approval.Danger == nil || target.Hold == nil {
			return out, core.ErrNotFound
		}
		switch target.Approval.Danger.Class {
		case "browser_irreversible", "computer_irreversible":
			return out, control.ErrForbidden
		}
		run, _, err := s.Engine.Status(target.RunID)
		if err != nil {
			return out, err
		}
		if run.Request.ClientID != c.client {
			return out, control.ErrForbidden
		}
		q.Workspace = target.Approval.Workspace
		out.Class = target.Approval.Danger.Class
		out.Revision, out.SHA256 = target.Sequence, target.Approval.SHA256
		for _, t := range target.Approval.Danger.Targets {
			out.Targets = append(out.Targets, p.ApprovalTarget{Kind: t.Kind, Value: t.Value, Count: t.Count})
		}
	}
	c.mu.RLock()
	already := c.pairing != nil
	c.mu.RUnlock()
	if already {
		return out, core.ErrConflict
	}
	b, id, err := who.BeginPairing(c.life, q.Workspace, control.EffectSubject{Run: string(q.Turn), ID: q.ID, Sequence: out.Revision, Digest: out.SHA256})
	if err != nil {
		return out, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pairing != nil {
		return out, core.ErrConflict
	}
	c.pairing = b
	out.Challenge = id
	out.Workspace = q.Workspace
	return out, err
}

func (s *Threads) DecideProtected(ctx context.Context, who control.Principal, q p.ApprovalDecideParams) (p.ApprovalResult, error) {
	var out p.ApprovalResult
	c := connectionFor(ctx, who)
	if c == nil || !c.canPair || !who.HasGrant(control.ManageGrant) || !core.IsProtectedApproval(q.ID) {
		return out, control.ErrForbidden
	}
	target, found, err := core.LookupGate(s.Engine, q.ID, false)
	if err != nil {
		return out, err
	}
	if !found || target.Hold == nil {
		return out, core.ErrNotFound
	}
	run, _, err := s.Engine.Status(target.RunID)
	if err != nil {
		return out, err
	}
	if q.Revision != target.Sequence || q.SHA256 != target.Approval.SHA256 {
		return out, core.ErrConflict
	}
	m, release, err := s.mutation(who, "approval/decideProtected", q.RequestKey, q)
	if err != nil {
		return out, err
	}
	defer release()
	if _, _, err := s.receipt(m); err != nil {
		return out, err
	}
	c.mu.RLock()
	b := c.pairing
	c.mu.RUnlock()
	event, err := core.DecidePaired(ctx, s.Engine, b, who, run, core.ApprovalDecision{RequestID: rand.Text(), ApprovalID: q.ID, RequestedSequence: q.Revision, SHA256: q.SHA256, Decision: string(q.Decision)}, m)
	a, _, late, err := s.decision(ctx, target, event, err)
	if err != nil {
		return out, err
	}
	if len(a) != 1 || a[0].Decision == nil {
		return out, core.ErrConflict
	}
	out.Approval = a[0]
	if late {
		return out, &AlreadyDecided{Approval: &out.Approval}
	}
	return out, nil
}
