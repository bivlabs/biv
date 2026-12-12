package protocol

import "fmt"

const MaxSkills = 8

const MaxAutoSkillCandidates = 64

type AutoSkillPolicy struct {
	Candidates []SkillRef `json:"candidates"`
	MaxCalls   int        `json:"max_calls"`
	MaxBytes   int        `json:"max_bytes"`
	Tasks      bool       `json:"tasks,omitempty"`
}

func (p AutoSkillPolicy) ValidateBudget() error {
	if p.MaxCalls < 1 || p.MaxCalls > 8 || p.MaxBytes < 1 || p.MaxBytes > 512<<10 {
		return fmt.Errorf("%w: automatic skills require 1..8 calls and 1..524288 raw document bytes", ErrInvalid)
	}
	return nil
}

func (p AutoSkillPolicy) Validate(explicit []SkillRef) error {
	if err := p.ValidateBudget(); err != nil {
		return err
	}
	if len(p.Candidates) == 0 || len(p.Candidates) > MaxAutoSkillCandidates || len(explicit) >= MaxSkills {
		return fmt.Errorf("%w: automatic skills need 1..%d candidates and at least one unused skill slot", ErrInvalid, MaxAutoSkillCandidates)
	}
	seen := make(map[string]bool)
	for _, ref := range explicit {
		seen[ref.Scope+"/"+ref.ID] = true
	}
	for _, ref := range p.Candidates {
		key := ref.Scope + "/" + ref.ID
		if err := ref.Validate(); err != nil {
			return err
		}
		if seen[key] {
			return fmt.Errorf("%w: automatic skill candidates must be distinct and cannot overlap explicit skills", ErrInvalid)
		}
		seen[key] = true
	}
	return nil
}
