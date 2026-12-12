package client

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bivlabs/biv/internal/protocol"
)

type SkillReader interface {
	Skills(ctx context.Context, workspace, scope string) ([]protocol.Skill, error)
	Skill(ctx context.Context, workspace, scope, id string) (protocol.Skill, error)
}

func ResolveSkills(ctx context.Context, source SkillReader, workspace string, selections []string) ([]protocol.SkillRef, error) {
	if len(selections) > 8 {
		return nil, fmt.Errorf("%w: at most eight skills may be selected", protocol.ErrInvalid)
	}
	if len(selections) == 0 {
		return nil, nil
	}
	refs := make([]protocol.SkillRef, len(selections))
	named := make([]bool, len(selections))
	needsCatalog := false
	for i, value := range selections {
		if strings.Contains(value, "@") {
			ref, err := protocol.ParseSkillRef(value)
			if err != nil {
				return nil, err
			}
			refs[i] = ref
			continue
		}
		if !utf8.ValidString(value) || strings.TrimSpace(value) == "" || strings.ContainsFunc(value, unicode.IsControl) {
			return nil, fmt.Errorf("%w: invalid skill selector %q", protocol.ErrInvalid, value)
		}
		if strings.Contains(value, "/") {
			if _, err := protocol.ParseSkillRef(value + "@" + strings.Repeat("0", 64)); err != nil {
				return nil, fmt.Errorf("skill selector %q: %w", value, err)
			}
		}
		named[i], needsCatalog = true, true
	}
	var catalog []protocol.Skill
	if needsCatalog {
		var err error
		catalog, err = source.Skills(ctx, workspace, "all")
		if err != nil {
			return nil, fmt.Errorf("resolve skill catalog: %w", err)
		}
	}
	seen := make(map[string]bool)
	for i, value := range selections {
		if named[i] {
			scope, id, scoped := strings.Cut(value, "/")
			var matches []protocol.Skill
			for _, skill := range catalog {
				if scoped && skill.Scope == scope && skill.ID == id ||
					!scoped && (skill.Name == value || skill.ID == value) {
					matches = append(matches, skill)
				}
			}
			if len(matches) == 0 {
				return nil, fmt.Errorf("%w: skill %q not found", protocol.ErrInvalid, value)
			}
			if len(matches) > 1 {
				choices := make([]string, len(matches))
				for j, skill := range matches {
					choices[j] = skill.Scope + "/" + skill.ID
				}
				slices.Sort(choices)
				return nil, fmt.Errorf("%w: ambiguous skill %q; choose %s", protocol.ErrInvalid, value, strings.Join(choices, ", "))
			}
			skill := matches[0]
			if !skill.Available {
				return nil, fmt.Errorf("%w: skill %s/%s unavailable: %s", protocol.ErrInvalid, skill.Scope, skill.ID, skill.Problem)
			}
			refs[i] = skill.Ref()
			if err := refs[i].Validate(); err != nil {
				return nil, fmt.Errorf("skill %q: %w", value, err)
			}
		}
		key := refs[i].Scope + "/" + refs[i].ID
		if seen[key] {
			return nil, fmt.Errorf("%w: duplicate selected skill %s", protocol.ErrInvalid, key)
		}
		seen[key] = true
	}
	for i, ref := range refs {
		if !named[i] {
			continue
		}
		document, err := source.Skill(ctx, workspace, ref.Scope, ref.ID)
		if err != nil {
			return nil, fmt.Errorf("resolve skill %s/%s: %w", ref.Scope, ref.ID, err)
		}
		if document.Scope != ref.Scope || document.ID != ref.ID || !strings.EqualFold(document.SHA256, ref.SHA256) {
			return nil, fmt.Errorf("%w: skill %s/%s hash_changed since catalog snapshot", protocol.ErrInvalid, ref.Scope, ref.ID)
		}
		if !document.Available || document.Content == nil {
			return nil, fmt.Errorf("%w: skill %s/%s full document unavailable", protocol.ErrProtocol, ref.Scope, ref.ID)
		}
	}
	return refs, nil
}
