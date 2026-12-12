package stateboot

import (
	"context"
	"fmt"

	"github.com/bivlabs/biv/core/internal/desktop/consent"
	"github.com/bivlabs/biv/core/internal/drafts"
	"github.com/bivlabs/biv/core/internal/memory"
	"github.com/bivlabs/biv/core/internal/modelroster"
	"github.com/bivlabs/biv/core/internal/quota"
	"github.com/bivlabs/biv/core/internal/skills"
	"github.com/bivlabs/biv/core/internal/store/sqlite"
)

type Stores struct {
	Consent *consent.Store
	Memory  memory.Ledger
	Roster  *modelroster.SQLStore
	Quota   *quota.SQLStore
	Drafts  drafts.Saver
	Skills  skills.Catalog
}

func EngineStores(ctx context.Context, db *sqlite.DB, userRoot string) (*Stores, error) {
	var s Stores
	var err error
	if s.Consent, err = consent.OpenSQL(ctx, db); err != nil {
		return nil, fmt.Errorf("site and app consent: %w", err)
	}
	if s.Skills, err = skills.OpenSQL(ctx, db, userRoot); err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	if s.Roster, err = modelroster.OpenSQL(ctx, db); err != nil {
		return nil, fmt.Errorf("roster: %w", err)
	}
	if s.Quota, err = quota.OpenSQL(ctx, db); err != nil {
		return nil, fmt.Errorf("quota: %w", err)
	}
	if s.Drafts, err = drafts.OpenSQLite(ctx, db); err != nil {
		return nil, fmt.Errorf("drafts: %w", err)
	}
	if s.Memory, err = memory.OpenSQL(ctx, db); err != nil {
		return nil, fmt.Errorf("memory: %w", err)
	}
	return &s, nil
}
