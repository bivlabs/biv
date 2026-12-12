package registry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/bivlabs/biv/core/internal/provider"
)

type Binding[A any] struct {
	Operation
	Source  Source
	Effects Effects
	Opaque  bool
	Assess  func(context.Context, provider.ToolCall) Assessment[A]
}

type Bound[A any] struct {
	definitions []provider.Tool
	operations  map[string]Binding[A]
}

var ErrArguments = errors.New("invalid tool arguments")

func (b *Bound[A]) Definitions() []provider.Tool {
	defs := slices.Clone(b.definitions)
	for i := range defs {
		defs[i].Parameters = bytes.Clone(defs[i].Parameters)
	}
	return defs
}

func (b *Bound[A]) HasHandler(name string) bool {
	return b.operations[name].Run != nil
}

func (b *Bound[A]) WorkspaceGrant(name string) Grant {
	op := b.operations[name]
	if op.WorkspaceClaim {
		return op.Grant
	}
	return NoGrant
}

func (b *Bound[A]) Validate(call provider.ToolCall) error {
	if validate := b.operations[call.Name].Validate; validate != nil {
		return validate(call)
	}
	return nil
}

func (b *Bound[A]) Execute(ctx context.Context, call provider.ToolCall) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	op, err := b.Resolve(call.Name)
	if err != nil {
		return "", err
	}
	return op.Run(ctx, call)
}

func (b *Bound[A]) Resolve(name string) (Binding[A], error) {
	op := b.operations[name]
	if op.Run != nil {
		return op, nil
	}
	if op.RequireGrant != nil {
		if err := op.RequireGrant(); err != nil {
			return Binding[A]{}, err
		}
	}
	return Binding[A]{}, fmt.Errorf("%w: unknown tool %q", ErrArguments, name)
}

func Narrow[A any](b *Bound[A], keep func(string) bool) {
	b.definitions = slices.DeleteFunc(b.definitions, func(d provider.Tool) bool { return !keep(d.Name) })
}

func (s Snapshot[I, A]) Bind(inputs I) (*Bound[A], error) {
	bound := &Bound[A]{operations: make(map[string]Binding[A], len(s.ordered))}
	for _, spec := range s.ordered {
		op, offered := spec.Factory(inputs)
		if !offered {
			if op.RequireGrant != nil {
				bound.operations[spec.Name] = Binding[A]{Operation: Operation{RequireGrant: op.RequireGrant, WorkspaceClaim: op.WorkspaceClaim, Grant: op.Grant}}
			}
			continue
		}
		if err := op.check(spec.Name, false); err != nil {
			return nil, fmt.Errorf("tool %q: %w", spec.Name, err)
		}
		op.Tool.Parameters = bytes.Clone(op.Tool.Parameters)
		b := Binding[A]{Operation: op, Source: spec.Source, Effects: spec.Effects, Opaque: spec.Opaque}
		if spec.Assess != nil {
			b.Assess = func(ctx context.Context, call provider.ToolCall) Assessment[A] {
				return spec.Assess(ctx, inputs, call)
			}
		}
		bound.operations[spec.Name] = b
		def := op.Tool
		def.Parameters = bytes.Clone(def.Parameters)
		bound.definitions = append(bound.definitions, def)
	}
	return bound, nil
}
