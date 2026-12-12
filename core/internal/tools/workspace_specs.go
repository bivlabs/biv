package tools

import (
	"bytes"
	"context"
	"fmt"

	"github.com/bivlabs/biv/core/internal/processes"
	"github.com/bivlabs/biv/core/internal/provider"
	"github.com/bivlabs/biv/core/internal/tools/registry"
	"github.com/bivlabs/biv/core/protocol"
)

type commandObservationKey struct{}

type commandReceipts struct{ start, finish func(CommandReceipt) error }

func (e Executor) WithCommandReceipts(ctx context.Context) context.Context {
	return context.WithValue(ctx, commandObservationKey{}, commandReceipts{e.CommandStarted, e.CommandFinished})
}

type workspaceHandler func(Executor, context.Context, provider.ToolCall) (string, error)

func validateArguments[T any](call provider.ToolCall) error {
	return decode(call.Arguments, new(T))
}

func WorkspaceSpecs[I any](executor func(I) Executor) []registry.Spec[I, Assessment] {
	type requirement struct {
		grant   registry.Grant
		process bool
	}
	write := requirement{grant: registry.WriteGrant}
	exec := requirement{grant: registry.ExecGrant}
	process := requirement{grant: registry.ExecGrant, process: true}
	const opaque registry.Effects = 0

	observed := runCommandDefinition(true)
	loopSearch := searchDefinition(true)
	loopValidate := map[string]func(provider.ToolCall) error{loopSearch.Name: validateArguments[loopSearchArguments]}
	loopDefs := map[string]provider.Tool{loopSearch.Name: loopSearch}
	for _, def := range loopProcessDefinitions() {
		loopDefs[def.Name] = def
	}
	loopOnly := map[string]bool{"find_files": true, "look_at_video": true}
	named := func(name string, validateArgs func(provider.ToolCall) error) func(provider.ToolCall) error {
		return func(call provider.ToolCall) error {
			if call.Name != name {
				return ErrArguments
			}
			return validateArgs(call)
		}
	}
	spec := func(def provider.Tool, effects registry.Effects, claim bool, req requirement, validateArgs func(provider.ToolCall) error, run workspaceHandler) registry.Spec[I, Assessment] {
		def.Parameters = bytes.Clone(def.Parameters)
		validate := named(def.Name, validateArgs)
		return registry.Spec[I, Assessment]{
			Name: def.Name, Effects: effects, Opaque: effects == opaque, Item: protocol.ItemTool,
			Source: registry.Source{Kind: registry.Builtin, ID: "workspace"},
			Assess: func(ctx context.Context, in I, call provider.ToolCall) registry.Assessment[Assessment] {
				return registry.Assessment[Assessment]{Facts: executor(in).Assess(ctx, call)}
			},
			Factory: func(in I) (registry.Operation, bool) {
				e := executor(in)
				projection, validate := def, validate
				if def.Name == observed.Name && e.CommandObservation {
					projection = observed
				}
				if loop, ok := loopDefs[def.Name]; ok && e.LoopTools {
					projection = loop
					if v, ok := loopValidate[def.Name]; ok {
						validate = named(def.Name, v)
					}
				}
				unknown := loopOnly[def.Name] && !e.LoopTools
				projection.Parameters = bytes.Clone(projection.Parameters)
				var requireGrant func() error
				if req.grant != registry.NoGrant {
					requireGrant = func() error {
						if !req.grant.Allows(e.Policy.Write, e.Policy.Exec) || req.process && e.Processes == nil {
							return ErrPermission
						}
						return nil
					}
				}
				op := registry.Operation{Tool: projection, WorkspaceClaim: claim, Grant: req.grant, Validate: validate, RequireGrant: requireGrant}
				op.Run = func(ctx context.Context, call provider.ToolCall) (string, error) {
					if err := ctx.Err(); err != nil {
						return "", err
					}
					if call.Name != def.Name {
						return "", ErrArguments
					}
					if unknown {
						return "", fmt.Errorf("%w: unknown tool %q", ErrArguments, def.Name)
					}
					if requireGrant != nil {
						if err := requireGrant(); err != nil {
							return "", err
						}
					}
					return run(e, ctx, call)
				}
				return op, !unknown && (requireGrant == nil || requireGrant() == nil)
			},
		}
	}
	command := spec(runCommandDefinition(false), opaque, true, exec, validateArguments[commandArguments], func(e Executor, ctx context.Context, call provider.ToolCall) (string, error) {
		if observation, ok := ctx.Value(commandObservationKey{}).(commandReceipts); ok {
			e.CommandStarted, e.CommandFinished = observation.start, observation.finish
		}
		return e.command(ctx, call.ID, call.Arguments)
	})
	processDefs := make(map[string]provider.Tool)
	for _, d := range processDefinitions() {
		processDefs[d.Name] = d
	}
	return []registry.Spec[I, Assessment]{
		spec(readFileDefinition(), registry.Read, false, requirement{}, validateArguments[ReadArguments], Executor.ReadFile),
		spec(listFilesDefinition(), registry.Read, false, requirement{}, validateArguments[listArguments], workspaceFile(listWorkspaceFiles)),
		spec(searchDefinition(false), registry.Read, false, requirement{}, validateArguments[searchArguments], workspaceFile(searchWorkspace)),
		spec(findFilesDefinition(), registry.Read, false, requirement{}, validateArguments[findArguments], workspaceFile(findWorkspaceFiles)),
		spec(routeMapDefinition(), registry.Read, false, requirement{}, validateArguments[routeMapArguments], workspaceFile(mapWorkspaceRoutes)),
		spec(lookAtVideoDefinition(), registry.Read, false, requirement{}, validateArguments[videoArguments], workspaceFile(lookAtVideo)),
		spec(writeFileDefinition(), registry.Write, true, write, validateArguments[writeArguments], workspaceFile(modifyWorkspaceFile)),
		spec(appendFileDefinition(), registry.Write, true, write, validateArguments[appendArguments], workspaceFile(Executor.appendFile)),
		spec(editFileDefinition(), registry.Write, true, write, validateArguments[editArguments], workspaceFile(modifyWorkspaceFile)),
		command,
		spec(resolveCommandDefinition, opaque, false, exec, validateArguments[resolveArguments], func(e Executor, _ context.Context, call provider.ToolCall) (string, error) {
			return e.resolveCommand(call.Arguments)
		}),
		spec(processDefs["process_start"], opaque, true, process, validateArguments[processes.Start], Executor.process),
		spec(processDefs["process_read"], registry.Read, false, process, validateArguments[processArguments], Executor.process),
		spec(processDefs["process_wait"], registry.Read, false, process, validateArguments[processArguments], Executor.process),
		spec(processDefs["process_input"], opaque, true, process, validateArguments[processArguments], Executor.process),
		spec(processDefs["process_cancel"], opaque, true, process, validateArguments[processArguments], Executor.process),
	}
}
