package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/skills"
	p "github.com/bivlabs/biv/core/protocol"
)

type runNames struct{ Name, Origin string }

func runNamesFrom(o *p.TurnOptions) (runNames, error) {
	if o == nil {
		return runNames{}, nil
	}
	for _, words := range []string{o.Name, o.Origin} {
		if words != "" && !p.ValidRunWords(words) {
			return runNames{}, fmt.Errorf("%w: a run's name and origin are each 1 to 120 characters on one line", core.ErrInvalid)
		}
	}
	return runNames{Name: o.Name, Origin: o.Origin}, nil
}

func skillsOff(o *p.TurnOptions) ([]string, error) {
	if o == nil {
		return nil, nil
	}
	if len(o.SkillsOff) > 64 {
		return nil, fmt.Errorf("%w: at most 64 switched-off skills", core.ErrInvalid)
	}
	for _, key := range o.SkillsOff {
		if id, ok := strings.CutPrefix(key, "pack/"); !ok || !skills.ValidID(id) {
			return nil, fmt.Errorf("%w: a switched-off skill is named pack/<skill id>", core.ErrInvalid)
		}
	}
	return o.SkillsOff, nil
}

func packCandidates(ctx context.Context, catalog skills.Catalog, workspace string, disabled []string) *core.AutoSkillPolicy {
	entries, err := catalog.List(ctx, workspace, "pack")
	if err != nil {
		return nil
	}
	off := make(map[string]bool, len(disabled))
	for _, key := range disabled {
		off[key] = true
	}
	var refs []skills.Ref
	for _, entry := range entries {
		if !entry.Available || off["pack/"+entry.ID] {
			continue
		}
		refs = append(refs, skills.Ref{Scope: entry.Scope, ID: entry.ID, SHA256: entry.SHA256})
		if len(refs) == 64 {
			break
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return &core.AutoSkillPolicy{Candidates: refs, MaxCalls: 3, MaxBytes: 512 << 10}
}
