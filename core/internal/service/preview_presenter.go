package service

import (
	"context"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
	p "github.com/bivlabs/biv/core/protocol"
)

type presenterKey struct{}
type automaticPreviewKey struct{}

type PreviewPresenter struct {
	ctx context.Context
	who control.Principal
}

func WithPreviewPresenter(ctx context.Context, who control.Principal) context.Context {
	return context.WithValue(ctx, presenterKey{}, who)
}

func AttachedPresenter(ctx context.Context) (*PreviewPresenter, context.CancelFunc) {
	who, ok := ctx.Value(presenterKey{}).(control.Principal)
	c := connectionFor(ctx, who)
	if !ok || c == nil {
		return nil, nil
	}
	life, cancel := context.WithCancel(context.WithValue(c.life, attendanceKey{}, c))
	return &PreviewPresenter{context.WithValue(life, presenterKey{}, who), who}, cancel
}

func trustedPreview(ctx context.Context, who control.Principal, run core.Run, bound bool) bool {
	c := connectionFor(ctx, who)
	if c == nil || ctx.Value(presenterKey{}) != who || c.client != run.Request.ClientID || c.life.Err() != nil {
		return false
	}
	c.mu.RLock()
	pair, attached := c.pairing, c.threads[p.ThreadID(run.SessionID)]
	c.mu.RUnlock()
	return (!bound || attached) && pair.Live(c.client, run.Request.Workspace)
}

func ElectPresenter(run core.Run, candidates []*PreviewPresenter) *PreviewPresenter {
	if run.Attendance != p.Attended || previewHeadless(run) || run.Request.Loop.Version != 1 || run.ParentRunID != "" || run.State != core.Completed {
		return nil
	}
	for _, peer := range candidates {
		if trustedPreview(peer.ctx, peer.who, run, true) {
			return peer
		}
	}
	return nil
}

func (peer *PreviewPresenter) Open(s *Threads, run core.Run, item p.ItemID) error {
	if !trustedPreview(peer.ctx, peer.who, run, true) {
		return control.ErrForbidden
	}
	_, err := s.OpenPreview(context.WithValue(peer.ctx, automaticPreviewKey{}, true), peer.who, p.PreviewOpenParams{Item: item})
	if peer.ctx.Err() != nil {
		return peer.ctx.Err()
	}
	return err
}

func previewHeadless(run core.Run) bool {
	return run.Request.Unattended || run.Request.AgentClient || run.Attendance == p.Unattended
}
