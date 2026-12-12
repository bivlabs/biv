package oscommand

import (
	"context"
	"os/exec"
	"strings"
)

type Runner func(context.Context, string, ...string) ([]byte, error)

func Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

func Input(ctx context.Context, name, text string) error {
	cmd := exec.CommandContext(ctx, name)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
