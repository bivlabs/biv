package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/bivlabs/biv/core/internal/provider"
)

func (e Executor) openToolRoot(call provider.ToolCall) (*os.Root, error) {
	var target struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(call.Arguments, &target) == nil {
		if err := e.refuseProtected(target.Path); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(e.Workspace)
	if err != nil {
		return nil, fmt.Errorf("open workspace: %w", err)
	}
	return root, nil
}

func workspaceFile(run func(Executor, context.Context, *os.Root, provider.ToolCall) (string, error)) workspaceHandler {
	return func(e Executor, ctx context.Context, call provider.ToolCall) (_ string, err error) {
		root, err := e.openToolRoot(call)
		if err != nil {
			return "", err
		}
		defer func() { err = errors.Join(err, root.Close()) }()
		return run(e, ctx, root, call)
	}
}

func (e Executor) ReadFile(ctx context.Context, call provider.ToolCall) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return workspaceFile(readWorkspaceFile)(e, ctx, call)
}

func readWorkspaceFile(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	var args ReadArguments
	if err := decode(call.Arguments, &args); err != nil {
		return "", err
	}
	return e.readFile(ctx, root, call.ID, args)
}

func listWorkspaceFiles(_ Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	return listFiles(ctx, root, call.Arguments)
}

func searchWorkspace(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	return search(ctx, e.protected, root, call.Arguments, e.LoopTools)
}

func findWorkspaceFiles(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	return findFiles(ctx, e.protected, root, call.Arguments)
}

func mapWorkspaceRoutes(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	return routeMap(ctx, root, call.Arguments, e.protected)
}

func modifyWorkspaceFile(e Executor, ctx context.Context, root *os.Root, call provider.ToolCall) (string, error) {
	return e.modify(ctx, root, call)
}
