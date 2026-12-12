package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func distinctRefs(ref SkillRef, n int) []SkillRef {
	out := make([]SkillRef, n)
	for i := range out {
		out[i] = SkillRef{Scope: "workspace", ID: fmt.Sprintf("s%d", i), SHA256: ref.SHA256}
	}
	return out
}

func TestAutoSkillPolicyBoundsAndExplicitSelectionSeparation(t *testing.T) {
	ref := SkillRef{Scope: "workspace", ID: "example", SHA256: strings.Repeat("a", 64)}
	base := AutoSkillPolicy{Candidates: []SkillRef{ref}, MaxCalls: 2, MaxBytes: 128 << 10}
	for _, tc := range []struct {
		name   string
		change func(*AutoSkillPolicy) []SkillRef
	}{
		{"no candidates", func(p *AutoSkillPolicy) []SkillRef { p.Candidates = nil; return nil }},
		{"65 candidates", func(p *AutoSkillPolicy) []SkillRef { p.Candidates = distinctRefs(ref, 65); return nil }},
		{"duplicate", func(p *AutoSkillPolicy) []SkillRef { p.Candidates = append(p.Candidates, ref); return nil }},
		{"bad hash", func(p *AutoSkillPolicy) []SkillRef { p.Candidates[0].SHA256 = "bad"; return nil }},
		{"bad scope", func(p *AutoSkillPolicy) []SkillRef { p.Candidates[0].Scope = "project"; return nil }},
		{"no calls", func(p *AutoSkillPolicy) []SkillRef { p.MaxCalls = 0; return nil }},
		{"too many calls", func(p *AutoSkillPolicy) []SkillRef { p.MaxCalls = 9; return nil }},
		{"no bytes", func(p *AutoSkillPolicy) []SkillRef { p.MaxBytes = 0; return nil }},
		{"too many bytes", func(p *AutoSkillPolicy) []SkillRef { p.MaxBytes = 512<<10 + 1; return nil }},
		{"explicit overlap", func(p *AutoSkillPolicy) []SkillRef { return []SkillRef{ref} }},
		{"full explicit selection", func(p *AutoSkillPolicy) []SkillRef {
			var explicit []SkillRef
			for i := range 8 {
				explicit = append(explicit, SkillRef{Scope: "user", ID: fmt.Sprintf("s%d", i), SHA256: ref.SHA256})
			}
			return explicit
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := base
			policy.Candidates = slices.Clone(base.Candidates)
			explicit := tc.change(&policy)
			if err := policy.Validate(explicit); !errors.Is(err, ErrInvalid) {
				t.Fatalf("unbounded or overlapping policy accepted: %+v %v", policy, err)
			}
		})
	}
	base.MaxCalls, base.MaxBytes = 8, 512<<10
	base.Candidates = distinctRefs(ref, MaxAutoSkillCandidates)
	base.Candidates[0].Scope = "pack"
	if err := base.Validate([]SkillRef{{Scope: "user", ID: "explicit", SHA256: ref.SHA256}}); err != nil {
		t.Fatalf("a full pool of 64 candidates, one from the pack, was refused: %v", err)
	}
	base.Tasks = true
	if data, err := json.Marshal(base); err != nil || !strings.Contains(string(data), `"tasks":true`) {
		t.Fatalf("a policy for TASKs does not say so: %s %v", data, err)
	}
	without, err := json.Marshal(Request{AutoSkills: &AutoSkillPolicy{Candidates: []SkillRef{ref}, MaxCalls: 1, MaxBytes: 1}})
	if err != nil || strings.Contains(string(without), "tasks") {
		t.Fatalf("a policy without TASKs names them: %s %v", without, err)
	}
	without, err = json.Marshal(Request{})
	if err != nil || strings.Contains(string(without), "auto_skills") {
		t.Fatalf("disabled automatic selection changed the legacy wire shape: %s %v", without, err)
	}
}

func TestTheCatalogTakesThePackScope(t *testing.T) {
	doc := `{"scope":"pack","id":"code-craft","name":"code-craft","description":"d","path":"/p/code-craft/SKILL.md","sha256":"` + strings.Repeat("a", 64) + `","bytes":3,"available":true}`
	var s Skill
	if err := json.Unmarshal([]byte(doc), &s); err != nil || s.Ref().Validate() != nil {
		t.Fatalf("a pack skill was refused: %v", err)
	}
	if err := json.Unmarshal([]byte(strings.Replace(doc, `"pack"`, `"project"`, 1)), &s); !errors.Is(err, ErrProtocol) {
		t.Fatalf("an unknown scope was taken: %v", err)
	}
}
