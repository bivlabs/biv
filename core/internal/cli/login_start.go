package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/bivlabs/biv/core/internal/loginstart"
)

var errLoginStartFolder = errors.New("login start is only for the default data directory")

type loginStartReport struct {
	State   loginstart.State `json:"state"`
	Changed bool             `json:"changed"`
}

func (c command) loginStart(ctx context.Context, args []string) error {
	if len(args) != 2 || args[1] != "--json" || args[0] != "on" && args[0] != "off" && args[0] != "status" {
		return errUsage
	}
	if args[0] == "on" {
		defaultDir, err := defaultDataDir()
		if err != nil {
			return err
		}
		if c.directory != defaultDir {
			return errLoginStartFolder
		}
	}
	registrar := c.loginItem
	if registrar == nil {
		var err error
		if registrar, err = loginstart.New(); err != nil {
			return err
		}
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	job := loginstart.Job{Executable: executable, Directory: c.directory}
	var report loginStartReport
	switch args[0] {
	case "status":
		report.State, err = registrar.State(ctx, job)
	case "on":
		report.State = loginstart.On
		report.Changed, err = registrar.Install(ctx, job)
	case "off":
		report.State = loginstart.Off
		report.Changed, err = registrar.Remove(ctx)
	}
	if err != nil {
		return err
	}
	return c.print(report)
}
