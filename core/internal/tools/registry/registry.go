package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/bivlabs/biv/core/protocol"
)

type Registry[I, A any] struct {
	mu       sync.RWMutex
	current  Snapshot[I, A]
	reserved map[string]bool
}

func New[I, A any](reserved ...string) *Registry[I, A] {
	r := &Registry[I, A]{reserved: make(map[string]bool, len(reserved))}
	for _, name := range reserved {
		r.reserved[name] = true
	}
	return r
}

type Snapshot[I, A any] struct {
	ordered  []Spec[I, A]
	index    map[string]int
	reserved map[string]bool
}

func (s Snapshot[I, A]) Extend(example I, specs ...Spec[I, A]) (Snapshot[I, A], error) {
	if len(specs) == 0 {
		return s, nil
	}
	r := Registry[I, A]{current: s, reserved: s.reserved}
	if err := r.Register(example, specs...); err != nil {
		return s, err
	}
	return r.Snapshot(), nil
}

func (r *Registry[I, A]) Snapshot() Snapshot[I, A] {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s := r.current
	s.reserved = r.reserved
	return s
}

func (s Snapshot[I, A]) Lookup(name string) (Spec[I, A], bool) {
	if i, ok := s.index[name]; ok {
		return s.ordered[i], true
	}
	return Spec[I, A]{}, false
}

func (s Snapshot[I, A]) ItemKind(name string) protocol.ItemKind {
	if spec, ok := s.Lookup(name); ok {
		return spec.Item
	}
	return protocol.ItemTool
}

func (r *Registry[I, A]) Register(example I, specs ...Spec[I, A]) error {
	for _, spec := range specs {
		if !validName(spec.Name) || r.reserved[spec.Name] {
			return fmt.Errorf("invalid or reserved tool name %q", spec.Name)
		}
		if err := spec.validate(example); err != nil {
			return fmt.Errorf("tool %q: %w", spec.Name, err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	next := Snapshot[I, A]{
		ordered: slices.Clone(r.current.ordered),
		index:   make(map[string]int, len(r.current.index)+len(specs)),
	}
	maps.Copy(next.index, r.current.index)
	for _, spec := range specs {
		if _, exists := next.index[spec.Name]; exists {
			return fmt.Errorf("duplicate tool name %q", spec.Name)
		}
		next.index[spec.Name] = len(next.ordered)
		next.ordered = append(next.ordered, spec)
	}
	r.current = next
	return nil
}

func validName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s Spec[I, A]) validate(example I) error {
	switch s.Source.Kind {
	case MCP, Plugin:
		if strings.TrimSpace(s.Source.Version) == "" && strings.TrimSpace(s.Source.Fingerprint) == "" {
			return fmt.Errorf("external source requires version or fingerprint")
		}
	case Builtin:
	default:
		return fmt.Errorf("invalid source kind %q", s.Source.Kind)
	}
	if strings.TrimSpace(s.Source.ID) == "" {
		return fmt.Errorf("missing source ID")
	}
	if s.Effects & ^(Read|Write|Outbound|Irreversible) != 0 || s.Effects == 0 && !s.Opaque {
		return fmt.Errorf("invalid or missing effect declaration")
	}
	switch s.Item {
	case protocol.ItemMessage, protocol.ItemThinking, protocol.ItemTool, protocol.ItemEvidence,
		protocol.ItemPlan, protocol.ItemApproval, protocol.ItemQuestion, protocol.ItemNotice, protocol.ItemError:
	default:
		return fmt.Errorf("invalid item kind %q", s.Item)
	}
	if s.Factory == nil {
		return fmt.Errorf("missing factory")
	}
	op, _ := s.Factory(example)
	return op.check(s.Name, true)
}
