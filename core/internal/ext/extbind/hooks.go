package extbind

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/bivlabs/biv/core/internal/ext/extport"
	"github.com/bivlabs/biv/core/internal/ext/hooks"
	"github.com/bivlabs/biv/core/internal/ext/trust"
)

type HookSources struct {
	ProjectFingerprint trust.Fingerprint
	ProjectHooks       json.RawMessage
	Plugins            []HookPlugin
}

type HookPlugin struct {
	Name    string
	Subject trust.Subject
	Digest  trust.Fingerprint
}

func (b *Binder) ResolveHooks(ctx context.Context, dataDir string, s extport.Scope) ([]hooks.Hook, error) {
	s.DataDir = dataDir
	rows, err := b.review(ctx, s, true)
	if err != nil {
		return nil, err
	}
	var set []hooks.Hook
	for _, r := range rows {
		if r.state == trust.Allowed {
			if r.subject.Kind == trust.KindProject && b.options.HookSources == nil {
				check := func(ctx context.Context) error {
					p, err := readProject(s.Workspace)
					if err != nil {
						return err
					}
					if p.Root != r.subject.ID || p.Digest != r.digest {
						return errors.New("project add-ons changed and need a new trust decision")
					}
					current, _, err := b.trust.Get(ctx, r.subject, r.digest)
					if err != nil {
						return err
					}
					if current.Decision != trust.Allowed {
						return errors.New("project add-ons are no longer enabled")
					}
					return nil
				}
				for i := range r.hooks {
					r.hooks[i].Check = check
				}
			}
			set = append(set, r.hooks...)
		}
	}
	return set, nil
}
