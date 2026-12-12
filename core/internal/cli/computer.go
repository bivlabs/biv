package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/bivlabs/biv/core/internal/desktop"
)

func (c command) computer(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "resume" {
		dir := filepath.Join(c.directory, "helper")
		if err := desktop.Resume(dir); err != nil {
			return err
		}
		_, _ = desktop.ReportedPermissions(ctx, dir)
		return nil
	}
	if len(args) != 1 || args[0] != "status" {
		return errUsage
	}
	p, err := desktop.ReportedPermissions(ctx, filepath.Join(c.directory, "helper"))
	if err != nil {
		return err
	}
	connection, ax, screen := "not connected", "not reported", "not reported"
	if p != nil {
		connection = "connected"
		ax, screen = permissionWord(p.Accessibility), permissionWord(p.ScreenRecording)
	}
	_, err = fmt.Fprintf(c.io.Out, "Computer program: %s\nAccessibility: %s\nScreen Recording: %s\n", connection, ax, screen)
	return err
}

func permissionWord(granted bool) string {
	if granted {
		return "granted"
	}
	return "not granted"
}
