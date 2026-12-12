package core

import (
	"context"

	"github.com/bivlabs/biv/core/internal/drafts"
)

func (e *Engine) SaveDraft(ctx context.Context, change drafts.Change) (drafts.Receipt, error) {
	if change.Images != nil {
		if _, err := e.resolveImages(ctx, *change.Images); err != nil {
			return drafts.Receipt{}, err
		}
	}
	if change.Intent != nil {
		if _, err := e.intentRecord(Request{Workspace: change.Workspace, Intent: change.Intent}); err != nil {
			return drafts.Receipt{}, err
		}
	}
	return e.Drafts.Put(ctx, change)
}
