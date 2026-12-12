package runtimes

import (
	"context"
	"fmt"
)

type Command struct {
	Path     string
	Args     []string
	Managed  bool
	Download *Download
}

func (m *Manager) Resolve(ctx context.Context, command string, args []string) (Command, error) {
	var runner string
	var prefix []string
	switch command {
	case "npx":
		runner, prefix = "bun", []string{"x"}
	case "uvx":
		runner, prefix = "uv", []string{"tool", "run"}
	default:
		return Command{Path: command, Args: args}, nil
	}
	if len(args) == 0 {
		return Command{}, fmt.Errorf("%s requires a package", command)
	}
	path, notice, err := m.Ensure(ctx, runner)
	if err != nil {
		return Command{}, err
	}
	return Command{Path: path, Args: append(prefix, args...), Managed: true, Download: notice}, nil
}
