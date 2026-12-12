package client

import (
	"github.com/bivlabs/biv/internal/protocol"
)

const (
	autoSkillCalls = 3
	autoSkillBytes = 512 << 10
)

func AutoSkills(catalog []protocol.Skill, pinned []protocol.SkillRef, off map[string]bool) *protocol.AutoSkillPolicy {
	if len(pinned) >= protocol.MaxSkills {
		return nil
	}
	taken := map[string]bool{}
	for _, ref := range pinned {
		taken[ref.Scope+"/"+ref.ID] = true
	}
	var refs []protocol.SkillRef
	for _, scope := range []string{"pack", "workspace"} {
		for _, e := range catalog {
			key := e.Scope + "/" + e.ID
			if e.Scope == scope && e.Available && !taken[key] && !off[key] && len(refs) < protocol.MaxAutoSkillCandidates {
				refs = append(refs, e.Ref())
			}
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return &protocol.AutoSkillPolicy{Candidates: refs, MaxCalls: autoSkillCalls, MaxBytes: autoSkillBytes}
}
